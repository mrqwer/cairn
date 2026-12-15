//go:build linux

package term

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("TERM_TEST_CHILD"); mode != "" {
		os.Exit(runChild(mode))
	}
	os.Exit(m.Run())
}

// runChild is the test binary re-run on a pty slave: it opens the
// terminal, draws READY and then does what mode says.
func runChild(mode string) int {
	t, err := Open(os.Stdin, os.Stdout, os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	defer Guard(t)
	w, h, err := t.Size()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	frame := NewBuffer(w, h)
	frame.Put(0, 0, "READY", Style{Bold: true})
	if mode == "panic" {
		if err := t.Draw(frame, true); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		panic("boom")
	}
	if mode == "drawpanic" {
		if err := t.Draw(frame, true); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		bad := frame.Clone()
		bad.Cells = bad.Cells[:3] // Diff indexes past the end
		_ = t.Draw(bad, true)     // within the frame interval: drawn by the timer goroutine
		time.Sleep(10 * time.Second)
		return 4
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := t.Events(ctx)
	if err := t.Draw(frame, true); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	for ev := range events {
		if ev.Signal != nil {
			_ = t.Restore()
			return 0
		}
		if ev.Cont || ev.Resize {
			if err := t.Draw(frame, true); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 3
			}
		}
	}
	return 0
}

type child struct {
	cmd    *exec.Cmd
	log    *ptyLog
	slave  *os.File
	saved  *unix.Termios
	stderr *syncBuffer
	done   chan struct{} // closed when the child has exited
	err    error         // its exit, valid once done is closed
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// startChild re-runs the test binary on a fresh pty slave in its own
// process group (so its kill(0, SIGTSTP) stops only itself) and waits for
// its first frame.
func startChild(t *testing.T, mode string) *child {
	return startChildAttr(t, mode, &syscall.SysProcAttr{Setpgid: true})
}

func startChildAttr(t *testing.T, mode string, attr *syscall.SysProcAttr) *child {
	t.Helper()
	master, slave := openPTY(t)
	c := &child{log: readMaster(master), slave: slave, saved: getTermios(t, slave), stderr: &syncBuffer{}, done: make(chan struct{})}
	c.cmd = exec.Command(os.Args[0], "-test.run=^$")
	c.cmd.Env = append(os.Environ(), "TERM_TEST_CHILD="+mode, "TERM=xterm-256color", "GORACE=atexit_sleep_ms=0")
	c.cmd.Stdin, c.cmd.Stdout, c.cmd.Stderr = slave, slave, c.stderr
	c.cmd.SysProcAttr = attr
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { c.err = c.cmd.Wait(); close(c.done) }()
	t.Cleanup(func() {
		_ = c.cmd.Process.Kill()
		select {
		case <-c.done:
		case <-time.After(5 * time.Second):
		}
	})
	return c
}

func (c *child) wait(t *testing.T) error {
	t.Helper()
	select {
	case <-c.done:
		return c.err
	case <-time.After(10 * time.Second):
		t.Fatalf("child did not exit; output %q stderr %q", c.log.String(), c.stderr.String())
		return nil
	}
}

// assertRestored checks the slave's termios equal those saved before the
// child started and that the output after `from` leaves the alt screen and
// shows the cursor.
func (c *child) assertRestored(t *testing.T, from int) {
	t.Helper()
	out := c.log.waitFor(t, "restore sequence", func(s string) bool {
		return len(s) >= from && strings.Contains(s[from:], "\x1b[?1049l") && strings.Contains(s[from:], "\x1b[?25h")
	})
	_ = out
	deadline := time.Now().Add(5 * time.Second)
	for !sameTermios(getTermios(t, c.slave), c.saved) {
		if time.Now().After(deadline) {
			t.Fatalf("termios not restored: %+v, want %+v", getTermios(t, c.slave), c.saved)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func hasReady(s string) bool { return strings.Contains(s, "READY") }

func TestRestoreOnPanicPTY(t *testing.T) {
	c := startChild(t, "panic")
	err := c.wait(t)
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("child exit %v, stderr %q", err, c.stderr.String())
	}
	if !strings.Contains(c.stderr.String(), "panic: boom") {
		t.Errorf("panic not re-raised: %q", c.stderr.String())
	}
	c.log.waitFor(t, "first frame", hasReady)
	c.assertRestored(t, 0)
}

func TestRestoreOnSIGHUP(t *testing.T) {
	c := startChild(t, "hup")
	c.log.waitFor(t, "first frame", hasReady)
	if err := c.cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if err := c.wait(t); err != nil {
		t.Fatalf("child exit %v, stderr %q", err, c.stderr.String())
	}
	c.assertRestored(t, 0)
}

func TestRestoreOnSIGTERM(t *testing.T) {
	c := startChild(t, "term")
	c.log.waitFor(t, "first frame", hasReady)
	if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := c.wait(t); err != nil {
		t.Fatalf("child exit %v, stderr %q", err, c.stderr.String())
	}
	c.assertRestored(t, 0)
}

func procState(pid int) byte {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 || i+2 >= len(b) {
		return 0
	}
	return b[i+2]
}

func TestStopContRedraws(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no /proc to observe a stopped process")
	}
	c := startChild(t, "stop")
	first := c.log.waitFor(t, "first frame", hasReady)
	mark := len(first)
	if err := c.cmd.Process.Signal(syscall.SIGTSTP); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for procState(c.cmd.Process.Pid) != 'T' {
		if time.Now().After(deadline) {
			t.Fatalf("child never stopped; output %q", c.log.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.assertRestored(t, mark)
	stopped := c.log.String()
	if strings.Contains(stopped[mark:], "READY") {
		t.Fatal("drew while stopping")
	}
	if err := c.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	after := c.log.waitFor(t, "redraw after SIGCONT", func(s string) bool {
		return strings.Contains(s[len(stopped):], "READY")
	})
	tail := after[len(stopped):]
	if !strings.Contains(tail, "\x1b[?1049h") || !strings.Contains(tail, "\x1b[?25l") {
		t.Errorf("did not re-enter the alt screen: %q", tail)
	}
	if i, j := strings.Index(tail, "\x1b[?1049h"), strings.Index(tail, "READY"); i > j {
		t.Errorf("redrew before re-entering: %q", tail)
	}
	if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := c.wait(t); err != nil {
		t.Fatalf("child exit %v, stderr %q", err, c.stderr.String())
	}
}

func TestRestoreOnTimerPanic(t *testing.T) {
	c := startChild(t, "drawpanic")
	err := c.wait(t)
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("child exit %v, stderr %q", err, c.stderr.String())
	}
	if !strings.Contains(c.stderr.String(), "panic: runtime error") {
		t.Errorf("panic not re-raised: %q", c.stderr.String())
	}
	c.assertRestored(t, 0)
}

// An orphaned process group (here: a new session, as in a tmux popup
// whose shell is the session leader) has no shell to continue it, so
// SIGTSTP must not stop it: the UI keeps running and redraws.
func TestStopOrphanedDoesNotStop(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no /proc to observe a stopped process")
	}
	c := startChildAttr(t, "stop", &syscall.SysProcAttr{Setsid: true})
	first := c.log.waitFor(t, "first frame", hasReady)
	if err := c.cmd.Process.Signal(syscall.SIGTSTP); err != nil {
		t.Fatal(err)
	}
	c.log.waitFor(t, "redraw instead of a stop", func(s string) bool {
		return strings.Contains(s[len(first):], "READY")
	})
	time.Sleep(100 * time.Millisecond)
	if st := procState(c.cmd.Process.Pid); st == 'T' {
		t.Fatal("orphaned child stopped")
	}
	if strings.Contains(c.log.String()[len(first):], "\x1b[?1049l") {
		t.Error("left the alt screen without stopping")
	}
	if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := c.wait(t); err != nil {
		t.Fatalf("child exit %v, stderr %q", err, c.stderr.String())
	}
}

func TestSuspendIgnoresSIGINTAndResumes(t *testing.T) {
	master, slave := openPTY(t)
	log := readMaster(master)
	term, err := Open(slave, slave, func(string) string { return "xterm" })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = term.Restore() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := term.Events(ctx) // watches SIGINT, so the signal below cannot kill the test
	if err := term.Suspend(); err != nil {
		t.Fatal(err)
	}
	if err := unix.Kill(os.Getpid(), unix.SIGINT); err != nil { // Ctrl-C in the handoff child
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	select {
	case ev := <-events:
		t.Fatalf("SIGINT during a handoff delivered %+v", ev)
	default:
	}
	mark := len(log.String())
	if err := term.Resume(); err != nil {
		t.Fatal(err)
	}
	log.waitFor(t, "re-entered", func(s string) bool { return strings.Contains(s[mark:], "\x1b[?1049h") })
	if raw := getTermios(t, slave); raw.Lflag&unix.ICANON != 0 {
		t.Error("not raw after Resume")
	}
	if _, err := master.Write([]byte("k")); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if len(ev.Keys) != 1 || ev.Keys[0].Rune != 'k' {
			t.Errorf("event %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not reading after Resume")
	}
	// Restore while suspended keeps Resume working: the terminal is
	// already restored and the handoff may still come back.
	if err := term.Suspend(); err != nil {
		t.Fatal(err)
	}
	if err := term.Restore(); err != nil {
		t.Fatal(err)
	}
	mark = len(log.String())
	if err := term.Resume(); err != nil {
		t.Fatal(err)
	}
	log.waitFor(t, "re-entered after Restore", func(s string) bool { return strings.Contains(s[mark:], "\x1b[?1049h") })
}

func TestOpenRefusesDumbAndNonTTY(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pr.Close(); _ = pw.Close() }()
	xterm := func(string) string { return "xterm" }
	if _, err := Open(pr, pw, xterm); !errors.Is(err, ErrNotTerminal) {
		t.Errorf("pipes: %v", err)
	}
	master, slave := openPTY(t)
	_ = master
	if _, err := Open(slave, pw, xterm); !errors.Is(err, ErrNotTerminal) {
		t.Errorf("pipe out: %v", err)
	}
	if _, err := Open(pr, slave, xterm); !errors.Is(err, ErrNotTerminal) {
		t.Errorf("pipe in: %v", err)
	}
	before := getTermios(t, slave)
	dumb := func(k string) string {
		if k == "TERM" {
			return "dumb"
		}
		return ""
	}
	if _, err := Open(slave, slave, dumb); !errors.Is(err, ErrNotTerminal) {
		t.Errorf("TERM=dumb: %v", err)
	}
	if !sameTermios(before, getTermios(t, slave)) {
		t.Error("a refused Open changed the terminal")
	}
	if ErrNotTerminal.Error() != "cairn ui needs a terminal" {
		t.Errorf("message %q", ErrNotTerminal)
	}
}

func TestOpenRawAndRestoreIdempotent(t *testing.T) {
	master, slave := openPTY(t)
	log := readMaster(master)
	before := getTermios(t, slave)
	term, err := Open(slave, slave, func(string) string { return "xterm" })
	if err != nil {
		t.Fatal(err)
	}
	raw := getTermios(t, slave)
	if raw.Lflag&(unix.ICANON|unix.ECHO|unix.ISIG) != 0 || raw.Oflag&unix.OPOST != 0 || raw.Iflag&unix.ICRNL != 0 {
		t.Errorf("not raw: %+v", raw)
	}
	log.waitFor(t, "enter sequence", func(s string) bool { return strings.Contains(s, "\x1b[?1049h\x1b[?25l\x1b[?2004h") })
	if w, h, err := term.Size(); err != nil || w != 80 || h != 24 {
		t.Errorf("size %d×%d %v", w, h, err)
	}
	if err := term.Restore(); err != nil {
		t.Fatal(err)
	}
	if err := term.Restore(); err != nil {
		t.Fatal(err)
	}
	s := log.waitFor(t, "restore sequence", func(s string) bool { return strings.Contains(s, "\x1b[?2004l\x1b[?25h\x1b[?1049l") })
	if n := strings.Count(s, "\x1b[?1049l"); n != 1 {
		t.Errorf("restore written %d times", n)
	}
	if !sameTermios(before, getTermios(t, slave)) {
		t.Error("termios not restored")
	}
}

func TestEventsKeysAndResize(t *testing.T) {
	master, slave := openPTY(t)
	readMaster(master)
	term, err := Open(slave, slave, func(string) string { return "xterm" })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = term.Restore() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := term.Events(ctx)
	if _, err := master.Write([]byte("q\x1b[A")); err != nil {
		t.Fatal(err)
	}
	var keys []Key
	timeout := time.After(5 * time.Second)
	for len(keys) < 2 {
		select {
		case ev := <-events:
			keys = append(keys, ev.Keys...)
		case <-timeout:
			t.Fatalf("keys %+v", keys)
		}
	}
	if keys[0].Rune != 'q' || keys[1].Code != KeyUp {
		t.Errorf("keys %+v", keys)
	}
	if _, err := master.Write([]byte("\x1b")); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if len(ev.Keys) != 1 || ev.Keys[0].Code != KeyEsc {
			t.Errorf("lone esc gave %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lone Esc never flushed")
	}
	if err := unix.Kill(os.Getpid(), unix.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if !ev.Resize {
			t.Errorf("event %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no resize event")
	}
	cancel()
	for range events { // closes after ctx is done
	}
}

func TestSuspendStopsReading(t *testing.T) {
	master, slave := openPTY(t)
	log := readMaster(master)
	before := getTermios(t, slave)
	term, err := Open(slave, slave, func(string) string { return "xterm" })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = term.Restore() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := term.Events(ctx)
	if err := term.Suspend(); err != nil {
		t.Fatal(err)
	}
	if !sameTermios(before, getTermios(t, slave)) {
		t.Error("suspend did not restore termios")
	}
	if _, err := master.Write([]byte("abc\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	fds := []unix.PollFd{{Fd: int32(slave.Fd()), Events: unix.POLLIN}}
	if n, err := unix.Poll(fds, 1000); err != nil || n != 1 {
		t.Fatalf("input taken while suspended (poll %d %v)", n, err)
	}
	p := make([]byte, 16)
	n, _ := slave.Read(p)
	if string(p[:n]) != "abc\n" {
		t.Errorf("child would read %q", p[:n])
	}
	select {
	case ev := <-events:
		t.Errorf("event while suspended: %+v", ev)
	default:
	}
	mark := len(log.String())
	if err := term.Resume(); err != nil {
		t.Fatal(err)
	}
	b := NewBuffer(80, 24)
	b.Put(0, 3, "after", Style{})
	if err := term.Draw(b, true); err != nil {
		t.Fatal(err)
	}
	s := log.waitFor(t, "full redraw", func(s string) bool { return strings.Contains(s[mark:], "after") })
	if !strings.Contains(s[mark:], "\x1b[24;1H") || !strings.Contains(s[mark:], "\x1b[1;1H") {
		t.Errorf("resume did not redraw fully: %q", s[mark:])
	}
	if _, err := master.Write([]byte("z")); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if len(ev.Keys) != 1 || ev.Keys[0].Rune != 'z' {
			t.Errorf("event %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading did not resume")
	}
}

func TestEventsHangupOnEOF(t *testing.T) {
	master, slave := openPTY(t)
	readMaster(master)
	term, err := Open(slave, slave, func(string) string { return "xterm" })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = term.Restore() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := term.Events(ctx)
	_ = master.Close() // the popup closes: reads on the slave fail
	select {
	case ev := <-events:
		if ev.Signal != syscall.SIGHUP {
			t.Errorf("event %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no hangup after the terminal went away")
	}
}

// fakeTerminal is a Terminal without a tty, writing to w.
func fakeTerminal(w *syncBuffer) *Terminal {
	return &Terminal{w: w, state: stateActive}
}

func TestDrawCoalescesFrames(t *testing.T) {
	var out syncBuffer
	term := fakeTerminal(&out)
	b := NewBuffer(10, 2)
	for i := 0; i < 20; i++ {
		b.Put(0, 0, fmt.Sprintf("f%02d", i), Style{})
		if err := term.Draw(b, true); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(out.String(), "f19") {
		if time.Now().After(deadline) {
			t.Fatalf("last frame never drawn: %q", out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	s := out.String()
	if n := strings.Count(s, "\x1b[?2026h"); n > 3 {
		t.Errorf("%d frames written for a burst, want them coalesced", n)
	}
	if strings.Count(s, "\x1b[?2026h") != strings.Count(s, "\x1b[?2026l") {
		t.Errorf("unbalanced synchronized output: %q", s)
	}
	if strings.Contains(s, "f10") {
		t.Errorf("intermediate frame written: %q", s)
	}
}

func TestDrawOneWritePerFrame(t *testing.T) {
	var cw countWriter
	term := &Terminal{w: &cw, state: stateActive}
	b := NewBuffer(10, 3)
	b.Put(0, 0, "abc", Style{Bold: true})
	if err := term.Draw(b, true); err != nil {
		t.Fatal(err)
	}
	if cw.n != 1 {
		t.Errorf("%d writes for one frame", cw.n)
	}
}

type countWriter struct{ n int }

func (c *countWriter) Write(p []byte) (int, error) { c.n++; return len(p), nil }

func TestGuardRestoresAndRepanics(t *testing.T) {
	var out syncBuffer
	term := fakeTerminal(&out)
	defer func() {
		if r := recover(); r != "boom" {
			t.Errorf("recovered %v", r)
		}
		if !strings.Contains(out.String(), "\x1b[?1049l") {
			t.Errorf("not restored: %q", out.String())
		}
	}()
	func() {
		defer Guard(term)
		panic("boom")
	}()
}
