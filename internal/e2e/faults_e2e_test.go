//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Fault injection (spec v3 WP27): cairn meets a broken environment — no
// tmux, a dead server or pane, corrupt TOML and JSONL, a full disk, no
// permission, a missing program, no network, clock skew, several cairn
// processes at once. Every failure must end in one clear line with a fix
// that cairn doctor backs, never a stack trace or a silent blank.
//
// The full disk is a 512 KiB tmpfs in a private mount namespace (unshare
// -rm), never a real filesystem; no file here is larger than that.

var (
	traceRe = regexp.MustCompile(`(?m)^goroutine \d+|^panic: |\.go:\d+`)
	// fixRe: a line that says how to fix it — a cairn command or "fix:".
	fixRe = regexp.MustCompile("fix: |(^|[\\s(`'\"])cairn [a-z]")
)

// toolPath is a PATH of only fakeBin and links to the named programs, so a
// real agent tool (claude, codex, agy) is never found.
func toolPath(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		p, err := exec.LookPath(n)
		if err != nil {
			t.Skipf("%s not installed", n)
		}
		if err := os.Symlink(p, filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	return fakeBin + string(os.PathListSeparator) + dir
}

// faultEnv is an isolated home (like newEnv) whose PATH is path; it needs
// no tmux unless path has it.
func faultEnv(t *testing.T, path string) *env {
	t.Helper()
	home := t.TempDir()
	e := &env{t: t, home: home, root: filepath.Join(home, "root"), extra: []string{"PATH=" + path}}
	for _, d := range []string{e.root, filepath.Join(home, "run")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if hasTmux(path) {
		kill := func() { e.cmd("tmux", "-L", sock, "kill-server") }
		kill()
		t.Cleanup(kill)
	}
	return e
}

func hasTmux(path string) bool {
	for _, d := range filepath.SplitList(path) {
		if _, err := os.Stat(filepath.Join(d, "tmux")); err == nil {
			return true
		}
	}
	return false
}

// run runs cairn and returns its output and exit code.
func (e *env) run(args ...string) (string, int) {
	e.t.Helper()
	out, err := e.cmd(binPath, args...)
	if ee, ok := err.(*exec.ExitError); ok {
		return out, ee.ExitCode()
	}
	if err != nil {
		e.t.Fatalf("cairn %v: %v", args, err)
	}
	return out, 0
}

// clearOutcome asserts the WP27 contract on one run: output, no trace,
// and a failure (code != 0) whose last line is "cairn: …" naming a fix.
func clearOutcome(t *testing.T, args []string, out string, code int) {
	t.Helper()
	if strings.TrimSpace(out) == "" {
		t.Errorf("cairn %v: silent (exit %d)", args, code)
	}
	if traceRe.MatchString(out) {
		t.Errorf("cairn %v: a stack trace:\n%s", args, out)
	}
	if args[0] == "doctor" {
		// Exit 1/2 is doctor's report, not a failure: each problem names its fix.
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "CRIT ") || strings.HasPrefix(l, "warn ") {
				if !strings.Contains(out[strings.Index(out, l)+len(l):], "fix: ") {
					t.Errorf("doctor problem without a fix: %q\n%s", l, out)
				}
			}
		}
		return
	}
	if code == 0 {
		return
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "cairn: ") || !fixRe.MatchString(strings.TrimPrefix(last, "cairn: ")) {
		t.Errorf("cairn %v exited %d without a clear last line naming a fix:\n%s", args, code, out)
	}
}

// fails runs cairn, expects a clear failure and returns its output, which
// must contain every want.
func (e *env) fails(args []string, wants ...string) string {
	e.t.Helper()
	out, code := e.run(args...)
	if code == 0 {
		e.t.Fatalf("cairn %v succeeded:\n%s", args, out)
	}
	clearOutcome(e.t, args, out, code)
	contains(e.t, out, wants...)
	return out
}

// works runs cairn, expects exit 0 (or the given code) and a clear outcome.
func (e *env) works(code int, args ...string) string {
	e.t.Helper()
	out, got := e.run(args...)
	if got != code {
		e.t.Fatalf("cairn %v: exit %d, want %d:\n%s", args, got, code, out)
	}
	clearOutcome(e.t, args, out, got)
	return out
}

func writeFile(t *testing.T, p, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func (e *env) stateFile(rel string) string { return filepath.Join(e.home, "state", "cairn", rel) }

// record is one conversation record line, as the store writes it.
func record(id, name string, at time.Time) string {
	ts := at.UTC().Format(time.RFC3339Nano)
	return fmt.Sprintf(`{"id":%q,"tool":"claude","name":%q,"state":"stopped","created_at":%q,"last_activity_at":%q}`+"\n", id, name, ts, ts)
}

func TestFaultNoTmux(t *testing.T) {
	e := faultEnv(t, fakeBin)
	e.works(0, "project", "add", "demo", "--root", e.root)
	for _, args := range [][]string{{"up"}, {"plan"}, {"sync"}, {"open", "demo"}, {"agent", "new", "claude", "--project", "demo"}} {
		e.fails(args, "tmux not found in PATH", "fix: install tmux")
	}
	for _, args := range [][]string{{"ls"}, {"agent", "ls"}, {"status"}} {
		e.works(0, args...)
	}
	// agent new failed before recording anything: no conversation is left
	// "starting".
	contains(t, e.works(0, "agent", "ls"), "no conversations")
	contains(t, e.works(2, "doctor"), "CRIT  tmux available", "fix: install tmux")
}

func TestFaultDeadServerAndPane(t *testing.T) {
	needTmux(t)
	real, _ := exec.LookPath("tmux")
	e := faultEnv(t, toolPath(t, "tmux"))
	e.works(0, "project", "add", "demo", "--root", e.root)
	e.editProject("demo", "[[windows.panes]]", "[[windows.panes]]\nrun = [\"sh\", \"-c\", \"exit 3\"]\nrestart = \"on-failure\"")
	e.works(0, "up")
	// A dead pane is reported, with the command that restarts it.
	waitFor(t, "the pane to die", func() bool { return strings.Contains(e.tmux("list-panes", "-a", "-F", "#{pane_dead}"), "1") })
	contains(t, e.works(0, "status"), "pane demo/main/1 exited (status ", "fix: cairn sync --plan, then cairn sync")
	contains(t, e.works(0, "doctor"), "Workspace in sync", "fix: cairn sync")

	// The server killed under cairn: everything reads it as stopped.
	e.tmux("kill-server")
	contains(t, e.works(0, "status"), "stopped")
	contains(t, e.works(0, "doctor"), "fix: cairn sync")

	// A server that dies while cairn asks it.
	dying := t.TempDir()
	writeFile(t, filepath.Join(dying, "tmux"), "#!/bin/sh\nfor a in \"$@\"; do case \"$a\" in list-*) echo 'server exited unexpectedly' >&2; exit 1;; esac; done\nexec "+real+" \"$@\"\n", 0o755)
	e.extra = []string{"PATH=" + fakeBin + string(os.PathListSeparator) + dying}
	for _, args := range [][]string{{"status"}, {"plan"}, {"open", "demo"}} {
		e.fails(args, "server exited unexpectedly", "cairn doctor", "cairn up")
	}
	contains(t, e.works(0, "doctor"), "cannot read tmux state", "fix: cairn up")
}

func TestFaultCorruptFiles(t *testing.T) {
	e := faultEnv(t, fakeBin)
	e.works(0, "project", "add", "demo", "--root", e.root)
	e.works(0, "project", "add", "other", "--root", e.root)
	f := e.projectFile("demo")
	good, _ := os.ReadFile(f)
	writeFile(t, f, "id = \"demo\"\ngarbage = [\n", 0o644)
	// The broken project is skipped, saying where and how to fix it; the
	// others stay usable.
	out := e.works(0, "ls")
	contains(t, out, "demo.toml: line 2:", "fix: cairn project edit demo", "other")
	e.fails([]string{"project", "rename", "demo", "x"}, "demo.toml")
	contains(t, e.works(2, "doctor"), "CRIT  Workspace config", "line 2", "fix:")
	writeFile(t, f, string(good), 0o644)

	// cairn.toml: doctor says so even with every module off.
	cfg := filepath.Join(e.home, "config", "cairn", "cairn.toml")
	writeFile(t, cfg, "[ui]\nx = [\n", 0o644)
	e.works(0, "ls")
	contains(t, e.works(2, "doctor"), "CRIT  cairn config", "cairn.toml: line 2", "fix:")
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}

	// An adapter file.
	tool := filepath.Join(e.home, "config", "cairn", "tools", "zz.toml")
	writeFile(t, tool, "name = [\n", 0o644)
	e.works(0, "agent", "ls")
	contains(t, e.works(2, "doctor"), "zz.toml", "fix:")
	if err := os.Remove(tool); err != nil {
		t.Fatal(err)
	}

	// conversations.jsonl: a damaged line costs that line only, and
	// doctor reports it with the fix.
	now := time.Now()
	writeFile(t, e.stateFile("agents/conversations.jsonl"),
		record("01AAAAAAAAAAAAAAAAAAAAAAAA", "keep", now)+"{\"id\":\"01BBB\x00 damaged\n"+record("01CCCCCCCCCCCCCCCCCCCCCCCC", "also", now), 0o600)
	contains(t, e.works(0, "agent", "ls"), "keep", "also")
	contains(t, e.works(2, "doctor"), "Conversation records", "1 unreadable record line", "fix: cairn agent import")

	// history.jsonl and the change bus: damaged lines are skipped.
	hist := e.stateFile("history.jsonl")
	b, _ := os.ReadFile(hist)
	writeFile(t, hist, "GARBAGE{\n"+string(b)+"{\"id\":", 0o600)
	contains(t, e.works(0, "history"), "add project other")
	bus := filepath.Join(e.home, "run", "cairn", "bus", "changes.jsonl")
	writeFile(t, bus, "zz{\n", 0o600)
	e.works(0, "project", "add", "third", "--root", e.root)
	e.works(0, "ls")
}

// unshareWorks reports whether this kernel lets an unprivileged user make
// a user namespace with the given extra flag (-m mount, -n network).
func unshareWorks(flag string) bool {
	return exec.Command("unshare", "-r", flag, "true").Run() == nil
}

func TestFaultFullDisk(t *testing.T) {
	if !unshareWorks("-m") {
		t.Skip("no unprivileged mount namespace: the full disk needs a private tmpfs")
	}
	mnt, root := t.TempDir(), t.TempDir()
	// Inside a private mount namespace: a 512 KiB tmpfs holds HOME; one
	// project is added, the rest of the space is taken (at most 512 KiB),
	// then each command runs once.
	cmds := [][]string{{"project", "add", "b", "--root", root}, {"ls"}, {"doctor"}}
	script := fmt.Sprintf(`set -e
mount -t tmpfs -o size=512k tmpfs %[1]q
mkdir -p %[1]q/home/run
dd=$(command -v dd)
export HOME=%[1]q/home XDG_RUNTIME_DIR=%[1]q/home/run PATH=%[2]q TERM=xterm
%[3]q project add a --root %[4]q >/dev/null
"$dd" if=/dev/zero of=%[1]q/fill bs=4096 count=128 2>/dev/null || true
set +e
`, mnt, fakeBin, binPath, root)
	for _, c := range cmds {
		script += fmt.Sprintf("echo '=== %s'; %q %s 2>&1; echo \"=== exit $?\"\n", strings.Join(c, " "), binPath, shellQuote(c))
	}
	c := exec.Command("unshare", "-rm", "sh", "-c", script)
	c.Env = []string{"PATH=" + os.Getenv("PATH")}
	raw, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("unshare: %v\n%s", err, raw)
	}
	res := splitRuns(t, string(raw), len(cmds))
	add := res[0]
	if add.code == 0 {
		t.Fatalf("project add on a full disk succeeded:\n%s", add.out)
	}
	clearOutcome(t, cmds[0], add.out, add.code)
	contains(t, add.out, "no space left on device", "the disk is full", "cairn doctor")
	if res[1].code != 0 {
		t.Fatalf("ls on a full disk: exit %d\n%s", res[1].code, res[1].out)
	}
	clearOutcome(t, cmds[1], res[1].out, res[1].code)
	contains(t, res[2].out, "CRIT  cairn directories", "is full", "fix: free space")
	clearOutcome(t, cmds[2], res[2].out, res[2].code)
}

type runResult struct {
	out  string
	code int
}

// splitRuns parses the "=== cmd / output / === exit N" blocks.
func splitRuns(t *testing.T, raw string, n int) []runResult {
	t.Helper()
	ms := regexp.MustCompile(`(?s)=== [^\n]*\n(.*?)=== exit (\d+)\n`).FindAllStringSubmatch(raw, -1)
	if len(ms) != n {
		t.Fatalf("expected %d runs:\n%s", n, raw)
	}
	res := make([]runResult, n)
	for i, m := range ms {
		res[i].out = m[1]
		res[i].code, _ = strconv.Atoi(m[2])
	}
	return res
}

func shellQuote(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}

func TestFaultPermissions(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	e := faultEnv(t, fakeBin)
	e.works(0, "project", "add", "demo", "--root", e.root)
	dir := filepath.Join(e.home, "config", "cairn", "projects")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	e.fails([]string{"project", "add", "x", "--root", e.root}, "permission denied", "fix: make "+dir)
	contains(t, e.works(2, "doctor"), "CRIT  cairn directories", dir+" is not writable", "fix: chmod u+rwx "+dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	f := e.projectFile("demo")
	if err := os.Chmod(f, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f, 0o644) })
	contains(t, e.works(0, "ls"), "permission denied", "fix: cairn project edit demo")
	contains(t, e.works(2, "doctor"), "CRIT  Workspace config", "permission denied")
	if err := os.Chmod(f, 0o644); err != nil {
		t.Fatal(err)
	}

	state := filepath.Join(e.home, "state", "cairn")
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(state, 0o700) })
	contains(t, e.works(2, "doctor"), state+" is not writable")
}

func TestFaultMissingTool(t *testing.T) {
	needTmux(t)
	before, hadDefault := defaultSessions()
	e := faultEnv(t, toolPath(t, "tmux"))
	e.works(0, "project", "add", "demo", "--root", e.root)
	e.works(0, "up")
	e.works(0, "agent", "new", "claude", "--project", "demo", "--name", "gone", "--now")
	waitFor(t, "the missing tool line", func() bool {
		out, _ := e.cmd("tmux", "-L", sock, "capture-pane", "-p", "-J", "-t", "=demo:{end}")
		return strings.Contains(out, "gone: claude is not installed or not on PATH; fix: install it, then r resumes (cairn doctor agents checks the tool)")
	})
	waitFor(t, "the conversation to read failed", func() bool { return strings.Contains(e.works(0, "agent", "ls"), "failed") })
	assertDefaultUntouched(t, before, hadDefault)
}

func TestFaultNoNetwork(t *testing.T) {
	if !unshareWorks("-n") {
		t.Skip("no unprivileged network namespace")
	}
	e := faultEnv(t, fakeBin)
	// A logged-in main claude account with a fake token; inside an empty
	// network namespace the request cannot leave this machine.
	writeFile(t, filepath.Join(e.home, ".claude", ".credentials.json"),
		fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"fake","expiresAt":%d}}`, time.Now().Add(time.Hour).UnixMilli()), 0o600)
	c := exec.Command("unshare", "-rn", binPath, "account", "usage", "--refresh")
	c.Env = e.environ()
	c.Dir = e.home
	raw, err := c.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	clearOutcome(t, []string{"account", "usage", "--refresh"}, string(raw), code)
	if code != 0 || !strings.Contains(string(raw), "cannot reach the usage endpoint") {
		t.Fatalf("offline usage: exit %d\n%s", code, raw)
	}
}

func TestFaultClockSkew(t *testing.T) {
	e := faultEnv(t, fakeBin)
	future := time.Now().Add(72 * time.Hour)
	writeFile(t, e.stateFile("agents/conversations.jsonl"), record("01AAAAAAAAAAAAAAAAAAAAAAAA", "ahead", future), 0o600)
	out := e.works(0, "agent", "ls")
	contains(t, out, "ahead", "0 s")
	if regexp.MustCompile(`-\d+ ?(s|min|h|d)\b`).MatchString(out) {
		t.Fatalf("a negative age:\n%s", out)
	}
	contains(t, e.works(0, "doctor"), "times in the future", "fix: set the system clock")
	// A project file and history from the future change nothing.
	e.works(0, "project", "add", "demo", "--root", e.root)
	ft := time.Now().Add(365 * 24 * time.Hour)
	for _, p := range []string{e.projectFile("demo"), e.stateFile("history.jsonl")} {
		if err := os.Chtimes(p, ft, ft); err != nil {
			t.Fatal(err)
		}
	}
	e.works(0, "ls")
	e.works(0, "history")
	e.works(0, "project", "rename", "demo", "renamed")
}

func TestFaultConcurrentProcesses(t *testing.T) {
	needTmux(t)
	before, hadDefault := defaultSessions()
	e := faultEnv(t, toolPath(t, "tmux"))
	e.works(0, "project", "add", "demo", "--root", e.root)
	const n = 6
	type result struct {
		args []string
		out  string
		code int
	}
	results := make(chan result, 3*n)
	for i := 0; i < n; i++ {
		for _, args := range [][]string{
			{"agent", "new", "claude", "--project", "demo", "--name", fmt.Sprintf("c%d", i)},
			{"project", "add", fmt.Sprintf("p%d", i), "--root", e.root},
			{"apply", "--yes"},
		} {
			go func() {
				out, err := e.cmd(binPath, args...)
				code := 0
				if ee, ok := err.(*exec.ExitError); ok {
					code = ee.ExitCode()
				}
				results <- result{args, out, code}
			}()
		}
	}
	for i := 0; i < 3*n; i++ {
		r := <-results
		clearOutcome(t, r.args, r.out, r.code)
		if r.code != 0 && r.args[0] != "apply" {
			t.Errorf("cairn %v: exit %d\n%s", r.args, r.code, r.out)
		}
	}
	out := e.works(0, "agent", "ls")
	for i := 0; i < n; i++ {
		contains(t, out, fmt.Sprintf("c%d ", i))
	}
	ls := e.works(0, "ls")
	for i := 0; i < n; i++ {
		contains(t, ls, fmt.Sprintf("p%d ", i))
	}
	// No record line was torn by the concurrent writers.
	if doc := e.works(0, "doctor"); strings.Contains(doc, "Conversation records") {
		t.Fatalf("records damaged by concurrent writers:\n%s", doc)
	}
	assertDefaultUntouched(t, before, hadDefault)
}

func TestFaultPlanSkipsBrokenFile(t *testing.T) {
	needTmux(t)
	e := faultEnv(t, toolPath(t, "tmux"))
	e.works(0, "project", "add", "demo", "--root", e.root)
	e.works(0, "project", "add", "other", "--root", e.root)
	e.works(0, "up")
	writeFile(t, e.projectFile("other"), "id = \"other\"\ngarbage = [\n", 0o644)
	want := "nothing to do for 1 project; skipped: " + e.projectFile("other") + " (fix: cairn project edit other)"
	for _, args := range [][]string{{"plan"}, {"sync", "--plan"}, {"sync"}} {
		out := e.works(0, args...)
		contains(t, out, want)
		if strings.Contains(out, "nothing to do\n") {
			t.Errorf("cairn %v: a bare nothing to do:\n%s", args, out)
		}
	}
	// One project asked for: the others' files do not matter.
	contains(t, e.works(0, "plan", "demo"), "nothing to do\n")
}

func TestFaultDamagedModulesBaseline(t *testing.T) {
	e := faultEnv(t, fakeBin)
	// A used home (history, a project): a missing stamp would read v2 and
	// keep host, hub, knowledge and nvim on.
	e.works(0, "project", "add", "demo", "--root", e.root)
	stamp := e.stateFile("modules-baseline.json")
	writeFile(t, stamp, "{\"from\":", 0o600)
	all := e.works(2, "doctor", "--all")
	if regexp.MustCompile(`(?m)^ok +module `).MatchString(all) {
		t.Fatalf("a damaged baseline turned modules on:\n%s", all)
	}
	contains(t, all, "Modules baseline", stamp+".damaged", "fix: turn on each module you use: cairn settings modules.")
	if b, _ := os.ReadFile(stamp); string(b) != "{\"from\":\"fresh\"}\n" {
		t.Fatalf("stamp not rewritten: %q", b)
	}
}
