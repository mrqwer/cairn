package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
)

// accountsTestEnv is agentsTestEnv whose fake tool has accounts: its base
// dir ~/.fake holds shared entries and a login file.
func accountsTestEnv(t *testing.T) (dir, tool string) {
	t.Helper()
	dir, _, _ = agentsTestEnv(t)
	tool = writeFakeAdapter(t, dir, "")
	p := filepath.Join(dir, "config/cairn/tools/fake.toml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, []byte(`
[account]
env = "FAKE_HOME"
base = "~/.fake"
private = [".credentials.json", "auth*"]
login = ["`+tool+`", "login"]
logged_in = ".credentials.json"
`)...)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, ".fake")
	for _, d := range []string{"projects/p1"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for n, c := range map[string]string{"projects/p1/s.jsonl": "t\n", "settings.json": "{}", ".credentials.json": "main login"} {
		if err := os.WriteFile(filepath.Join(base, n), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, tool
}

func accountDir(dir, name string) string { return filepath.Join(dir, "data/cairn/accounts/fake", name) }

func TestAccountsAddLsRmUndo(t *testing.T) {
	dir, tool := accountsTestEnv(t)
	before := len(historyEvents(t))
	out := mustRun(t, "", "account", "add", "fake", "work")
	ad := accountDir(dir, "work")
	if l, err := os.Readlink(filepath.Join(ad, "projects")); err != nil || l != filepath.Join(dir, ".fake/projects") {
		t.Fatalf("link %q %v\n%s", l, err, out)
	}
	if _, err := os.Lstat(filepath.Join(ad, ".credentials.json")); !os.IsNotExist(err) {
		t.Fatal("login file linked")
	}
	log := toolLog(t, tool)
	if !strings.Contains(log, "ARGV:\n  login\n") || !strings.Contains(log, "FAKE_HOME="+ad+"\n") {
		t.Fatalf("login not run on the account:\n%s", log)
	}
	if evs := historyEvents(t); len(evs) != before+1 || evs[0].Kind != "accounts.add" {
		t.Fatalf("history %+v", evs)
	}
	for _, args := range [][]string{{"fake", "main"}, {"fake", "Bad_1"}, {"fake", "work"}, {"nope", "x"}} {
		if out, err := runHost(t, "", append([]string{"account", "add", "--no-login"}, args...)...); err == nil {
			t.Fatalf("add %v accepted:\n%s", args, out)
		}
	}

	out = mustRun(t, "", "account", "ls")
	if !strings.Contains(out, "fake") || !strings.Contains(out, "main") || !strings.Contains(out, "work") {
		t.Fatalf("ls:\n%s", out)
	}
	lines := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 4 && f[0] == "fake" {
			lines[f[1]] = f[2]
		}
	}
	if lines["main"] != "yes" || lines["work"] != "no" {
		t.Fatalf("logged in: %v\n%s", lines, out)
	}

	// A running conversation on the account blocks rm.
	s := testStore(dir)
	c := conv.Conversation{ID: "01RUNNING0000000000000000A", Tool: "fake", Account: "work"}
	if err := s.Put(c); err != nil {
		t.Fatal(err)
	}
	rel, err := s.AcquireLock("fake", "cairn-"+c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "account", "rm", "fake", "work", "--force"); err == nil || !strings.Contains(out+err.Error(), "running") {
		t.Fatalf("rm while running: %v\n%s", err, out)
	}
	if f := accountRow(mustRun(t, "", "account", "ls", "--tool", "fake"), "work"); len(f) < 4 || f[3] != "1" {
		t.Fatalf("running count: %v", f)
	}
	rel()
	if out, err := runHost(t, "", "account", "rm", "fake", "work"); err == nil {
		t.Fatalf("rm without --force off a terminal:\n%s", out)
	}
	if err := os.WriteFile(filepath.Join(ad, ".credentials.json"), []byte("work login"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A real entry that is not shared stops the removal, even with --force.
	if err := os.WriteFile(filepath.Join(ad, "notes.md"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "account", "rm", "fake", "work", "--force"); err == nil || !strings.Contains(out+err.Error(), "notes.md") {
		t.Fatalf("rm with an own entry: %v\n%s", err, out)
	}
	if !strings.Contains(mustRun(t, "", "account", "ls"), "work") {
		t.Fatal("refused removal unlisted the account")
	}
	if err := os.Remove(filepath.Join(ad, "notes.md")); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "account", "rm", "fake", "work", "--force")
	if _, err := os.Lstat(ad); !os.IsNotExist(err) {
		t.Fatal("account dir left")
	}
	for _, p := range []string{".fake/projects/p1/s.jsonl", ".fake/settings.json", ".fake/.credentials.json"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Fatalf("link target %s removed: %v", p, err)
		}
	}
	if out := mustRun(t, "", "account", "ls"); strings.Contains(out, "work") {
		t.Fatalf("removed account listed:\n%s", out)
	}
	mustRun(t, "", "undo")
	out = mustRun(t, "", "account", "ls")
	if !strings.Contains(out, "work") {
		t.Fatalf("undo did not bring the account back:\n%s", out)
	}
	if _, err := os.Readlink(filepath.Join(ad, "projects")); err != nil {
		t.Fatal("ls did not refresh the links")
	}
}

func TestAccountsLoginAndToolWithoutAccounts(t *testing.T) {
	dir, tool := accountsTestEnv(t)
	t.Setenv("FAKE_HOME", "/inherited")
	mustRun(t, "", "account", "login", "fake", "main")
	if log := toolLog(t, tool); !strings.Contains(log, "ARGV:\n  login\n") || strings.Contains(log, "FAKE_HOME=") {
		t.Fatalf("login on main inherited the variable:\n%s", log)
	}
	if err := os.Remove(tool + ".log"); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "account", "add", "fake", "alt", "--no-login")
	if toolLog(t, tool) != "" {
		t.Fatal("--no-login ran the login")
	}
	mustRun(t, "", "account", "login", "fake", "alt")
	if !strings.Contains(toolLog(t, tool), "FAKE_HOME="+accountDir(dir, "alt")+"\n") {
		t.Fatalf("login:\n%s", toolLog(t, tool))
	}
	if _, err := runHost(t, "", "account", "login", "fake", "nope"); err == nil {
		t.Fatal("login of an unknown account")
	}
	if _, err := runHost(t, "", "account", "add", "agy", "x", "--no-login"); err == nil {
		t.Fatal("agy has no accounts")
	}
}

// accountRow is the fields of account name's line in accounts ls output.
func accountRow(out, name string) []string {
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[1] == name {
			return f
		}
	}
	return nil
}

func TestAgentsNewAccountDefaultsAndResume(t *testing.T) {
	dir, tool := accountsTestEnv(t)
	mustRun(t, "", "account", "add", "fake", "work", "--no-login")
	if out, err := runHost(t, "", "agent", "new", "fake", "--project", "demo", "--account", "nope"); err == nil {
		t.Fatalf("unknown account accepted:\n%s", out)
	}
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "a1", "--account", "work")
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "a2")
	// cairn.toml sets the default; the project's own wins over it.
	if err := os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte("[agents.account]\nfake = \"work\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "a3")
	pf := filepath.Join(dir, "config/cairn/projects/demo.toml")
	b, err := os.ReadFile(pf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pf, append(b, []byte("\n[agents.account]\nfake = \"main\"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "a4")
	got := map[string]string{}
	cs, err := testStore(dir).List(conv.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		got[c.Name] = c.Account
	}
	if got["a1"] != "work" || got["a2"] != "" || got["a3"] != "work" || got["a4"] != "" {
		t.Fatalf("accounts %v", got)
	}
	if out := mustRun(t, "", "agent", "ls", "--json"); !strings.Contains(out, `"account": "work"`) {
		t.Fatalf("ls:\n%s", out)
	}

	// A resume runs the tool on the recorded account.
	known := t.TempDir()
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(9), Cwd: known, Account: "work",
		LaunchArgv: []string{"fake"}, State: conv.StateStopped, CreatedAt: findT0, LastActivityAt: findT0})
	var id string
	cs, _ = testStore(dir).List(conv.Filter{})
	for _, c := range cs {
		if c.NativeID == nativeUUID(9) {
			id = c.ID
		}
	}
	mustRun(t, "", "agent", "open", id)
	log := toolLog(t, tool)
	if !strings.Contains(log, "resume\n  "+nativeUUID(9)) || !strings.Contains(log, "FAKE_HOME="+accountDir(dir, "work")+"\n") {
		t.Fatalf("resume not on the account:\n%s", log)
	}
}

func TestAgentsSwitchNotRunningRecordsOnly(t *testing.T) {
	dir, tool := accountsTestEnv(t)
	mustRun(t, "", "account", "add", "fake", "work", "--no-login")
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "s1")
	out := mustRun(t, "", "agent", "switch", "s1", "--account", "work")
	if c := onlyConv(t, dir); c.Account != "work" || !strings.Contains(out, "agent open") {
		t.Fatalf("record %+v\n%s", c, out)
	}
	if out := mustRun(t, "", "agent", "switch", "s1", "--account", "work"); !strings.Contains(out, "already") {
		t.Fatalf("same account:\n%s", out)
	}
	if _, err := runHost(t, "", "agent", "switch", "s1", "--account", "nope"); err == nil {
		t.Fatal("unknown account accepted")
	}
	mustRun(t, "", "agent", "switch", "s1", "--account", "main")
	if c := onlyConv(t, dir); c.Account != "" {
		t.Fatalf("main not recorded as empty: %+v", c)
	}
	if toolLog(t, tool) != "" {
		t.Fatal("a tool ran for a conversation that was not running")
	}
	// Running without a known id: refused, nothing requested.
	c := onlyConv(t, dir)
	if _, err := testStore(dir).Update(c.ID, func(r *conv.Conversation) error { r.NativeID = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	rel, err := testStore(dir).AcquireLock("fake", "cairn-"+c.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	if out, err := runHost(t, "", "agent", "switch", "s1", "--account", "work"); err == nil || !strings.Contains(err.Error(), "id is not known") {
		t.Fatalf("switch without an id: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(testStore(dir).Dir, "switch")); err == nil {
		if ents, _ := os.ReadDir(filepath.Join(testStore(dir).Dir, "switch")); len(ents) != 0 {
			t.Fatal("a switch was requested")
		}
	}
}

// TestAgentsSwitchRunningResumesInPane runs the pane wrapper in-process:
// switch stops its tool, which is then resumed on the new account with
// the same native id, never two at once.
func TestAgentsSwitchRunningResumesInPane(t *testing.T) {
	dir, _ := accountsTestEnv(t)
	mustRun(t, "", "account", "add", "fake", "work", "--no-login")
	known := t.TempDir()
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(5), Cwd: known,
		LaunchArgv: []string{"fake"}, State: conv.StateStopped, CreatedAt: findT0, LastActivityAt: findT0})
	c := onlyConv(t, dir)

	type run struct {
		argv []string
		home string
	}
	var mu sync.Mutex
	var runs []run
	var live, maxLive atomic.Int32
	started := make(chan struct{}, 4)
	old := runTool
	t.Cleanup(func() { runTool = old })
	runTool = func(ctx context.Context, argv, env []string, _ string) (int, error) {
		if n := live.Add(1); n > maxLive.Load() {
			maxLive.Store(n)
		}
		defer live.Add(-1)
		home := ""
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "FAKE_HOME="); ok {
				home = v
			}
		}
		mu.Lock()
		runs = append(runs, run{argv, home})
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
	out := mustRun(t, "", "agent", "switch", c.ID, "--account", "work")
	if !strings.Contains(out, "work") {
		t.Fatalf("switch:\n%s", out)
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
		t.Fatalf("runs %+v, at most %d at once\n%s", runs, maxLive.Load(), paneOut)
	}
	for _, r := range runs {
		if strings.Join(r.argv[1:], " ") != "resume "+nativeUUID(5) {
			t.Fatalf("argv %q", r.argv)
		}
	}
	if runs[0].home != "" || runs[1].home != accountDir(dir, "work") {
		t.Fatalf("FAKE_HOME %q then %q", runs[0].home, runs[1].home)
	}
	if got := onlyConv(t, dir); got.Account != "work" {
		t.Fatalf("record %+v", got)
	}
}

func TestRunToolStopsOnCancel(t *testing.T) {
	devNull(t)
	bin := filepath.Join(t.TempDir(), "long")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		code, _ := runTool(ctx, []string{bin}, os.Environ(), "")
		done <- code
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case code := <-done:
		if code == 0 {
			t.Fatal("a stopped tool reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the tool was not stopped")
	}
}

// devNull makes the test's stdin /dev/null, so runTool never takes a real
// terminal.
func devNull(t *testing.T) {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; _ = f.Close() })
}

// TestRunToolWaitsForGrandchild: a wrapper that does not exec its tool,
// whose child ignores SIGTERM, is stopped as a whole group; runTool
// returns only when the child is gone too.
func TestRunToolWaitsForGrandchild(t *testing.T) {
	devNull(t)
	old := toolStopGrace
	toolStopGrace = 300 * time.Millisecond
	t.Cleanup(func() { toolStopGrace = old })
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	bin := filepath.Join(dir, "wrapper")
	script := "#!/bin/sh\nsh -c 'trap \"\" TERM; echo $$ > " + pidFile + "; exec sleep 60' &\nwait\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = runTool(ctx, []string{bin}, os.Environ(), "")
		close(done)
	}()
	var pid int
	for deadline := time.Now().Add(5 * time.Second); pid == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the child did not start")
		}
		if b, err := os.ReadFile(pidFile); err == nil && len(strings.TrimSpace(string(b))) > 0 {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
	}
	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("runTool did not return")
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Fatalf("returned after %v, before the SIGTERM-ignoring child could be killed", time.Since(start))
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the child %d still runs after runTool returned: %v", pid, err)
	}
}

func TestAgentsDoctorChecksAccounts(t *testing.T) {
	dir, _ := accountsTestEnv(t)
	mustRun(t, "", "account", "add", "fake", "work", "--no-login")
	if err := os.WriteFile(filepath.Join(dir, ".fake", "new.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := runHost(t, "", "agent", "doctor", "--tool", "fake", "--json")
	got := map[string]string{}
	for _, f := range decodeFindings(t, out) {
		if f.Tool == "fake/work" {
			got[f.Check] = f.Level
		}
	}
	if got["account-dir"] != "ok" || got["account-login"] != "warn" || got["account-links"] != "warn" {
		t.Fatalf("findings %v\n%s", got, out)
	}
	// An [agents.account] naming an account that does not exist is reported.
	if err := os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte("[agents.account]\nfake = \"wrok\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ = runHost(t, "", "agent", "doctor", "--json")
	found := false
	for _, f := range decodeFindings(t, out) {
		found = found || f.Tool == "accounts" && strings.Contains(f.Detail, "wrok")
	}
	if !found {
		t.Fatalf("unknown default account not reported:\n%s", out)
	}
	// Re-adding over a leftover directory says so.
	if out := mustRun(t, "", "account", "add", "fake", "work2", "--no-login"); strings.Contains(out, "reusing") {
		t.Fatalf("fresh add says reusing:\n%s", out)
	}
	mustRun(t, "", "undo")
	if out := mustRun(t, "", "account", "add", "fake", "work2", "--no-login"); !strings.Contains(out, "reusing the existing directory") {
		t.Fatalf("add over a leftover dir:\n%s", out)
	}
}

// TestAccountsLoginWithoutTerminalOpensATmuxWindow: run by cairn web (no
// terminal, not in tmux), the login goes to a new window of the owner's
// tmux client; with no client it fails naming the terminal command.
func TestAccountsLoginWithoutTerminalOpensATmuxWindow(t *testing.T) {
	_, tool := accountsTestEnv(t)
	t.Setenv("TMUX", "")
	setAttachTTY(t, false)
	mustRun(t, "", "account", "add", "fake", "work", "--no-login")
	self := filepath.Join(t.TempDir(), "cairn")
	writeFile(t, self, "x")
	oldExe := exePath
	t.Cleanup(func() { exePath = oldExe })
	exePath = func() (string, error) { return self, nil }
	h := setHandoff(t, "/dev/pts/4")
	out := mustRun(t, "", "account", "login", "fake", "work")
	if len(h.calls) != 1 || !strings.HasPrefix(h.calls[0], "window $9 login work ") || !strings.HasSuffix(h.calls[0], " account login fake work") ||
		!strings.Contains(out, `opened in tmux window "login work"`) || toolLog(t, tool) != "" {
		t.Fatalf("calls %v\n%s", h.calls, out)
	}
	setHandoff(t, "")
	_, errOut, err := runSplit(t, "account", "login", "fake", "work")
	if err == nil || !strings.Contains(errOut, "run: cairn account login fake work") {
		t.Fatalf("no client: %v\n%s", err, errOut)
	}
}

// account default edits [agents.account] in place (comments kept), one
// undoable event each; ls --json reports who launches on which account.
func TestAccountsDefaultAndLsJSON(t *testing.T) {
	dir, _ := accountsTestEnv(t)
	mustRun(t, "", "account", "add", "fake", "work", "--no-login")
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	if err := os.WriteFile(cfg, []byte("# mine\n[agents]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pf := projectPath(t, "demo")
	if err := os.WriteFile(pf, []byte(readFile(t, pf)+"# keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := len(historyEvents(t))
	for _, args := range [][]string{{"fake", "nope"}, {"nope", "work"}, {"fake", "work", "--project", "ghost"}} {
		if out, err := runHost(t, "", append([]string{"account", "default"}, args...)...); err == nil {
			t.Errorf("default %v accepted:\n%s", args, out)
		}
	}
	if n := len(historyEvents(t)); n != before {
		t.Fatalf("refusals recorded %d events", n-before)
	}

	mustRun(t, "", "account", "default", "fake", "work")
	if got := readFile(t, cfg); got != "# mine\n[agents]\n\n[agents.account]\nfake = \"work\"\n" {
		t.Fatalf("cairn.toml:\n%s", got)
	}
	mustRun(t, "", "account", "default", "fake", "main", "--project", "demo")
	if got := readFile(t, pf); !strings.Contains(got, "# keep me\n") || !strings.Contains(got, "[agents.account]\nfake = \"main\"\n") {
		t.Fatalf("project file:\n%s", got)
	}
	if evs := historyEvents(t); len(evs) != before+2 || evs[0].Kind != "accounts.default" || evs[1].Kind != "accounts.default" {
		t.Fatalf("history %+v", evs)
	}

	var rows []accountJSON
	if err := json.Unmarshal([]byte(mustRun(t, "", "account", "ls", "--tool", "fake", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Name != "main" || !rows[0].LoggedIn || rows[0].Default || strings.Join(rows[0].Projects, ",") != "demo" ||
		rows[1].Name != "work" || rows[1].LoggedIn || !rows[1].Default || len(rows[1].Projects) != 0 || rows[1].Running != 0 {
		t.Fatalf("ls --json %+v", rows)
	}

	mustRun(t, "", "undo")
	if got := readFile(t, pf); strings.Contains(got, "agents.account") || !strings.Contains(got, "# keep me\n") {
		t.Fatalf("undo left:\n%s", got)
	}
	// The global default is undoable too: cairn.toml gets its bytes back,
	// and the next plain undo goes on to older events (the account add).
	mustRun(t, "", "undo")
	if got := readFile(t, cfg); got != "# mine\n[agents]\n" {
		t.Fatalf("undo of the global default left:\n%s", got)
	}
	mustRun(t, "", "undo")
	if out := mustRun(t, "", "account", "ls", "--tool", "fake"); strings.Contains(out, "work") {
		t.Fatalf("undo did not reach the account add:\n%s", out)
	}
}

// account default writes through a linked cairn.toml and keeps its mode.
func TestAccountsDefaultKeepsLinkAndMode(t *testing.T) {
	dir, _ := accountsTestEnv(t)
	mustRun(t, "", "account", "add", "fake", "work", "--no-login")
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	dots := filepath.Join(dir, "dots/cairn.toml")
	if err := os.MkdirAll(filepath.Dir(dots), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dots, []byte("# dots\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dots, cfg); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "account", "default", "fake", "work")
	fi, err := os.Lstat(cfg)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("cairn.toml is no longer a link: %v", err)
	}
	if fi, err := os.Stat(dots); err != nil || fi.Mode().Perm() != 0o600 || !strings.Contains(readFile(t, dots), "fake = \"work\"") {
		t.Fatalf("target: %v %v\n%s", fi.Mode(), err, readFile(t, dots))
	}
	mustRun(t, "", "undo")
	if got := readFile(t, dots); got != "# dots\n" {
		t.Fatalf("undo left:\n%s", got)
	}
}
