//go:build linux || darwin

package host

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// term is the tool running on a pty.
type term struct {
	ptm     *os.File
	cmd     *exec.Cmd
	inMu    sync.Mutex
	copied  chan struct{} // closed when all output was shown
	restore func()
}

// startTerm starts the tool on a new pty whose output goes to o.Out; with
// o.Console this process's terminal is put in raw mode and its size is
// passed on.
func startTerm(o termOptions) (*term, error) {
	ptm, name, err := openPty()
	if err != nil {
		return nil, err
	}
	pts, err := os.OpenFile(name, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		_ = ptm.Close()
		return nil, err
	}
	ws := &unix.Winsize{Row: 24, Col: 80}
	if o.Console {
		if w, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); err == nil && w.Col > 0 {
			ws = w
		}
	}
	ctl(ptm, func(fd int) { _ = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, ws) })
	cmd := exec.Command(o.Bin, o.Args...)
	cmd.Env, cmd.Dir = o.Env, o.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pts, pts, pts
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	err = cmd.Start()
	_ = pts.Close()
	if err != nil {
		_ = ptm.Close()
		return nil, err
	}
	t := &term{ptm: ptm, cmd: cmd, copied: make(chan struct{}), restore: func() {}}
	if o.Console {
		t.restore = rawTerminal()
		stop := t.follow()
		r := t.restore
		t.restore = func() { stop(); r() }
	}
	go func() {
		_, _ = io.Copy(o.Out, ptm) // ends with EIO once the tool and its children closed the pty
		close(t.copied)
	}()
	return t, nil
}

func (t *term) pid() int { return t.cmd.Process.Pid }

func (t *term) write(b []byte) error {
	t.inMu.Lock()
	defer t.inMu.Unlock()
	_, err := t.ptm.Write(b)
	return err
}

// hangup ends the session as a closed terminal does: SIGHUP to the tool's
// process group.
func (t *term) hangup() { _ = unix.Kill(-t.cmd.Process.Pid, unix.SIGHUP) }

// drainWait bounds the wait for the last output: a child the tool left
// running may hold the pty open.
const drainWait = 2 * time.Second

// wait waits for the tool to end and gives the terminal back. The code is
// the tool's exit code, 128+n when signal n ended it.
func (t *term) wait() (int, error) {
	err := t.cmd.Wait()
	select {
	case <-t.copied:
	case <-time.After(drainWait):
	}
	_ = t.ptm.Close()
	t.restore()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return ee.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// follow passes on the terminal's size changes.
func (t *term) follow() (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, unix.SIGWINCH)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-ch:
				if w, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); err == nil {
					ctl(t.ptm, func(fd int) { _ = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, w) })
				}
			}
		}
	}()
	return func() { signal.Stop(ch); close(done) }
}

// isConsole reports whether stdin and stdout are a terminal.
func isConsole() bool {
	_, e1 := unix.IoctlGetTermios(int(os.Stdin.Fd()), ioctlGetTermios)
	_, e2 := unix.IoctlGetTermios(int(os.Stdout.Fd()), ioctlGetTermios)
	return e1 == nil && e2 == nil
}

// rawTerminal hands this terminal over to the tool: every key goes to it
// as is.
func rawTerminal() (restore func()) {
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		return func() {}
	}
	t := *old
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB
	t.Cflag |= unix.CS8
	t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
	if unix.IoctlSetTermios(fd, ioctlSetTermios, &t) != nil {
		return func() {}
	}
	return func() {
		// Modes a killed tool leaves on: focus reports, mouse, paste, hidden cursor (not the
		// alternate screen: leaving one never entered moves the cursor).
		_, _ = os.Stdout.WriteString("\x1b[?1004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?25h\x1b[0m")
		_ = unix.IoctlSetTermios(fd, ioctlSetTermios, old)
	}
}

// ctl runs fn on f's descriptor without taking f out of the poller (as
// f.Fd would: a blocked Read could then not be woken by Close).
func ctl(f *os.File, fn func(fd int)) {
	if rc, err := f.SyscallConn(); err == nil {
		_ = rc.Control(func(fd uintptr) { fn(int(fd)) })
	}
}

// consoleKeys passes this terminal's keys to fn until reading fails.
func consoleKeys(fn func([]byte) error) { _, _ = io.Copy(writerFunc(fn), os.Stdin) }
