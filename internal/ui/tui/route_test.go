package tui_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/usage"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/ui/tui"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// routeModel is the home of dataFake with claude's main account at 95 %
// of a limit and work at 31 %: routing suggests work (spec v3 §8.6).
func routeModel(t *testing.T) (*tui.Model, *clock) {
	t.Helper()
	f := dataFake()
	f.TasksData.Routes = &view.Routes{Suggest: true, Names: map[string][]string{"claude": {"main", "work"}},
		Report: usage.Report{Accounts: []usage.Account{
			{Tool: "claude", Name: "main", State: usage.StateOK, Windows: []usage.Window{{Label: "5h", Percent: 95}}, FetchedAt: time.Now()},
			{Tool: "claude", Name: "work", State: usage.StateOK, Windows: []usage.Window{{Label: "5h", Percent: 12}, {Label: "7d", Percent: 31}}, FetchedAt: time.Now()},
		}}}
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}), Tools: []string{"claude", "codex", "agy"}})
	run(t, m, c, m.Init())
	return m, c
}

// onLine moves the cursor down to the line holding s.
func onLine(t *testing.T, m *tui.Model, c *clock, s string) {
	t.Helper()
	for range 20 {
		if strings.Contains(selected(t, frame(m, 120, 40)), s) {
			return
		}
		keys(t, m, c, typed("j")...)
	}
	t.Fatalf("no line with %q:\n%s", s, frame(m, 120, 40).Text())
}

func TestRouteHintAndSwitchPreselect(t *testing.T) {
	m, c := routeModel(t)
	// The waiting claude conversation on main shows where to go.
	onLine(t, m, c, "login")
	contains(t, frame(m, 120, 40), "↷ work · limits 31%")
	keys(t, m, c, typed("a")...)
	contains(t, frame(m, 120, 40), view.FormSwitch, "work")
	e := keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"agent", "switch", "01C1", "--account=work"}) {
		t.Fatalf("a Enter: %+v", e.Run)
	}
}

func TestNewOnAccountPreselectsRoute(t *testing.T) {
	m, c := routeModel(t)
	onProject(t, m, c, "api")
	keys(t, m, c, typed("na")...)
	contains(t, frame(m, 120, 40), view.FormNewOn, "claude", "work")
	e := keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(e.Run.Argv, []string{"agent", "new", "claude", "--project=api", "--now", "--account=work"}) {
		t.Fatalf("n a Enter: %+v", e.Run)
	}
	// A typed account wins; an emptied one is the project's default.
	keys(t, m, c, typed("na")...)
	keys(t, m, c, key(term.KeyTab))
	for range 4 {
		keys(t, m, c, key(term.KeyBackspace))
	}
	e = keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(e.Run.Argv, []string{"agent", "new", "claude", "--project=api", "--now"}) {
		t.Fatalf("n a emptied: %+v", e.Run)
	}
}

func TestNewOnAccountWithoutAccountTools(t *testing.T) {
	m, c := homeModel(t) // dataFake: no routes
	keys(t, m, c, typed("na")...)
	contains(t, frame(m, 120, 40), view.NoAccountTool)
}
