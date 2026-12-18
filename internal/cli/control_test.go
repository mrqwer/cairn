package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
)

// A restart of a running conversation stops its tool in the pane and
// resumes the same native conversation there, on the same account, never
// two at once.
func TestAgentsRestartRunningResumesInPane(t *testing.T) {
	dir, _ := accountsTestEnv(t)
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(7), Cwd: t.TempDir(),
		LaunchArgv: []string{"fake"}, State: conv.StateStopped, CreatedAt: findT0, LastActivityAt: findT0})
	c := onlyConv(t, dir)

	var mu sync.Mutex
	var runs [][]string
	var live, maxLive atomic.Int32
	started := make(chan struct{}, 4)
	old := runTool
	t.Cleanup(func() { runTool = old })
	runTool = func(ctx context.Context, argv, _ []string, _ string) (int, error) {
		if n := live.Add(1); n > maxLive.Load() {
			maxLive.Store(n)
		}
		defer live.Add(-1)
		mu.Lock()
		runs = append(runs, argv)
		first := len(runs) == 1
		mu.Unlock()
		started <- struct{}{}
		if first {
			<-ctx.Done()
			return -1, nil
		}
		return 0, nil
	}
	paneDone := make(chan string, 1)
	go func() {
		out, _ := runHost(t, "x", "agent", "pane", c.ID, "--now")
		paneDone <- out
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the pane did not start the tool")
	}
	out := mustRun(t, "", "agent", "restart", c.ID)
	if !strings.Contains(out, "restarted") {
		t.Fatalf("restart:\n%s", out)
	}
	var paneOut string
	select {
	case paneOut = <-paneDone:
	case <-time.After(10 * time.Second):
		t.Fatal("the pane did not finish")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(runs) != 2 || maxLive.Load() != 1 {
		t.Fatalf("runs %q, at most %d at once\n%s", runs, maxLive.Load(), paneOut)
	}
	for _, r := range runs {
		if strings.Join(r[1:], " ") != "resume "+nativeUUID(7) {
			t.Fatalf("argv %q", r)
		}
	}
	if got := onlyConv(t, dir); got.Account != "" {
		t.Fatalf("the restart changed the account: %+v", got)
	}
}

// A conversation that does not run is opened in its pane, without the
// tmux client moving.
func TestAgentsRestartNotRunningOpens(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "up")
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "one")
	c := onlyConv(t, dir)
	_ = os.RemoveAll(filepath.Join(dir, "state/cairn/agents/start"))
	out := mustRun(t, "", "agent", "restart", "one")
	if !strings.Contains(out, "does not run") || fd.called("SwitchClientHere") {
		t.Fatalf("calls %v out:\n%s", fd.calls, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/agents/start", c.ID)); err != nil {
		t.Fatalf("not started: %v", err)
	}
}

// A running conversation whose native id is unknown is not restarted: a
// relaunch would start a new one.
func TestAgentsRestartNeedsNativeID(t *testing.T) {
	dir, _ := accountsTestEnv(t)
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(8), Cwd: t.TempDir(),
		LaunchArgv: []string{"fake"}, State: conv.StateStopped, CreatedAt: findT0, LastActivityAt: findT0})
	c := onlyConv(t, dir)
	if _, err := testStore(dir).Update(c.ID, func(r *conv.Conversation) error { r.NativeID = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	rel, err := testStore(dir).AcquireLock("fake", "cairn-"+c.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	if _, err := runHost(t, "", "agent", "restart", c.ID); err == nil || !strings.Contains(err.Error(), "id is not known") {
		t.Fatalf("restart without an id: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(testStore(dir).Dir, "switch")); len(ents) != 0 {
		t.Fatal("a restart was requested")
	}
}

func TestProjectStop(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	if _, err := runHost(t, "", "project", "stop", "nope"); err == nil {
		t.Fatal("unknown project accepted")
	}
	if out := mustRun(t, "", "project", "stop", "demo"); !strings.Contains(out, "nothing to stop") || len(fd.mutations()) != 0 {
		t.Fatalf("no session: %v\n%s", fd.mutations(), out)
	}
	putConvs(t, dir, conv.Conversation{ID: "01A", Tool: "claude", NativeID: "a", Cwd: dir, Project: "demo", State: conv.StateWorking})
	mustRun(t, "", "sync", "demo")
	// A session cairn does not manage, of the same name, is never closed.
	fd.sessions = append(fd.sessions, &fSession{id: "$99", name: "other"})
	out := mustRun(t, "", "project", "stop", "demo", "--plan")
	if !strings.Contains(out, "would close") || !strings.Contains(out, "running conversations") || len(fd.sessions) != 2 {
		t.Fatalf("plan:\n%s\nsessions %d", out, len(fd.sessions))
	}
	if _, err := runHost(t, "", "project", "stop", "demo"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("no terminal, no --yes: %v", err)
	}
	if len(fd.sessions) != 2 {
		t.Fatal("refused stop closed a session")
	}
	out = mustRun(t, "", "project", "stop", "demo", "--yes")
	if !strings.Contains(out, "stopped project demo") || !strings.Contains(out, "not undoable") || len(fd.sessions) != 1 || fd.sessions[0].id != "$99" {
		t.Fatalf("out:\n%s\nsessions %d", out, len(fd.sessions))
	}
	if !strings.Contains(readFile(t, projectPath(t, "demo")), `id = "demo"`) || strings.Contains(readFile(t, projectPath(t, "demo")), "archived") {
		t.Fatal("stop changed the project file")
	}
}

// A pane that runs a program (not a shell, not a cairn agent pane) holds
// work the stop would lose: the plan names it and the stop refuses
// without --force, also with --yes.
func TestProjectStopUnsavedWork(t *testing.T) {
	_, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "sync", "demo")
	s := fd.session(t, "demo")
	s.windows[0].panes[0].cmd = "nvim"
	s.windows = append(s.windows, &fWindow{id: "@90", key: "demo/agent", name: "agent",
		panes: []*fPane{{id: "%90", key: "demo/agent/0", cmd: "claude", agent: "01X"}, {id: "%91", key: "demo/agent/1", cmd: "zsh"}}})
	out := mustRun(t, "", "project", "stop", "demo", "--plan")
	if !strings.Contains(out, "unsaved work: window "+s.windows[0].name) || !strings.Contains(out, "nvim") ||
		strings.Contains(out, "claude") || strings.Contains(out, "zsh") {
		t.Fatalf("plan:\n%s", out)
	}
	_, err := runHost(t, "", "project", "stop", "demo", "--yes")
	if err == nil || !strings.Contains(err.Error(), "nvim") || !strings.Contains(err.Error(), "--force") || fd.called("KillSession") {
		t.Fatalf("stop with unsaved work: %v", err)
	}
	if out := mustRun(t, "", "project", "stop", "demo", "--yes", "--force"); !strings.Contains(out, "stopped project demo") || !fd.called("KillSession") {
		t.Fatalf("forced stop:\n%s", out)
	}
}

// The stop of the session the command runs in (its own pane would close)
// is refused without --force.
func TestProjectStopOwnSession(t *testing.T) {
	_, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "sync", "demo")
	s := fd.session(t, "demo")
	fd.socketPath = "/tmp/tmux-0/lab"
	t.Setenv("TMUX", "/tmp/tmux-0/lab,1,0")
	t.Setenv("TMUX_PANE", s.windows[0].panes[0].id)
	out := mustRun(t, "", "project", "stop", "demo", "--plan")
	if !strings.Contains(out, "you are in this session") {
		t.Fatalf("plan:\n%s", out)
	}
	if _, err := runHost(t, "", "project", "stop", "demo", "--yes"); err == nil || !strings.Contains(err.Error(), "you are in") || fd.called("KillSession") {
		t.Fatalf("stop of the own session: %v", err)
	}
	// Another server's pane of the same id is not this session.
	fd.socketPath = "/tmp/tmux-0/other"
	if out := mustRun(t, "", "project", "stop", "demo", "--plan"); strings.Contains(out, "you are in") {
		t.Fatalf("plan names another server's pane:\n%s", out)
	}
	fd.socketPath = "/tmp/tmux-0/lab"
	mustRun(t, "", "project", "stop", "demo", "--yes", "--force")
	if !fd.called("KillSession") {
		t.Fatal("forced stop did not close the session")
	}
}

// On a real tmux server (private socket): a pane running a program is
// found by its foreground command and keeps the session alive until
// --force.
func TestProjectStopRealTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not in PATH")
	}
	_, _ = wsTestEnv(t)
	t.Setenv("SHELL", "/bin/sh")
	socket := fmt.Sprintf("cairn-test-stop-%d-%d", os.Getpid(), cliSocketSeq.Add(1))
	useRealTmux(t, socket)
	tm := func(args ...string) (string, error) {
		out, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() {
		path, err := tm("display-message", "-p", "#{socket_path}")
		_, _ = tm("kill-server")
		if p := strings.TrimSpace(path); err == nil && filepath.Base(p) == socket {
			_ = os.Remove(p)
		}
	})
	if out, err := tm("-f", "/dev/null", "new-session", "-d", "-s", "cairn-test-holder"); err != nil {
		t.Fatalf("start test server: %v: %s", err, out)
	}
	mustRun(t, "", "project", "add", "demo", "--root", t.TempDir())
	mustRun(t, "", "--socket", socket, "apply", "--yes")
	if out, err := tm("send-keys", "-t", "=demo:", "exec sleep 300", "Enter"); err != nil {
		t.Fatalf("send-keys: %v: %s", err, out)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if out, _ := tm("display-message", "-p", "-t", "=demo:", "#{pane_current_command}"); strings.TrimSpace(out) == "sleep" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the pane did not start sleep")
		}
	}
	if _, err := runHost(t, "", "--socket", socket, "project", "stop", "demo", "--yes"); err == nil || !strings.Contains(err.Error(), "sleep") {
		t.Fatalf("stop with sleep running: %v", err)
	}
	if _, err := tm("has-session", "-t", "=demo"); err != nil {
		t.Fatal("refused stop closed the session")
	}
	mustRun(t, "", "--socket", socket, "project", "stop", "demo", "--yes", "--force")
	if _, err := tm("has-session", "-t", "=demo"); err == nil {
		t.Fatal("forced stop left the session")
	}
}

// A restart cuts off a conversation that works or waits on a permission
// prompt: the question names the state, and off a terminal it needs --yes.
func TestAgentsRestartBusyNeedsYes(t *testing.T) {
	for _, c := range []struct{ state, waiting, word string }{
		{conv.StateWorking, "", "working"},
		{conv.StateWaiting, conv.WaitingPermission, "permission prompt"},
	} {
		t.Run(c.word, func(t *testing.T) {
			dir, _ := accountsTestEnv(t)
			putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(9), Cwd: t.TempDir(),
				LaunchArgv: []string{"fake"}, State: c.state, WaitingFor: c.waiting, CreatedAt: findT0, LastActivityAt: findT0})
			cv := onlyConv(t, dir)
			rel, err := testStore(dir).AcquireLock("fake", "cairn-"+cv.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer rel()
			_, err = runHost(t, "", "agent", "restart", cv.ID)
			if err == nil || !strings.Contains(err.Error(), c.word) || !strings.Contains(err.Error(), "--yes") {
				t.Fatalf("restart of a busy conversation: %v", err)
			}
			if ents, _ := os.ReadDir(filepath.Join(testStore(dir).Dir, "switch")); len(ents) != 0 {
				t.Fatal("a restart was requested")
			}
		})
	}
}
