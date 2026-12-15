package term

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// ErrNotTerminal is returned by Open when stdin or stdout is not a terminal
// or TERM is dumb.
var ErrNotTerminal = errors.New("cairn ui needs a terminal")

const (
	enterSeq = "\x1b[?1049h\x1b[?25l\x1b[?2004h" // alt screen, hide cursor, bracketed paste
	leaveSeq = "\x1b[?2004l\x1b[?25h\x1b[?1049l"
	syncOn   = "\x1b[?2026h"
	syncOff  = "\x1b[?2026l"
	// frameInterval caps drawing at 30 frames a second.
	frameInterval = time.Second / 30
)

type state int

const (
	stateClosed    state = iota // restored for good
	stateActive                 // raw mode, alt screen
	stateSuspended              // restored until Resume
)

// Terminal is a terminal in raw mode on the alternate screen. Restore puts
// it back; callers defer Guard(t) first so that a panic restores it too.
type Terminal struct {
	in, out *os.File
	inFd    int
	outFd   int
	w       io.Writer
	saved   *unix.Termios // nil in tests without a tty

	mu        sync.Mutex
	state     state
	prev      *Buffer // what the terminal shows; nil forces a full redraw
	next      *Buffer // a frame waiting for the rate limit
	nextColor bool
	trueColor bool // COLORTERM says the terminal draws 24-bit colour
	lastWrite time.Time
	timer     *time.Timer
	err       error // a write error from a deferred frame

	ev *events // the running Events loop, if any
}

func isTTY(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), IoctlGetTermios)
	return err == nil
}

// Open puts the terminal on in/out into raw mode and switches to the
// alternate screen with the cursor hidden and bracketed paste on. It
// returns ErrNotTerminal, changing nothing, when in or out is not a
// terminal or getenv("TERM") is "dumb".
func Open(in, out *os.File, getenv func(string) string) (*Terminal, error) {
	if getenv("TERM") == "dumb" || !isTTY(in) || !isTTY(out) {
		return nil, ErrNotTerminal
	}
	saved, err := unix.IoctlGetTermios(int(in.Fd()), IoctlGetTermios)
	if err != nil {
		return nil, ErrNotTerminal
	}
	t := &Terminal{in: in, out: out, inFd: int(in.Fd()), outFd: int(out.Fd()), w: out, saved: saved, trueColor: DetectTrueColor(getenv)}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.enterLocked(); err != nil {
		_ = t.leaveLocked(stateClosed)
		return nil, err
	}
	return t, nil
}

// makeRaw applies cfmakeraw's flags to a copy of tio.
func makeRaw(tio unix.Termios) *unix.Termios {
	tio.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	tio.Oflag &^= unix.OPOST
	tio.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	tio.Cflag &^= unix.CSIZE | unix.PARENB
	tio.Cflag |= unix.CS8
	tio.Cc[unix.VMIN] = 1
	tio.Cc[unix.VTIME] = 0
	return &tio
}

func (t *Terminal) setRaw() error {
	if t.saved == nil {
		return nil
	}
	return unix.IoctlSetTermios(t.inFd, IoctlSetTermios, makeRaw(*t.saved))
}

func (t *Terminal) enterLocked() error {
	if err := t.setRaw(); err != nil {
		return err
	}
	t.state = stateActive
	t.prev = nil
	_, err := io.WriteString(t.w, enterSeq)
	return err
}

// leaveLocked restores the screen and then the saved termios. Both are
// attempted even when the first fails.
func (t *Terminal) leaveLocked(to state) error {
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	_, err := io.WriteString(t.w, leaveSeq)
	if t.saved != nil {
		err = errors.Join(err, unix.IoctlSetTermios(t.inFd, IoctlSetTermios, t.saved))
	}
	t.state = to
	return err
}

// Restore leaves the alternate screen, shows the cursor, turns bracketed
// paste off and puts back the saved termios. Input is no longer read, so
// whatever runs next gets it. It is idempotent and safe from any goroutine.
// While suspended the terminal is already restored, so it does nothing and
// Resume still re-enters.
func (t *Terminal) Restore() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state != stateActive {
		return nil
	}
	if t.ev != nil {
		t.ev.pause(true)
	}
	return t.leaveLocked(stateClosed)
}

func (t *Terminal) suspended() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state == stateSuspended
}

// Suspend restores the terminal for a child that takes it over (handoff)
// and stops reading input until Resume.
func (t *Terminal) Suspend() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state != stateActive {
		return nil
	}
	if t.ev != nil {
		t.ev.pause(true)
	}
	return t.leaveLocked(stateSuspended)
}

// Resume re-enters raw mode and the alternate screen after Suspend; the
// next Draw redraws every row.
func (t *Terminal) Resume() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state != stateSuspended {
		return nil
	}
	err := t.enterLocked()
	if t.ev != nil {
		t.ev.pause(false)
	}
	return err
}

// redrawAll makes the next Draw redraw every row.
func (t *Terminal) redrawAll() {
	t.mu.Lock()
	t.prev = nil
	t.mu.Unlock()
}

// Size returns the terminal's columns and rows.
func (t *Terminal) Size() (int, int, error) {
	ws, err := unix.IoctlGetWinsize(t.outFd, unix.TIOCGWINSZ)
	if err != nil {
		return 0, 0, err
	}
	return int(ws.Col), int(ws.Row), nil
}

// Draw shows b: the rows that changed since the last frame, in one write
// wrapped in synchronized output. Frames come at most 30 a second; a frame
// drawn sooner waits, and a newer one replaces it. While suspended nothing
// is written. A write error of a waiting frame is returned by the next Draw.
func (t *Terminal) Draw(b *Buffer, color bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.err; err != nil {
		t.err = nil
		return err
	}
	t.next, t.nextColor = b.Clone(), color
	if t.state != stateActive || t.timer != nil {
		return nil
	}
	if wait := frameInterval - time.Since(t.lastWrite); wait > 0 {
		t.timer = time.AfterFunc(wait, t.drawLater)
		return nil
	}
	return t.writeLocked()
}

// drawLater runs on the timer's goroutine, where the caller's Guard cannot
// see a panic: it restores the terminal itself before panicking on.
func (t *Terminal) drawLater() {
	defer func() {
		if r := recover(); r != nil {
			_ = t.Restore()
			panic(r)
		}
	}()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.timer = nil
	if t.state == stateActive {
		t.err = errors.Join(t.err, t.writeLocked())
	}
}

func (t *Terminal) writeLocked() error {
	if t.next == nil {
		return nil
	}
	mode := NoColor
	switch {
	case t.nextColor && t.trueColor:
		mode = TrueColor
	case t.nextColor:
		mode = ANSIColor
	}
	data := DiffMode(t.prev, t.next, mode)
	t.prev, t.next = t.next, nil
	if len(data) == 0 {
		return nil
	}
	frame := make([]byte, 0, len(syncOn)+len(data)+len(syncOff))
	frame = append(append(append(frame, syncOn...), data...), syncOff...)
	t.lastWrite = time.Now()
	_, err := t.w.Write(frame)
	if err != nil {
		t.prev = nil // unknown screen: redraw fully next time
	}
	return err
}

// TTY is the terminal's input file, which a handoff child gets as its
// stdin, stdout and stderr.
func (t *Terminal) TTY() *os.File { return t.in }

// ErrHangup is returned by ReadKey when the terminal went away.
var ErrHangup = errors.New("the terminal went away")

// ReadKey waits for one key press while the terminal is suspended (after a
// handoff, for "Press any key to return"): raw mode on the main screen, no
// echo, then the saved termios again. The bytes of the key are dropped. It
// returns ctx's error when ctx ends first and ErrHangup when the terminal
// goes away. The Events loop is paused while suspended, so nothing else
// reads the terminal meanwhile.
func (t *Terminal) ReadKey(ctx context.Context) error {
	if t.saved != nil {
		if err := unix.IoctlSetTermios(t.inFd, IoctlSetTermios, makeRaw(*t.saved)); err != nil {
			return err
		}
		defer func() { _ = unix.IoctlSetTermios(t.inFd, IoctlSetTermios, t.saved) }()
	}
	buf := make([]byte, 64)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		fds := []unix.PollFd{{Fd: int32(t.inFd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, 100)
		if errors.Is(err, unix.EINTR) || (err == nil && n == 0) {
			continue
		}
		if err != nil {
			return ErrHangup
		}
		if fds[0].Revents&unix.POLLIN == 0 {
			return ErrHangup // POLLHUP or POLLERR without data
		}
		k, err := unix.Read(t.inFd, buf)
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
			continue
		}
		if k <= 0 || err != nil {
			return ErrHangup
		}
		return nil
	}
}
