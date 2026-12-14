package view_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/viewtest"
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
	for _, id := range []string{"config.trust", "config.adopt", "history.restore", "ws.open", "host.apply", "ws.prune", "", "ws.up "} {
		if _, err := view.WebAction(context.Background(), src, id, nil); !errors.Is(err, view.ErrNotWebAction) {
			t.Errorf("%q: %v", id, err)
		}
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
