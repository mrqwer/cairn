package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

func TestSyncPlansAndApplies(t *testing.T) {
	dir, fd := wsTestEnv(t)
	addProject(t, "web", dir)
	out := mustRun(t, "", "sync", "web", "--plan")
	if !strings.Contains(out, "create-session") || len(fd.mutations()) != 0 {
		t.Fatalf("sync --plan: %v\n%s", fd.mutations(), out)
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	out = mustRun(t, "", "sync", "--yes")
	if len(fd.mutations()) == 0 || !strings.Contains(out, "1 project · 1 created · 0 unchanged · 0 failed") {
		t.Fatalf("sync: %v\n%s", fd.mutations(), out)
	}
	// As up, sync copies the display variables (clipboard) into tmux.
	if os.Getenv("WAYLAND_DISPLAY") != "wayland-test" {
		t.Fatal("sync did not set the display variables")
	}
	if out := mustRun(t, "", "sync", "--plan"); !strings.Contains(out, "nothing to do") {
		t.Fatalf("plan after sync:\n%s", out)
	}
	for _, args := range [][]string{{"sync", "--plan", "--yes"}, {"sync", "--json"}} {
		if _, err := runHost(t, "", args...); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}

func TestProjectImportPrintIsCapture(t *testing.T) {
	_, fd := wsTestEnv(t)
	fd.live = liveSnapshot()
	fd.idle = true
	now, _, err := runSplit(t, "project", "import", "web", "--print", "--force")
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := runSplit(t, "capture", "web")
	if err != nil {
		t.Fatal(err)
	}
	// The same proposal; each names the flags of the command that ran.
	body, hint, _ := strings.Cut(now, "\n# import it with: ")
	oldBody, oldHint, _ := strings.Cut(old, "\n# save it with: ")
	if body != oldBody || !strings.Contains(body, `id = "web"`) || hint != "cairn project import web --id web\n" || oldHint != "cairn capture web --id web --write\n" {
		t.Fatalf("project import --print:\n%s\ncapture:\n%s", now, old)
	}
	if m := fd.mutations(); len(m) != 0 {
		t.Fatalf("--print touched tmux: %v", m)
	}
	// The printed hint runs.
	mustRun(t, "", strings.Fields(strings.TrimPrefix(strings.TrimSpace(hint), "cairn "))...)
	if _, err := os.Stat(projectPath(t, "web")); err != nil {
		t.Fatalf("the hint did not import: %v", err)
	}
}

func TestProjectUnarchive(t *testing.T) {
	dir, _ := wsTestEnv(t)
	addProject(t, "demo", dir)
	mustRun(t, "", "project", "archive", "demo")
	mustRun(t, "", "project", "unarchive", "demo")
	data, _ := os.ReadFile(projectPath(t, "demo"))
	if p, err := workspace.Decode(data); err != nil || (p.Status != "" && p.Status != workspace.StatusActive) {
		t.Fatalf("unarchived: %v\n%s", err, data)
	}
}

func TestLsShowsProjectsAndLatestConversations(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	p := writeClaudeTranscript(t, dir, nativeUUID(1), dir, findT0, "fix the login flow", "ok")
	putConvs(t, dir, conv.Conversation{ID: "01A", Tool: "claude", NativeID: nativeUUID(1), Project: "demo", State: conv.StateStopped, TranscriptRef: p})
	out := mustRun(t, "", "ls")
	for _, want := range []string{"demo", "CONVERSATION", "fix the login flow"} {
		if !strings.Contains(out, want) {
			t.Fatalf("ls lacks %q:\n%s", want, out)
		}
	}
	if got, want := mustRun(t, "", "ls", "--agents"), mustRun(t, "", "agent", "ls"); got != want {
		t.Fatalf("ls --agents:\n%s\nagent ls:\n%s", got, want)
	}
}

func TestFindGroupsConversationsAndNotes(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	writeClaudeTranscript(t, dir, nativeUUID(1), dir, findT0, "fix the login pool", "ok")
	mustRun(t, "", "agent", "import")
	kbPut(t, filepath.Join(dir, "data/cairn/knowledge"), "a.md", "# Pool note\nlogin pool size\n")
	out := mustRun(t, "", "find", "login", "pool")
	c, n := strings.Index(out, "Conversations"), strings.Index(out, "Notes")
	if c < 0 || n < c || !strings.Contains(out[c:n], "fix the login pool") || !strings.Contains(out[n:], "a.md") {
		t.Fatalf("find:\n%s", out)
	}
}

func TestNewIsAgentNew(t *testing.T) {
	root := NewRootCmd()
	top, _, err := root.Find([]string{"new"})
	if err != nil {
		t.Fatal(err)
	}
	sub, _, err := root.Find([]string{"agent", "new"})
	if err != nil {
		t.Fatal(err)
	}
	if top.Short != sub.Short || top.Flags().FlagUsages() != sub.Flags().FlagUsages() {
		t.Fatalf("cairn new differs from cairn agent new:\n%s\n%s", top.Flags().FlagUsages(), sub.Flags().FlagUsages())
	}
}
