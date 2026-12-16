package view_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"

	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

// TestWebActionArgv: every action the web runs is built as its screen
// builds it, and WebArgv adds --yes exactly where the command takes it.
func TestWebActionArgv(t *testing.T) {
	src := &viewtest.Fake{}
	cases := []struct {
		id      string
		p       map[string]string
		argv    []string
		preview []string
	}{
		{"ws.up", nil, []string{"sync"}, []string{"sync", "--plan", "--json"}},
		{"ws.apply", map[string]string{"project": "api"}, []string{"sync", "api", "--yes"}, []string{"sync", "api", "--plan", "--json"}},
		{"task.new", map[string]string{"project": "api", "tool": "claude", "checkout": "worktree", "title": "-rf fix it"},
			[]string{"task", "new", "--project", "api", "--tool", "claude", "--worktree", "--", "-rf fix it"}, nil},
		{"task.new", map[string]string{"project": "api", "tool": "codex", "checkout": "here", "title": "x"},
			[]string{"task", "new", "--project", "api", "--tool", "codex", "--here", "--", "x"}, nil},
		{"agents.resume", map[string]string{"conv": "01C1"}, []string{"agent", "open", "01C1"}, nil},
		{"task.finish", map[string]string{"task": "fix-login", "mode": "merge"}, []string{"task", "finish", "fix-login", "--merge", "--yes"},
			[]string{"task", "finish", "fix-login", "--merge", "--dry-run", "--json"}},
		{"agents.archive", map[string]string{"conv": "01C1"}, []string{"agent", "archive", "01C1"}, nil},
		{"knowledge.confirm", map[string]string{"note": "api/pool.md"}, []string{"note", "confirm", "api/pool.md"}, nil},
		{"knowledge.archive", map[string]string{"note": "api/pool.md"}, []string{"note", "archive", "api/pool.md"}, nil},
		{"config.apply", map[string]string{"item": "mcp.srv"}, []string{"config", "apply", "--item", "mcp.srv", "--yes"},
			[]string{"config", "diff", "mcp.srv", "--json"}},
		{"config.apply", map[string]string{}, []string{"config", "apply", "--yes"}, []string{"config", "diff", "--json"}},
		{"config.untrust", map[string]string{"item": "mcp.srv"}, []string{"config", "untrust", "mcp.srv"}, nil},
		{"history.undo", map[string]string{"event": "000003"}, []string{"undo", "000003"}, []string{"history", "show", "000003", "--json"}},
	}
	for _, c := range cases {
		a, err := view.WebAction(context.Background(), src, c.id, c.p)
		if err != nil {
			t.Errorf("%s: %v", c.id, err)
			continue
		}
		if a.ID != c.id || a.Web != view.ModeConfirm || !slices.Equal(a.WebArgv(), c.argv) || !slices.Equal(a.Preview, c.preview) {
			t.Errorf("%s: id %q web %q argv %q preview %q", c.id, a.ID, a.Web, a.WebArgv(), a.Preview)
		}
	}
	for _, id := range []string{"config.trust", "config.adopt", "history.restore", "host.apply", "ws.prune", "", "ws.up "} {
		if _, err := view.WebAction(context.Background(), src, id, nil); !errors.Is(err, view.ErrNotWebAction) {
			t.Errorf("%q: %v", id, err)
		}
	}
}

// TestWebActionHomeAndTriage: the home and triage actions run from the
// web are the argv the terminal UI runs for the same key, made runnable
// after the page showed them; bulk ones act on every conversation named.
func TestWebActionHomeAndTriage(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	arch := now
	src := &viewtest.Fake{TasksData: view.TasksData{Convs: []conv.Conversation{
		{ID: "01C1", Tool: "claude", Project: "api", LastActivityAt: now},
		{ID: "01C2", Tool: "codex", LastActivityAt: now.Add(-time.Hour)},
		{ID: "01C3", Tool: "claude", ArchivedAt: &arch},
	}}}
	cases := []struct {
		id      string
		p       map[string]string
		argv    []string
		preview []string
	}{
		{"agents.name", map[string]string{"conv": "01C1", "name": "-login"}, []string{"agent", "name", "--", "01C1", "-login"}, nil},
		{"agents.move", map[string]string{"convs": "01C1,01C2", "project": "web"}, []string{"agent", "move", "01C1", "01C2", "--project=web"}, nil},
		{"agents.move", map[string]string{"convs": "01C2", "project": "none"}, []string{"agent", "move", "01C2", "--project=none"}, nil},
		{"agents.mark.important", map[string]string{"convs": "01C1"}, []string{"agent", "mark", "01C1", "important"}, nil},
		{"agents.mark.open", map[string]string{"convs": "01C1,01C2"}, []string{"agent", "mark", "01C1", "01C2", "open"}, nil},
		{"agents.unarchive", map[string]string{"convs": "01C1,01C3"}, []string{"agent", "unarchive", "01C3"}, nil},
		{"agents.archive", map[string]string{"convs": "01C1,01C3,01C2"}, []string{"agent", "archive", "01C1", "01C2"}, nil},
		{"agents.new", map[string]string{"project": "api", "tool": "codex"}, []string{"agent", "new", "codex", "--project=api", "--now"}, nil},
		{"ws.open", map[string]string{"project": "api"}, []string{"open", "api"}, nil},
		{"ws.plan", map[string]string{"project": "api"}, []string{"sync", "api", "--plan"}, nil},
		{"note.open", map[string]string{"project": "api"}, []string{"open", "api", "--note"}, nil},
		{"agents.clean", map[string]string{}, []string{"agent", "clean", "--yes"}, []string{"agent", "clean"}},
		{"agents.clean", map[string]string{"project": "none"}, []string{"agent", "clean", "--project=none", "--yes"}, []string{"agent", "clean", "--project=none"}},
		{"doctor", nil, []string{"doctor"}, nil},
		// The page's revisions (rev), of the items the command changes,
		// right after the command's words (spec §5).
		{"agents.name", map[string]string{"conv": "01C1", "name": "-login", "rev": "a1"}, []string{"agent", "name", "--expect-rev=a1", "--", "01C1", "-login"}, nil},
		{"agents.mark.open", map[string]string{"convs": "01C1,01C2", "rev": "a1,a2"}, []string{"agent", "mark", "--expect-rev=a1,a2", "01C1", "01C2", "open"}, nil},
		{"agents.archive", map[string]string{"convs": "01C1,01C3,01C2", "rev": "a1,a3,a2"}, []string{"agent", "archive", "--expect-rev=a1,a2", "01C1", "01C2"}, nil},
		{"agents.move", map[string]string{"convs": "01C2", "project": "none", "rev": "a2"}, []string{"agent", "move", "--expect-rev=a2", "01C2", "--project=none"}, nil},
		{"accounts.default", map[string]string{"tool": "claude", "account": "work", "rev": "f0"}, []string{"account", "default", "--expect-rev=f0", "claude", "work"}, nil},
		// Harness: the diff first (--plan), then the write.
		{"harness.install", map[string]string{"tool": "claude"}, []string{"agent", "hooks", "install", "--tool", "claude", "--yes"}, []string{"agent", "hooks", "install", "--tool", "claude", "--plan"}},
		{"harness.install", map[string]string{"tool": "codex", "account": "work"}, []string{"agent", "hooks", "install", "--tool", "codex", "--account", "work", "--yes"},
			[]string{"agent", "hooks", "install", "--tool", "codex", "--account", "work", "--plan"}},
	}
	if _, err := view.WebAction(context.Background(), src, "agents.mark.open", map[string]string{"convs": "01C1,01C2", "rev": "a1"}); !errors.Is(err, view.ErrRevCount) {
		t.Errorf("one revision for two conversations: %v", err)
	}
	for _, c := range cases {
		a, err := view.WebAction(context.Background(), src, c.id, c.p)
		if err != nil {
			t.Errorf("%s: %v", c.id, err)
			continue
		}
		if a.ID != c.id || !slices.Equal(a.WebArgv(), c.argv) || !slices.Equal(a.Preview, c.preview) {
			t.Errorf("%s %v: id %q argv %q preview %q", c.id, c.p, a.ID, a.WebArgv(), a.Preview)
		}
	}
	if a, err := view.WebAction(context.Background(), src, "agents.unarchive", map[string]string{"convs": "01C1"}); err != nil || a.WebArgv() != nil {
		t.Errorf("unarchive of a live conversation: %v %q", err, a.WebArgv())
	}
}

// TestWebActionUndoRegrants: an undo that gives approvals back, or whose
// regrants cannot be checked, is refused on the web (no argv) with the
// terminal command, as on the History screen.
func TestWebActionUndoRegrants(t *testing.T) {
	src := &viewtest.Fake{Regrant: map[string][]string{"000003": {"mcp.srv"}}}
	a, err := view.WebAction(context.Background(), src, "history.undo", map[string]string{"event": "000003"})
	if err != nil || a.WebArgv() != nil || a.WebDisabled == "" {
		t.Fatalf("regrant: %v %q %q", err, a.WebArgv(), a.WebDisabled)
	}
	src = &viewtest.Fake{RegrantErr: errors.New("unreadable")}
	a, err = view.WebAction(context.Background(), src, "history.undo", map[string]string{"event": "000003"})
	if err != nil || a.WebArgv() != nil || a.WebDisabled == "" {
		t.Fatalf("unchecked: %v %q %q", err, a.WebArgv(), a.WebDisabled)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := view.WebAction(ctx, &viewtest.Fake{}, "history.undo", map[string]string{"event": "000003"}); err == nil {
		t.Fatal("a cancelled load built an action")
	}
}
