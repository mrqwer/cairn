package tui_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/ui/tui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

// implicitFake is dataFake with two repositories of conversations that
// no project file declares.
func implicitFake() *viewtest.Fake {
	f := dataFake()
	f.TasksData.Convs = append(f.TasksData.Convs,
		conv.Conversation{ID: "01I1", Name: "flaky test", Tool: "claude", Cwd: "/home/u/side/sub", LastActivityAt: t0.Add(-time.Hour)},
		conv.Conversation{ID: "01I2", Name: "readme", Tool: "codex", Cwd: "/home/u/blog", LastActivityAt: t0.Add(-2 * time.Hour)})
	f.TasksData.States["01I1"], f.TasksData.States["01I2"] = conv.StateStopped, conv.StateStopped
	f.TasksData.Roots = map[string]string{"01I1": "/home/u/side", "01I2": "/home/u/blog"}
	return f
}

// TestHomeOtherRepos: with declared projects the implicit ones sit
// collapsed under "other repos (N)"; Enter opens the group, then a repo's
// conversations; a repo's only action is promote; a filter finds them.
func TestHomeOtherRepos(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(implicitFake(), tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), Tools: []string{"claude"}})
	run(t, m, c, m.Init())
	contains(t, frame(m, 120, 40), view.OtherReposRow(2))
	lacks(t, frame(m, 120, 40), "side", "blog")
	keys(t, m, c, typed("G")...)
	keys(t, m, c, key(term.KeyEnter))
	contains(t, frame(m, 120, 40), "▾ "+view.OtherReposRow(2), "side", "blog")
	contains(t, frame(m, 120, 40), "    ▸ blog") // indented inside the group
	keys(t, m, c, typed("j")...)                 // side: the newest
	contains(t, frame(m, 200, 40), "promote:", "cairn project add side --root=/home/u/side --template=shell", view.ImplicitHelp)
	if e := keys(t, m, c, typed("nu")...); e.Run != nil {
		t.Fatalf("n on an implicit project ran %v (it has no project file)", e.Run.Argv)
	}
	keys(t, m, c, key(term.KeyEnter))
	contains(t, frame(m, 120, 40), "flaky test")
	// The filter finds an implicit repo without opening the group.
	m2 := tui.New(implicitFake(), tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m2, c, m2.Init())
	keys(t, m2, c, typed("/blog")...)
	contains(t, frame(m2, 120, 40), view.OtherReposRow(2), "blog")
	lacks(t, frame(m2, 120, 40), "side")
}

// TestHomeImplicitOnly: with no project file the implicit projects are the
// rows themselves (no group), newest first.
func TestHomeImplicitOnly(t *testing.T) {
	f := implicitFake()
	f.WS = view.WorkspaceData{WS: &view.Workspace{}}
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	b := frame(m, 120, 40)
	lacks(t, b, view.OtherRepos, view.HomeEmpty)
	ls := lines(b)
	side, blog := slices.IndexFunc(ls, func(l string) bool { return strings.Contains(l, "side") }), slices.IndexFunc(ls, func(l string) bool { return strings.Contains(l, "blog") })
	if side < 0 || blog < 0 || side > blog {
		t.Fatalf("rows side %d blog %d, want both, newest first:\n%s", side, blog, b.Text())
	}
}

// TestHomeWithoutNotesModule: a fresh HOME (notes module off) shows no
// DevLog daily in the strip and no DevLog line in a project's preview.
func TestHomeWithoutNotesModule(t *testing.T) {
	f := implicitFake()
	f.Cockpits, f.DailyNote = nil, view.Daily{}
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.Set{}, Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	run(t, m, c, m.Refresh(view.ScreenHome))
	keys(t, m, c, key(term.KeyCtrlL))
	b := frame(m, 200, 40)
	lacks(t, b, view.NoDaily, "DevLog")
	contains(t, b, "api")
}
