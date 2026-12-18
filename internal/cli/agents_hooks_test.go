package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
)

// hooksHome is a temp HOME with a claude settings.json of the user's, a
// second claude account whose settings.json links to main's, and a codex
// config.toml. Nothing outside the temp dir is read or written: the tool
// directories come from HOME, never from CLAUDE_CONFIG_DIR or CODEX_HOME.
func hooksHome(t *testing.T) (dir, claude, codex string) {
	t.Helper()
	dir = hostTestEnv(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "must-not-be-used"))
	t.Setenv("CODEX_HOME", filepath.Join(dir, "must-not-be-used"))
	claude = filepath.Join(dir, ".claude", "settings.json")
	codex = filepath.Join(dir, ".codex", "config.toml")
	writeFile(t, claude, userClaudeSettings)
	writeFile(t, codex, "# mine\nmodel = \"o4\"\n")
	work := filepath.Join(dir, "data", "cairn", "accounts", "claude", "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(claude, filepath.Join(work, "settings.json")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "config", "cairn", "accounts", "accounts.json"), `{"claude": ["work"]}`)
	return dir, claude, codex
}

const userClaudeSettings = "{\n  \"model\": \"opus\",\n  \"hooks\": {\n    \"Stop\": [{\"hooks\": [{\"type\": \"command\", \"command\": \"mine\"}]}]\n  }\n}\n"

func TestAgentHooksInstallUninstallUndo(t *testing.T) {
	dir, claude, codex := hooksHome(t)
	plan := mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--all-accounts", "--plan")
	if !strings.Contains(plan, "claude@main,work") || !strings.Contains(plan, `system event --from-hook --tool claude`) || strings.Contains(plan, "_cairn") || readFile(t, claude) != userClaudeSettings {
		t.Fatalf("plan:\n%s", plan)
	}
	if out, err := runHost(t, "", "agent", "hooks", "install", "--tool", "claude"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("no terminal, no --yes: %v\n%s", err, out)
	}
	mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--account", "work", "--yes")
	got := readFile(t, claude)
	if !strings.Contains(got, `"command": "mine"`) || strings.Count(got, "--from-hook") != 7 {
		t.Fatalf("settings.json:\n%s", got)
	}
	if fi, err := os.Lstat(filepath.Join(dir, "data/cairn/accounts/claude/work/settings.json")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the account's link was replaced: %v", err)
	}
	st := mustRun(t, "", "agent", "hooks", "status", "--tool", "claude")
	if !strings.Contains(st, "main,work") || !strings.Contains(st, "installed") {
		t.Fatalf("status:\n%s", st)
	}
	// Installing again changes nothing and records nothing.
	n := len(historyEvents(t))
	if out := mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--yes"); !strings.Contains(out, "already installed") || len(historyEvents(t)) != n {
		t.Fatalf("again: %s", out)
	}
	// The user edits the file meanwhile; undo still removes exactly cairn's.
	edited := strings.Replace(got, `"opus"`, `"sonnet"`, 1)
	writeFile(t, claude, edited)
	mustRun(t, "", "undo")
	if want := strings.Replace(userClaudeSettings, `"opus"`, `"sonnet"`, 1); readFile(t, claude) != want {
		t.Fatalf("undo over an edit:\n%s\nwant\n%s", readFile(t, claude), want)
	}

	mustRun(t, "", "agent", "hooks", "install", "--tool", "codex", "--yes")
	if got := readFile(t, codex); !strings.HasPrefix(got, "# mine\nmodel = \"o4\"\nnotify = [") || !strings.Contains(got, `"--from-hook", "--tool", "codex"]`) {
		t.Fatalf("config.toml:\n%s", got)
	}
	mustRun(t, "", "agent", "hooks", "uninstall", "--tool", "codex", "--yes")
	if readFile(t, codex) != "# mine\nmodel = \"o4\"\n" {
		t.Fatalf("uninstall:\n%s", readFile(t, codex))
	}
	mustRun(t, "", "undo")
	if !strings.Contains(readFile(t, codex), "notify") {
		t.Fatal("undo of uninstall did not put the hook back")
	}
	hs, err := openHistory()
	if err != nil {
		t.Fatal(err)
	}
	evs, err := hs.List(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		for _, f := range ev.Files {
			if !strings.HasPrefix(f.Path, dir+"/") {
				t.Fatalf("event %s wrote %s outside the test home", ev.ID, f.Path)
			}
		}
	}
}

func TestAgentHooksRefuseRatherThanClobber(t *testing.T) {
	_, claude, codex := hooksHome(t)
	writeFile(t, codex, "notify = [\"my-notifier\"]\n")
	if _, err := runHost(t, "", "agent", "hooks", "install", "--tool", "codex", "--yes"); err == nil || !strings.Contains(err.Error(), "already set by you") {
		t.Fatalf("foreign notify: %v", err)
	}
	const jsonc = "{\n  // my comment\n  \"model\": \"opus\"\n}\n"
	writeFile(t, claude, jsonc)
	if _, err := runHost(t, "", "agent", "hooks", "install", "--tool", "claude", "--yes"); err == nil || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("JSONC: %v", err)
	}
	if readFile(t, claude) != jsonc || readFile(t, codex) != "notify = [\"my-notifier\"]\n" || len(historyEvents(t)) != 0 {
		t.Fatal("a refused install wrote something")
	}
	if st := mustRun(t, "", "agent", "hooks", "status"); !strings.Contains(st, "broken") || !strings.Contains(st, "your own program") {
		t.Fatalf("status:\n%s", st)
	}
	if _, err := runHost(t, "", "agent", "hooks", "install", "--tool", "agy", "--yes"); err == nil {
		t.Fatal("agy has no hooks")
	}
}

// TestEventFromHook: the command an installed hook runs records a
// conversation cairn did not start, keyed by the tool's session id, and
// moves its state; a cairn-started one (CAIRN_CONVERSATION) is left to
// its own per-process hook. It always exits 0.
func TestEventFromHook(t *testing.T) {
	hooksHome(t)
	t.Setenv("CAIRN_CONVERSATION", "")
	const sid = "0b6c1d2e-3f40-4152-8364-758697a8b9c0"
	in := `{"session_id":"` + sid + `","hook_event_name":"UserPromptSubmit","cwd":"/srv/app"}`
	mustRun(t, in, "system", "event", "--from-hook", "--tool", "claude")
	mustRun(t, `{"session_id":"`+sid+`","hook_event_name":"Notification","message":"Claude needs your permission to use Bash","notification_type":"permission_prompt"}`,
		"system", "event", "--from-hook", "--tool", "claude")
	mustRun(t, `{"session_id":"`+sid+`","hook_event_name":"NoSuchEvent"}`, "system", "event", "--from-hook", "--tool", "claude")
	codexArg := `{"type":"agent-turn-complete","thread-id":"7d1e2f30-4a5b-4c6d-8e9f-a0b1c2d3e4f5","cwd":"/srv/app"}`
	mustRun(t, "", "system", "event", "--from-hook", "--tool", "codex", codexArg)
	t.Setenv("CAIRN_CONVERSATION", "01JW00000000000000000000W1")
	mustRun(t, `{"session_id":"11111111-2222-4333-8444-555555555555","hook_event_name":"Stop"}`, "system", "event", "--from-hook", "--tool", "claude")

	dirs := testDirs(t)
	all, err := agentStore(dirs).List(conv.Filter{Archived: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("records %+v", all)
	}
	for _, c := range all {
		switch c.Tool {
		case "claude":
			if c.NativeID != sid || c.State != conv.StateWaiting || c.WaitingFor != conv.WaitingPermission || c.Cwd != "/srv/app" {
				t.Errorf("claude record %+v", c)
			}
		case "codex":
			if c.State != conv.StateIdle {
				t.Errorf("codex record %+v", c)
			}
		}
	}
	// Garbage in: still exit 0, nothing recorded.
	t.Setenv("CAIRN_CONVERSATION", "")
	if out, err := runHost(t, "not json", "system", "event", "--from-hook", "--tool", "claude"); err != nil {
		t.Fatalf("garbage: %v %s", err, out)
	}
	if out, err := runHost(t, "", "system", "event", "--from-hook", "--tool", "nope"); err != nil || !strings.Contains(out, "unknown tool") {
		t.Fatalf("unknown tool: %v %s", err, out)
	}
}

// TestEventFromHookResumedByHand: a stopped conversation the user resumes
// outside cairn comes back to life from its hooks.
func TestEventFromHookResumedByHand(t *testing.T) {
	hooksHome(t)
	t.Setenv("CAIRN_CONVERSATION", "")
	const sid = "0b6c1d2e-3f40-4152-8364-758697a8b9c0"
	s := agentStore(testDirs(t))
	if err := s.Put(conv.Conversation{ID: "01JW00000000000000000000S1", Tool: "claude", NativeID: sid, State: conv.StateStopped}); err != nil {
		t.Fatal(err)
	}
	mustRun(t, `{"session_id":"`+sid+`","hook_event_name":"UserPromptSubmit"}`, "system", "event", "--from-hook", "--tool", "claude")
	c, _, err := s.Get("01JW00000000000000000000S1")
	if err != nil || c.State != conv.StateWorking {
		t.Fatalf("%v %+v", err, c)
	}
}

// TestHookFindingsOnlyInstalledAndBroken: the doctor says nothing about
// hooks until cairn's installed ones run a cairn that is gone.
func TestHookFindingsOnlyInstalledAndBroken(t *testing.T) {
	_, claude, _ := hooksHome(t)
	oldExe := exePath
	t.Cleanup(func() { exePath = oldExe })
	old := filepath.Join(t.TempDir(), "cairn-old")
	writeFile(t, old, "#!/bin/sh\n")
	if err := os.Chmod(old, 0o755); err != nil {
		t.Fatal(err)
	}
	exePath = func() (string, error) { return old, nil }
	writeFile(t, claude, "{ // jsonc\n}\n") // unreadable, but nothing of cairn's in it
	if fs := hookFindings(); len(fs) != 0 {
		t.Fatalf("not installed: %+v", fs)
	}
	writeFile(t, claude, "{}\n")
	mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--yes")
	if fs := hookFindings(); len(fs) != 0 {
		t.Fatalf("installed: %+v", fs)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	exePath = oldExe
	if fs := hookFindings(); len(fs) != 1 || fs[0].Check != "claude" || !strings.Contains(fs[0].Detail, "not there") {
		t.Fatalf("broken: %+v", fs)
	}
}

// TestAgentHooksBrokenAccountHidesNothing: an account whose settings.json
// is a dangling link is a broken row of its own; main stays in status,
// the doctor still warns on main's broken hooks, install skips the bad
// account, and undo of main's install still works.
func TestAgentHooksBrokenAccountHidesNothing(t *testing.T) {
	dir, claude, _ := hooksHome(t)
	mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--yes")
	dev := filepath.Join(dir, "data", "cairn", "accounts", "claude", "dev")
	if err := os.MkdirAll(dev, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "gone", "settings.json"), filepath.Join(dev, "settings.json")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "config", "cairn", "accounts", "accounts.json"), `{"claude": ["work", "dev"]}`)
	got := readFile(t, claude)
	i := strings.Index(got, `"'`)
	j := strings.Index(got[i:], `' system event`)
	writeFile(t, claude, strings.ReplaceAll(got, got[i+2:i+j], "/gone/cairn"))

	st := mustRun(t, "", "agent", "hooks", "status", "--tool", "claude")
	if !strings.Contains(st, "main,work") || !strings.Contains(st, "/gone/cairn") || !strings.Contains(st, "dev") || strings.Count(st, "broken") != 2 {
		t.Fatalf("status:\n%s", st)
	}
	if fs := hookFindings(); len(fs) != 1 || !strings.Contains(fs[0].Detail, "main,work") {
		t.Fatalf("doctor findings %+v", fs)
	}
	if out := mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--all-accounts", "--plan"); !strings.Contains(out, "claude@dev: skipped") {
		t.Fatalf("install --all-accounts:\n%s", out)
	}
	if out := mustRun(t, "", "undo"); !strings.Contains(out, "cairn agent hooks status") || strings.Contains(out, "cairn sync") {
		t.Fatalf("undo hint:\n%s", out)
	}
	if readFile(t, claude) != userClaudeSettings {
		t.Fatalf("undo:\n%s", readFile(t, claude))
	}
}

// TestHookSelfPrefersThePathLink: a hook runs the cairn on PATH (a link
// that survives upgrades) when it is this binary, not the link's target.
func TestHookSelfPrefersThePathLink(t *testing.T) {
	_, claude, _ := hooksHome(t)
	oldExe := exePath
	t.Cleanup(func() { exePath = oldExe })
	tmp := t.TempDir()
	real := filepath.Join(tmp, "Cellar", "cairn", "1.0", "cairn")
	writeFile(t, real, "#!/bin/sh\n")
	if err := os.Chmod(real, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(bin, "cairn")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	exePath = func() (string, error) { return real, nil }
	mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--yes")
	if got := readFile(t, claude); !strings.Contains(got, "'"+filepath.Join(bin, "cairn")+"' system event") {
		t.Fatalf("settings.json:\n%s", got)
	}
	if st := mustRun(t, "", "agent", "hooks", "status", "--tool", "claude"); !strings.Contains(st, " installed ") {
		t.Fatalf("status:\n%s", st)
	}
}

// ~/.claude a link into a dotfiles repository, an account's settings.json
// a link to the same file: one file, listed once for both accounts.
func TestAgentHooksSymlinkedToolDirIsOneFile(t *testing.T) {
	dir, _, _ := hooksHome(t)
	dots := filepath.Join(dir, "dotfiles", "claude")
	if err := os.MkdirAll(filepath.Dir(dots), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, ".claude"), dots); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dots, filepath.Join(dir, ".claude")); err != nil {
		t.Fatal(err)
	}
	if plan := mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--all-accounts", "--plan"); !strings.Contains(plan, "claude@main,work") {
		t.Fatalf("plan:\n%s", plan)
	}
	mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--all-accounts", "--yes")
	if got := readFile(t, filepath.Join(dots, "settings.json")); strings.Count(got, "--from-hook") != 7 {
		t.Fatalf("settings.json:\n%s", got)
	}
	mustRun(t, "", "undo")
	if got := readFile(t, filepath.Join(dots, "settings.json")); got != userClaudeSettings {
		t.Fatalf("undo:\n%s", got)
	}
}
