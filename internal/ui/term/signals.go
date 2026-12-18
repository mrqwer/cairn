package term

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/proc"
)

// Event is what the Events loop delivers: decoded keys, a resize, a
// continue after a stop (redraw fully), or a terminating signal (SIGINT,
// SIGTERM, SIGHUP, or SIGHUP for a terminal that went away), after which
// the terminal is already restored and the caller should exit.
type Event struct {
	Keys   []Key
	Resize bool
	Cont   bool
	Signal os.Signal
}

// events is the state an Events loop shares with Suspend and Resume.
type events struct {
	mu     sync.Mutex
	cond   *sync.Cond
	paused bool
	done   bool
	wakeR  int
	wakeW  int
	sigs   chan os.Signal
}

func (e *events) pause(p bool) {
	e.mu.Lock()
	e.paused = p
	e.cond.Broadcast()
	e.mu.Unlock()
	e.wake()
}

func (e *events) wake() { _, _ = unix.Write(e.wakeW, []byte{0}) }

var watched = []os.Signal{syscall.SIGWINCH, syscall.SIGCONT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTSTP}

// Events starts reading keys and watching signals until ctx is done, when
// the channel closes. SIGTSTP stops the process like Ctrl-Z (Stop); on
// SIGCONT raw mode is re-applied and the next Draw redraws fully; SIGINT,
// SIGTERM and SIGHUP restore the terminal before they are delivered. A
// lone Esc is resolved after EscTimeout. Call it once per Terminal.
func (t *Terminal) Events(ctx context.Context) <-chan Event {
	ch := make(chan Event, 16)
	var p [2]int
	if err := wakePipe(&p); err != nil {
		go func() {
			t.send(ctx, ch, Event{Signal: syscall.SIGHUP})
			close(ch)
		}()
		return ch
	}
	e := &events{wakeR: p[0], wakeW: p[1], sigs: make(chan os.Signal, 8)}
	e.cond = sync.NewCond(&e.mu)
	t.mu.Lock()
	e.paused = t.state != stateActive
	t.ev = e
	t.mu.Unlock()
	signal.Notify(e.sigs, watched...)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); t.readLoop(ctx, e, ch) }()
	go func() { defer wg.Done(); t.signalLoop(ctx, e, ch) }()
	go func() {
		<-ctx.Done()
		e.mu.Lock()
		e.done = true
		e.cond.Broadcast()
		e.mu.Unlock()
		e.wake()
	}()
	go func() {
		wg.Wait()
		signal.Stop(e.sigs)
		t.mu.Lock()
		t.ev = nil
		t.mu.Unlock()
		_ = unix.Close(e.wakeR)
		_ = unix.Close(e.wakeW)
		close(ch)
	}()
	return ch
}

func (t *Terminal) send(ctx context.Context, ch chan<- Event, ev Event) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func (t *Terminal) signalLoop(ctx context.Context, e *events, ch chan<- Event) {
	for {
		var s os.Signal
		select {
		case <-ctx.Done():
			return
		case s = <-e.sigs:
		}
		var ev Event
		switch s {
		case syscall.SIGWINCH:
			t.redrawAll()
			ev.Resize = true
		case syscall.SIGTSTP:
			if stopped, _ := t.stop(); stopped {
				continue // the SIGCONT that woke us is delivered next
			}
			ev.Cont = true // not stopped: redraw all the same
		case syscall.SIGCONT:
			t.cont()
			ev.Cont = true
		case syscall.SIGINT:
			if t.suspended() {
				// A handoff child owns the terminal and shares our
				// process group: its Ctrl-C is not ours.
				continue
			}
			_ = t.Restore()
			ev.Signal = s
		default:
			_ = t.Restore()
			ev.Signal = s
		}
		if !t.send(ctx, ch, ev) {
			return
		}
	}
}

// cont re-applies raw mode after a stop the program did not see coming
// (SIGSTOP), since the shell may have reset the terminal, and forces a
// full redraw.
func (t *Terminal) cont() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state == stateActive {
		_ = t.setRaw()
		t.prev = nil
	}
}

// readLoop reads the terminal while not paused. Reading stops for good
// when ctx is done or the terminal goes away (EOF, EIO), which is
// delivered as SIGHUP.
func (t *Terminal) readLoop(ctx context.Context, e *events, ch chan<- Event) {
	var dec Decoder
	buf := make([]byte, 4096)
	fd := t.inFd
	for {
		e.mu.Lock()
		for e.paused && !e.done {
			e.cond.Wait()
		}
		done := e.done
		e.mu.Unlock()
		if done {
			return
		}
		timeout := -1
		if dl, ok := dec.Deadline(); ok {
			timeout = max(int(time.Until(dl)/time.Millisecond)+1, 1)
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}, {Fd: int32(e.wakeR), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, timeout)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			t.hangup(ctx, ch)
			return
		}
		if fds[1].Revents != 0 {
			var drain [64]byte
			for {
				if k, _ := unix.Read(e.wakeR, drain[:]); k <= 0 {
					break
				}
			}
		}
		if n == 0 {
			if keys := dec.Flush(time.Now()); len(keys) > 0 && !t.send(ctx, ch, Event{Keys: keys}) {
				return
			}
			continue
		}
		if fds[0].Revents == 0 {
			continue
		}
		e.mu.Lock()
		if e.paused || e.done {
			e.mu.Unlock()
			continue
		}
		k, err := unix.Read(fd, buf)
		e.mu.Unlock()
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
			continue
		}
		if k <= 0 || err != nil {
			t.hangup(ctx, ch)
			return
		}
		if keys := dec.Feed(buf[:k], time.Now()); len(keys) > 0 && !t.send(ctx, ch, Event{Keys: keys}) {
			return
		}
	}
}

func (t *Terminal) hangup(ctx context.Context, ch chan<- Event) {
	_ = t.Restore()
	t.send(ctx, ch, Event{Signal: syscall.SIGHUP})
}

// Stop is Ctrl-Z: it restores the terminal, stops the process with
// SIGTSTP and, once continued, re-enters raw mode; the next Draw redraws
// every row. In an orphaned process group (a tmux popup, whose shell leads
// its own session) nobody could continue the process, so Stop changes
// nothing but forcing a full redraw.
func (t *Terminal) Stop() error {
	_, err := t.stop()
	return err
}

func (t *Terminal) stop() (bool, error) {
	if !canStop() {
		t.redrawAll()
		return false, nil
	}
	if err := t.Suspend(); err != nil {
		return false, err
	}
	return true, errors.Join(stopSelf(), t.Resume())
}

// canStop reports whether a stopped process could be continued: its
// process group must not be orphaned, that is some ancestor outside the
// group (normally a job-control shell) must be in the same session. The
// kernel discards SIGTSTP to an orphaned group anyway; this check also
// keeps the SIGSTOP fallback from stopping a process for good. Only the
// ancestor chain is walked, which is where a shell is.
func canStop() bool {
	pgrp := unix.Getpgrp()
	sid, err := unix.Getsid(0)
	if err != nil {
		return false
	}
	pid := os.Getppid()
	for i := 0; i < 64 && pid > 1; i++ {
		pg, err := unix.Getpgid(pid)
		if err != nil {
			return false
		}
		if pg != pgrp {
			s, err := unix.Getsid(pid)
			return err == nil && s == sid
		}
		if pid = parentOf(pid); pid < 0 {
			return false
		}
	}
	return false
}

// Where there is no /proc (macOS) parentOf asks ps; tests replace both.
var (
	hasProcFS = runtime.GOOS == "linux"
	psList    = func() ([]proc.Proc, error) { return proc.List(context.Background(), execx.OSRunner{}) }
)

// parentOf returns the parent pid of pid from /proc (or ps), or -1.
func parentOf(pid int) int {
	if !hasProcFS {
		ps, err := psList()
		if err != nil {
			return -1
		}
		if p, ok := proc.Find(ps, pid); ok {
			return p.PPID
		}
		return -1
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return -1
	}
	i := bytes.LastIndexByte(b, ')') // the command name may contain spaces
	if i < 0 {
		return -1
	}
	f := strings.Fields(string(b[i+1:])) // state, ppid, …
	if len(f) < 2 {
		return -1
	}
	ppid, err := strconv.Atoi(f[1])
	if err != nil {
		return -1
	}
	return ppid
}

// Guard is deferred first by every caller of Open: on a panic it restores
// the terminal and panics again; otherwise it just restores.
func Guard(t *Terminal) {
	r := recover()
	if t != nil {
		_ = t.Restore()
	}
	if r != nil {
		panic(r)
	}
}
