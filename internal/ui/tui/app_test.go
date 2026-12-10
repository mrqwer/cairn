package tui_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/tmux"
	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/ui/tui"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/viewtest"
	"github.com/mrqwer/cairn/internal/workspace"
)

// openPTY opens a private pty pair (80×24) through /dev/ptmx, skipping the
// test when the machine has none. Neither end becomes a controlling
// terminal. Every ioctl goes through SyscallConn, not Fd, which would
// switch a file to blocking mode so that Close could not interrupt a Read.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	ioctl := func(f *os.File, do func(fd int) error) error {
		rc, err := f.SyscallConn()
		if err != nil {
			return err
		}
		var ioErr error
		if err := rc.Control(func(fd uintptr) { ioErr = do(int(fd)) }); err != nil {
			return err
		}
		return ioErr
	}
	var n int
	if err := ioctl(master, func(fd int) error {
		var err error
		if n, err = unix.IoctlGetInt(fd, unix.TIOCGPTN); err != nil {
			return err
		}
		return unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	}); err != nil {
		_ = master.Close()
		t.Skipf("no pty available: %v", err)
	}
	slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		t.Skipf("no pty available: %v", err)
	}
	if err := ioctl(slave, func(fd int) error {
		return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 100})
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close(); _ = master.Close() })
	return master, slave
}

// screenLog collects what the UI writes to the terminal.
type screenLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func readScreen(master *os.File) *screenLog {
	l := &screenLog{}
	go func() {
		p := make([]byte, 4096)
		for {
			n, err := master.Read(p)
			l.mu.Lock()
			l.buf.Write(p[:n])
			l.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return l
}

func (l *screenLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *screenLog) waitFor(t *testing.T, what string, subs ...string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s, ok := l.String(), true
		for _, sub := range subs {
			ok = ok && strings.Contains(s, sub)
		}
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; output %q", what, l.String())
}

// startApp runs the event loop over src on a private pty and returns the
// terminal's output, the master (the user's keyboard) and Run's result.
func startApp(t *testing.T, src view.Source, o tui.Options, w *view.Watcher) (*screenLog, *os.File, <-chan error) {
	t.Helper()
	master, slave := openPTY(t)
	out := readScreen(master)
	tm, err := term.Open(slave, slave, func(string) string { return "xterm-256color" })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer term.Guard(tm)
		done <- tui.Run(ctx, tm, tui.New(src, o), src, w)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Error("Run did not return after its context ended")
		}
	})
	return out, master, done
}

func waitDone(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}

func TestAppFirstFrameWithoutNowParts(t *testing.T) {
	f := emptyFake()
	f.WS = workspaceData()
	f.AgentsData = view.AgentsStatus{Counts: map[string]int{conv.StateWorking: 1}}
	f.HubData = hubData()
	release := make(chan struct{})
	f.Block = map[string]chan struct{}{"Hub": release}
	out, master, done := startApp(t, f, tui.Options{}, nil)

	// The first frame does not wait for the hub: the Now line has its
	// other parts, and the start screen its data.
	out.waitFor(t, "the first frame", "Workspaces", "api", "1 working")
	if strings.Contains(out.String(), "need attention") {
		t.Fatal("hub part drawn before the hub loaded")
	}
	if f.Calls("Hub") != 1 {
		t.Fatalf("hub loads %d, want 1 (blocked)", f.Calls("Hub"))
	}
	close(release)
	out.waitFor(t, "the hub part of the Now line", "1 config item needs attention")

	if _, err := master.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	waitDone(t, done)
	// The start screen was chosen from the agent records alone.
	if f.Calls("Agents") == 0 {
		t.Fatal("start screen not chosen from Agents")
	}
}

func TestAppStartsOnTasksWhenWaiting(t *testing.T) {
	f := dataFake()
	f.AgentsData = view.AgentsStatus{Counts: map[string]int{conv.StateWaiting: 1}}
	out, master, done := startApp(t, f, tui.Options{}, nil)
	out.waitFor(t, "the Tasks screen", "Fix login", "1 waiting for you")
	_, _ = master.Write([]byte("q"))
	waitDone(t, done)
}

func TestAppSlowStartShowsLoading(t *testing.T) {
	f := emptyFake()
	f.SettingList = []view.SettingJSON{{Key: "tasks.branch_prefix", Value: "task", Layer: "defaults", File: "embedded"}}
	release := make(chan struct{})
	f.Block = map[string]chan struct{}{"Workspace": release}
	out, master, done := startApp(t, f, tui.Options{}, nil)
	out.waitFor(t, "the loading state after 150 ms", view.LoadingText(view.ScreenWorkspaces))
	// Keys work while the load is out.
	_, _ = master.Write([]byte("8"))
	out.waitFor(t, "the Settings screen", "tasks.branch_prefix")
	close(release)
	_, _ = master.Write([]byte("q"))
	waitDone(t, done)
}

func TestAppKnowledgeListBeforeStaleness(t *testing.T) {
	f := dataFake()
	release := make(chan struct{})
	f.Block = map[string]chan struct{}{"Staleness": release}
	out, master, done := startApp(t, f, tui.Options{Start: view.ScreenKnowledge}, nil)
	// The list comes from the loader goroutine before staleness ends; the
	// loop applies it (the race detector checks it is the loop).
	out.waitFor(t, "the note list", "Pool sizing", "Deploy steps")
	close(release)
	_, _ = master.Write([]byte("q"))
	waitDone(t, done)
}

func TestAppQuitsOnHangup(t *testing.T) {
	f := emptyFake()
	out, master, done := startApp(t, f, tui.Options{}, nil)
	out.waitFor(t, "the first frame", "Workspaces")
	_ = master.Close() // the popup closed: the terminal is gone
	select {
	case err := <-done:
		var se *tui.SignalError
		if !errors.As(err, &se) || se.Signal != syscall.SIGHUP {
			t.Fatalf("Run after hangup: %v, want a SIGHUP SignalError", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}

// slowTmux is a fake tmux client whose snapshots take a while and are
// counted.
type slowTmux struct {
	mu sync.Mutex
	n  int
}

func (s *slowTmux) Snapshot(ctx context.Context) (tmux.Snapshot, error) {
	s.mu.Lock()
	s.n++
	s.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	return tmux.Snapshot{}, ctx.Err()
}

func (s *slowTmux) PaneIdle(int) (bool, error) { return true, nil }

func (s *slowTmux) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

func TestAppStartupReadsTmuxOnce(t *testing.T) {
	h := viewtest.NewHome(t)
	h.AddProject(workspace.Project{ID: "alpha", Session: "alpha", Root: h.Dir, Status: workspace.StatusActive,
		Windows: []workspace.Window{{Key: "main", Panes: []workspace.Pane{{Title: "shell", Restart: "never"}}}}})
	st := &slowTmux{}
	h.Env.NewTmux = func(string) (view.Tmux, error) { return st, nil }
	atFirst := make(chan int, 1)
	restore := tui.SetFirstFrameHook(func() { atFirst <- st.count() })
	t.Cleanup(restore) // runs after Run ended (cleanups run last-in first-out)
	out, master, done := startApp(t, h.Source(), tui.Options{}, view.NewWatcher(h.Env, time.Now))
	select {
	case n := <-atFirst:
		if n != 1 {
			t.Fatalf("%d tmux snapshots before the first frame, want 1 (the start screen's)", n)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no first frame")
	}
	// The Now line's tmux parts follow: an active project without its
	// session is a project to apply.
	out.waitFor(t, "the deferred Now parts", "alpha", "1 project to apply")
	_, _ = master.Write([]byte("q"))
	waitDone(t, done)
}

func TestAppStaleOnlyOnKnowledge(t *testing.T) {
	f := dataFake() // one stale note of three
	out, master, done := startApp(t, f, tui.Options{Start: view.ScreenWorkspaces}, nil)
	out.waitFor(t, "the first frame", "Workspaces", "api")
	time.Sleep(200 * time.Millisecond)
	if n := f.Calls("Staleness"); n != 0 {
		t.Fatalf("staleness ran %d times off Knowledge", n)
	}
	_, _ = master.Write([]byte("3"))
	out.waitFor(t, "the stale part of the Now line", "Pool sizing", "1 stale note")
	if n := f.Calls("Staleness"); n != 1 {
		t.Fatalf("staleness ran %d times, want 1 (entering Knowledge)", n)
	}
	_, _ = master.Write([]byte("q"))
	waitDone(t, done)
}

func TestAppPollsProjectFiles(t *testing.T) {
	h := viewtest.NewHome(t)
	h.AddProject(workspace.Project{ID: "alpha", Session: "alpha", Root: h.Dir, Status: workspace.StatusActive,
		Windows: []workspace.Window{{Key: "main", Panes: []workspace.Pane{{Title: "shell", Restart: "never"}}}}})
	src := h.Source()
	out, master, done := startApp(t, src, tui.Options{}, view.NewWatcher(h.Env, time.Now))
	out.waitFor(t, "the first project", "alpha")
	h.AddProject(workspace.Project{ID: "bravo", Session: "bravo", Root: h.Dir, Status: workspace.StatusActive,
		Windows: []workspace.Window{{Key: "main", Panes: []workspace.Pane{{Title: "shell", Restart: "never"}}}}})
	out.waitFor(t, "the polled project", "bravo")
	_, _ = master.Write([]byte("q"))
	waitDone(t, done)
}

// A poll's refresh of the Knowledge screen reloads the list only: the
// staleness check (git) runs on entry and r, and the pills it set stay,
// marked with when they were checked.
func TestKnowledgePollKeepsStalePills(t *testing.T) {
	f := dataFake()
	m, c := open(t, f, view.ScreenKnowledge, false)
	if n := f.Calls("Staleness"); n != 1 {
		t.Fatalf("entry: %d staleness checks, want 1", n)
	}
	before := frame(m, 120, 40).Text()
	if !strings.Contains(before, "Pool sizing") || !strings.Contains(before, view.StaleMark) {
		t.Fatalf("entry frame lacks the stale pill:\n%s", before)
	}
	checked := c.now()
	c.add(time.Minute)
	f.NoteList = append(f.NoteList, note("api/new.md", "New note", "how-to", "api"))
	run(t, m, c, m.Refresh(view.ScreenKnowledge))
	if n := f.Calls("Staleness"); n != 1 {
		t.Fatalf("poll refresh ran the staleness check (%d in all)", n)
	}
	after := frame(m, 120, 40).Text()
	for _, want := range []string{"New note", "Pool sizing", view.StaleMark, view.StaleAsOf(checked)} {
		if !strings.Contains(after, want) {
			t.Errorf("after the poll the frame lacks %q:\n%s", want, after)
		}
	}
	// r checks again: fresh pills, no marker.
	press(t, m, c, typed("r")...)
	if n := f.Calls("Staleness"); n != 2 {
		t.Fatalf("r: %d staleness checks in all, want 2", n)
	}
	if s := frame(m, 120, 40).Text(); strings.Contains(s, view.StaleAsOf(checked)) {
		t.Fatalf("marker kept after r:\n%s", s)
	}
}
