package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/testtool"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/keychain"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/testenv"
)

// TestMain lets the test binary act as cairn itself when an agent pane in a
// real-tmux test runs "<self> agents pane <id>" (self is a wrapper script
// setting cairnTestMainEnv).
func TestMain(m *testing.M) {
	maybeRunFakeNvim()
	testtool.MaybeRun()
	// The running-tool scan never sees the machine's real processes.
	confighub.SetRunningToolsForTest(func([]string) ([]string, error) { return nil, nil })
	// The OS switches are pinned to Linux, so every test means the same on
	// a Mac (the macOS tests set them to darwin themselves), and no test
	// reaches a real Keychain.
	serviceOS, notifyOS, goos = "linux", "linux", "linux"
	account.SetGOOSForTest("linux")
	keychain.SetRunnerForTest(keychain.NotFoundRunner{})
	if os.Getenv(cairnTestMainEnv) == "1" {
		cmd := NewRootCmd()
		cmd.SetArgs(os.Args[1:])
		if err := cmd.Execute(); err != nil {
			var ee *ExitError
			if errors.As(err, &ee) {
				os.Exit(ee.Code)
			}
			var ce *ChangedError // as cmd/cairn/main.go
			if errors.As(err, &ce) {
				fmt.Fprintln(os.Stderr, "cairn:", ce)
				os.Exit(ce.ExitCode())
			}
			fmt.Fprintln(os.Stderr, "cairn:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	// Hermetic: run from an agent's pane, the session's variables (its
	// tmux client, its conversation, no-switch, its account's tool
	// directories) must not reach the commands under test.
	for _, k := range []string{"TMUX", "TMUX_PANE", "CAIRN_NO_SWITCH", "CAIRN_CONVERSATION", "CAIRN_ORIGIN",
		"CAIRN_PROFILE", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		_ = os.Unsetenv(k)
	}
	// Every module is on, as before modules existed, and no stamp is
	// written; modules_test.go turns both on where it tests them.
	moduleSet = modules.All
	stampBaseline = func() {}
	// Outside tmux the commands use the default server (of the test's
	// private tmux dir) as before; socket_test.go tests the rule.
	outsideTmuxSocket = func() string { return "" }
	// No test ever reaches a real tmux client (the owner's terminal).
	handoffTmux = func(string) handoffClient { return &fakeHandoff{} }
	// Agent probes must never run a real tool: only fake tools, which
	// tests name by absolute path, are found.
	agentLookPath = func(name string) (string, error) {
		if !filepath.IsAbs(name) {
			return "", exec.ErrNotFound
		}
		return exec.LookPath(name)
	}
	// No test sends a real desktop notification: notify-send is never
	// found unless a test points it at a fake.
	notifyLookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	// Hub doctor probes only find fake tools named by absolute path.
	hubLookPath = func(name string) (string, error) {
		if !filepath.IsAbs(name) {
			return "", exec.ErrNotFound
		}
		return exec.LookPath(name)
	}
	cleanup := testenv.ShortTempDir()
	realHome = hermeticHome()
	code := m.Run()
	cleanup()
	os.Exit(code)
}

// realHome is the HOME the test binary started with: no test may read or
// write below it (hermeticHome moves HOME and the XDG directories away).
var realHome string

// hermeticHome points HOME and every XDG base directory at fresh
// directories under the test's TMPDIR, so a command that a test runs
// without its own environment (cairn doctor's rows, the secrets scan, the
// usage cache) never reads the developer's transcripts or writes into
// their ~/.cache. It returns the HOME it replaced.
func hermeticHome() string {
	old := os.Getenv("HOME")
	root, err := os.MkdirTemp("", "home")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", root)
	for k, sub := range map[string]string{"XDG_CONFIG_HOME": ".config", "XDG_CACHE_HOME": ".cache",
		"XDG_DATA_HOME": ".local/share", "XDG_STATE_HOME": ".local/state"} {
		_ = os.Setenv(k, filepath.Join(root, sub))
	}
	return old
}

const cairnTestMainEnv = "CAIRN_CLI_TEST_MAIN"

// selfScript writes an executable that runs this test binary as cairn.
func selfScript(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "cairn")
	script := "#!/bin/sh\n" + cairnTestMainEnv + "=1 exec '" + strings.ReplaceAll(exe, "'", `'\''`) + "' \"$@\"\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	return p
}

func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(d); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// TestRebootResume: an agent pane survives a simulated reboot (tmux server
// killed, cairn up on an empty server): the pane shows the conversation
// name, the tool is not started while no client is attached, and on the
// first attach (a control-mode client) it is started with resume, not
// start. Runs on an isolated socket; the default server is never used.
func TestRebootResume(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not in PATH")
	}
	dir, _ := wsTestEnv(t)
	t.Setenv("SHELL", "/bin/sh")
	socket := fmt.Sprintf("cairn-test-agents-%d-%d", os.Getpid(), cliSocketSeq.Add(1))
	useRealTmux(t, socket)
	self := selfScript(t)
	oldExe := exePath
	t.Cleanup(func() { exePath = oldExe })
	exePath = func() (string, error) { return self, nil }
	tool := writeFakeAdapter(t, dir, "")
	addProject(t, "demo", dir)

	tm := func(args ...string) (string, error) {
		out, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	t.Cleanup(func() {
		path, err := tm("display-message", "-p", "#{socket_path}")
		_, _ = tm("kill-server")
		if err == nil && filepath.Base(path) == socket {
			_ = os.Remove(path)
		}
	})
	start := func() {
		t.Helper()
		if out, err := tm("-f", "/dev/null", "new-session", "-d", "-s", "cairn-test-holder"); err != nil {
			t.Fatalf("start test server: %v: %s", err, out)
		}
	}
	starts := func() []string {
		var out []string
		lines := strings.Split(toolLog(t, tool), "\n")
		for i, l := range lines {
			if l == "ARGV:" && i+2 < len(lines) {
				out = append(out, strings.TrimSpace(lines[i+1])+" "+strings.TrimSpace(lines[i+2]))
			}
		}
		return out
	}
	paneText := func() string {
		ids, err := tm("list-panes", "-a", "-F", "#{pane_id} #{@cairn_p}")
		if err != nil {
			return ""
		}
		for _, l := range strings.Split(ids, "\n") {
			if id, key, _ := strings.Cut(l, " "); strings.HasPrefix(key, "demo/agent-") {
				out, _ := tm("capture-pane", "-p", "-t", id)
				return out
			}
		}
		return ""
	}

	start()
	mustRun(t, "", "--socket", socket, "up")
	mustRun(t, "", "--socket", socket, "agent", "new", "fake", "--project", "demo", "--name", "reboot me", "--now")
	c := onlyConv(t, dir)
	waitFor(t, "the first start", 10*time.Second, func() bool { return len(starts()) == 1 })
	if got := starts()[0]; got != "start "+c.NativeID {
		t.Fatalf("first launch %q", got)
	}
	waitFor(t, "the menu after exit", 10*time.Second, func() bool { return strings.Contains(paneText(), "r resume") })

	// Reboot.
	_, _ = tm("kill-server")
	waitFor(t, "the server to exit", 5*time.Second, func() bool { _, err := tm("has-session"); return err != nil })
	start()
	mustRun(t, "", "--socket", socket, "up")
	waitFor(t, "the pane to show the name", 10*time.Second, func() bool { return strings.Contains(paneText(), "reboot me") })
	time.Sleep(1500 * time.Millisecond) // three attach polls
	if got := starts(); len(got) != 1 {
		t.Fatalf("tool started without an attached client: %v", got)
	}

	// First attach: a control-mode client.
	cl := exec.Command("tmux", "-L", socket, "-C", "attach-session", "-t", "=demo")
	stdin, err := cl.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cl.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cl.Process.Kill(); _ = cl.Wait() })
	waitFor(t, "the resume after attach", 10*time.Second, func() bool { return len(starts()) == 2 })
	if got := starts()[1]; got != "resume "+c.NativeID {
		t.Fatalf("after reboot the tool ran %q, want resume", got)
	}
}

// Review I2 on a real server: rm one agent pane, undo, up. Every pane's
// position marker must belong to the conversation it shows.
func TestUndoRmRealTmuxKeepsIdentity(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not in PATH")
	}
	dir, _ := wsTestEnv(t)
	t.Setenv("SHELL", "/bin/sh")
	socket := fmt.Sprintf("cairn-test-agents-%d-%d", os.Getpid(), cliSocketSeq.Add(1))
	useRealTmux(t, socket)
	self := selfScript(t)
	oldExe := exePath
	t.Cleanup(func() { exePath = oldExe })
	exePath = func() (string, error) { return self, nil }
	writeFakeAdapter(t, dir, "")
	addProject(t, "demo", dir)
	tm := func(args ...string) (string, error) {
		out, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	t.Cleanup(func() {
		path, err := tm("display-message", "-p", "#{socket_path}")
		_, _ = tm("kill-server")
		if err == nil && filepath.Base(path) == socket {
			_ = os.Remove(path)
		}
	})
	if out, err := tm("-f", "/dev/null", "new-session", "-d", "-s", "cairn-test-holder"); err != nil {
		t.Fatalf("start test server: %v: %s", err, out)
	}
	// Two conversations in the legacy agents window.
	mustRun(t, "", "--socket", socket, "agent", "new", "fake", "--project", "demo", "--name", "one")
	mustRun(t, "", "--socket", socket, "agent", "new", "fake", "--project", "demo", "--name", "two")
	legacyAgents(t, dir)
	mustRun(t, "", "--socket", socket, "up")
	ids := map[string]string{}
	l, _ := testStore(dir).List(conv.Filter{})
	for _, c := range l {
		ids[c.Name] = c.ID
	}
	mustRun(t, "", "--socket", socket, "agent", "rm", "one")
	mustRun(t, "", "--socket", socket, "undo")
	mustRun(t, "", "--socket", socket, "up")
	out, err := tm("list-panes", "-a", "-F", "#{@cairn_p} #{@cairn_agent}")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, a, _ := strings.Cut(line, " "); strings.HasPrefix(k, "demo/agents/") {
			got[k] = a
		}
	}
	want := map[string]string{"demo/agents/1": ids["one"], "demo/agents/2": ids["two"]}
	if len(got) != 2 || got["demo/agents/1"] != want["demo/agents/1"] || got["demo/agents/2"] != want["demo/agents/2"] {
		t.Fatalf("panes %v, want %v", got, want)
	}
	if out := mustRun(t, "", "--socket", socket, "plan", "demo"); !strings.Contains(out, "nothing to do") {
		t.Fatalf("plan:\n%s", out)
	}
}

// TestJumpRealTmux: agents jump makes the conversation's pane the active
// pane of the active window, on a private server.
func TestJumpRealTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not in PATH")
	}
	dir, _ := wsTestEnv(t)
	t.Setenv("SHELL", "/bin/sh")
	socket := fmt.Sprintf("cairn-test-agents-%d-%d", os.Getpid(), cliSocketSeq.Add(1))
	useRealTmux(t, socket)
	self := selfScript(t)
	oldExe := exePath
	t.Cleanup(func() { exePath = oldExe })
	exePath = func() (string, error) { return self, nil }
	writeFakeAdapter(t, dir, "")
	addProject(t, "demo", dir)
	tm := func(args ...string) (string, error) {
		out, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	t.Cleanup(func() {
		path, err := tm("display-message", "-p", "#{socket_path}")
		_, _ = tm("kill-server")
		if err == nil && filepath.Base(path) == socket {
			_ = os.Remove(path)
		}
	})
	if out, err := tm("-f", "/dev/null", "new-session", "-d", "-s", "cairn-test-holder"); err != nil {
		t.Fatalf("start test server: %v: %s", err, out)
	}
	mustRun(t, "", "--socket", socket, "up")
	mustRun(t, "", "--socket", socket, "agent", "new", "fake", "--project", "demo", "--name", "one")
	mustRun(t, "", "--socket", socket, "agent", "new", "fake", "--project", "demo", "--name", "two")
	// Move away: the first window, and the other agent pane.
	if out, err := tm("select-window", "-t", "=demo:^"); err != nil {
		t.Fatalf("select-window: %v: %s", err, out)
	}
	// The active pane of the session's active window.
	active := func() string {
		out, _ := tm("list-panes", "-s", "-t", "=demo", "-F", "#{window_active}#{pane_active} #{@cairn_p}")
		for _, l := range strings.Split(out, "\n") {
			if k, ok := strings.CutPrefix(l, "11 "); ok {
				return k
			}
		}
		return out
	}
	ids := map[string]string{}
	l, _ := testStore(dir).List(conv.Filter{})
	for _, c := range l {
		ids[c.Name] = c.ID
	}
	if active() == convPane(ids["one"]) {
		t.Fatalf("setup: already on the target pane")
	}
	mustRun(t, "", "--socket", socket, "agent", "open", "one")
	if got := active(); got != convPane(ids["one"]) {
		t.Fatalf("active pane %q after jump, want %s", got, convPane(ids["one"]))
	}
	mustRun(t, "", "--socket", socket, "agent", "open", "two")
	if got := active(); got != convPane(ids["two"]) {
		t.Fatalf("active pane %q after jump, want %s", got, convPane(ids["two"]))
	}
	// Each conversation has its own window, named after it.
	names, _ := tm("list-windows", "-t", "=demo", "-F", "#{window_name}")
	if !strings.Contains(names, "✻ one\n✻ two") {
		t.Fatalf("windows:\n%s", names)
	}
}

// TestMigrateWindowsRealTmux: migrate-windows moves the live panes of the
// old agents window into windows of their own with break-pane: same pane,
// same process, new markers, and the plan is clean afterwards.
func TestMigrateWindowsRealTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not in PATH")
	}
	dir, _ := wsTestEnv(t)
	t.Setenv("SHELL", "/bin/sh")
	socket := fmt.Sprintf("cairn-test-agents-%d-%d", os.Getpid(), cliSocketSeq.Add(1))
	useRealTmux(t, socket)
	self := selfScript(t)
	oldExe := exePath
	t.Cleanup(func() { exePath = oldExe })
	exePath = func() (string, error) { return self, nil }
	writeFakeAdapter(t, dir, "")
	addProject(t, "demo", dir)
	tm := func(args ...string) (string, error) {
		out, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	t.Cleanup(func() {
		path, err := tm("display-message", "-p", "#{socket_path}")
		_, _ = tm("kill-server")
		if err == nil && filepath.Base(path) == socket {
			_ = os.Remove(path)
		}
	})
	if out, err := tm("-f", "/dev/null", "new-session", "-d", "-s", "cairn-test-holder"); err != nil {
		t.Fatalf("start test server: %v: %s", err, out)
	}
	mustRun(t, "", "--socket", socket, "agent", "new", "fake", "--project", "demo", "--name", "one")
	mustRun(t, "", "--socket", socket, "agent", "new", "fake", "--project", "demo", "--name", "two")
	legacyAgents(t, dir)
	mustRun(t, "", "--socket", socket, "up")
	panes := func() map[string]string { // agent → "pane pid key window-key window-name"
		out, err := tm("list-panes", "-s", "-t", "=demo", "-F", "#{@cairn_agent}|#{pane_id} #{pane_pid} #{@cairn_p} #{@cairn_w} #{window_name}")
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, line := range strings.Split(out, "\n") {
			if a, rest, _ := strings.Cut(line, "|"); a != "" {
				m[a] = rest
			}
		}
		return m
	}
	before := panes()
	if len(before) != 2 {
		t.Fatalf("setup: %v", before)
	}
	mustRun(t, "", "--socket", socket, "agent", "migrate-windows")
	after := panes()
	l, _ := testStore(dir).List(conv.Filter{})
	for _, c := range l {
		f0, f1 := strings.Fields(before[c.ID]), strings.Fields(after[c.ID])
		if len(f1) < 5 || f0[0] != f1[0] || f0[1] != f1[1] {
			t.Fatalf("%s: pane or process changed: %q → %q", c.Name, before[c.ID], after[c.ID])
		}
		key := convPane(c.ID)
		if f1[2] != key || f1[3] != strings.TrimSuffix(key, "/1") || strings.Join(f1[4:], " ") != "✻ "+c.Name {
			t.Fatalf("%s: markers %q, want %s", c.Name, after[c.ID], key)
		}
	}
	if names, _ := tm("list-windows", "-t", "=demo", "-F", "#{window_name}"); strings.Contains(names, "agents") {
		t.Fatalf("agents window left:\n%s", names)
	}
	if out := mustRun(t, "", "--socket", socket, "plan", "demo"); !strings.Contains(out, "nothing to do") {
		t.Fatalf("plan:\n%s", out)
	}
}
