package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/conv"
)

// migrate-windows moves the conversations of an old agents window into
// windows of their own: the file keeps its comments, the agents window goes
// with its last conversation, live panes move with break-pane (never
// killed or restarted), and undo restores the file.
func TestMigrateWindows(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "one")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "two")
	legacyAgents(t, dir)
	path := filepath.Join(dir, "config/cairn/projects/demo.toml")
	b, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append([]byte("# my comment\n"), b...), 0o644); err != nil {
		t.Fatal(err)
	}
	legacy := projectText(t, dir)
	mustRun(t, "", "up")
	ids := map[string]string{}
	panes := map[string]string{} // conversation → live pane id
	l, _ := testStore(dir).List(conv.Filter{})
	for _, c := range l {
		ids[c.Name] = c.ID
		if p := fd.pane(c.Pane); p != nil {
			panes[c.ID] = p.id
		}
	}
	if len(panes) != 2 || fd.windowOf("demo/agents/1") == nil {
		t.Fatalf("setup: panes %v", panes)
	}
	fd.calls = nil
	out, err := runHost(t, "", "agents", "migrate-windows")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "rewritten") || !strings.Contains(out, "moved live") {
		t.Fatalf("out:\n%s", out)
	}
	text := projectText(t, dir)
	if !strings.HasPrefix(text, "# my comment\n") || strings.Contains(text, `key = "agents"`) {
		t.Fatalf("config:\n%s", text)
	}
	for _, name := range []string{"one", "two"} {
		id := ids[name]
		c, _, _ := testStore(dir).Get(id)
		if c.Pane != convPane(id) {
			t.Fatalf("%s: pane key %q", name, c.Pane)
		}
		p := fd.pane(convPane(id))
		if p == nil || p.id != panes[id] {
			t.Fatalf("%s: live pane %+v, want %s\ncalls %v", name, p, panes[id], fd.calls)
		}
		if w := fd.windowOf(convPane(id)); w == nil || w.name != "✻ "+name || len(w.panes) != 1 {
			t.Fatalf("%s: window %+v", name, w)
		}
	}
	for _, c := range fd.calls {
		if strings.HasPrefix(c, "KillPane") || strings.HasPrefix(c, "RespawnPane") || strings.HasPrefix(c, "KillWindow") {
			t.Fatalf("a pane was killed or restarted: %v", fd.calls)
		}
	}
	if plan := mustRun(t, "", "plan"); !strings.Contains(plan, "nothing to do") {
		t.Fatalf("plan after migrate:\n%s", plan)
	}
	if again := mustRun(t, "", "agents", "migrate-windows", "--project", "demo"); !strings.Contains(again, "no conversation") {
		t.Fatalf("second run:\n%s", again)
	}
	mustRun(t, "", "undo")
	if projectText(t, dir) != legacy {
		t.Fatalf("undo:\n%s\nwant:\n%s", projectText(t, dir), legacy)
	}
}

// Without a running session only the file changes.
func TestMigrateWindowsConfigOnly(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "one")
	legacyAgents(t, dir)
	fd.calls = nil
	out := mustRun(t, "", "agents", "migrate-windows", "--project", "demo")
	if !strings.Contains(out, "cairn apply demo") || len(fd.mutations()) != 0 {
		t.Fatalf("out:\n%s\ncalls %v", out, fd.calls)
	}
	c := onlyConv(t, dir)
	if c.Pane != convPane(c.ID) || !strings.Contains(projectText(t, dir), `name = "✻ one"`) {
		t.Fatalf("record %+v\n%s", c, projectText(t, dir))
	}
	if _, err := runHost(t, "", "agents", "migrate-windows", "--project", "nope"); err == nil {
		t.Fatal("unknown project accepted")
	}
}
