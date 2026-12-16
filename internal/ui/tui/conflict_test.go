package tui_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
	vrun "github.com/mrqwer/cairn/v3/internal/view/run"
)

// plain is argv without its --expect-rev (the revisions are checked by
// TestActionsPassRevisions).
func plain(argv []string) []string {
	return slices.DeleteFunc(slices.Clone(argv), func(a string) bool { return strings.HasPrefix(a, "--expect-rev=") })
}

// An action passes the revisions of what the screen showed (spec §5); a
// job that exits 3 with them says the item changed elsewhere, keeps the
// selection and reloads the screens.
func TestActionsPassRevisions(t *testing.T) {
	m, c := homeModel(t)
	keys(t, m, c, typed("ga")...)
	keys(t, m, c, typed("  ")...) // login and cache
	e := keys(t, m, c, typed("*")...)
	if e.Run == nil {
		t.Fatal("* ran nothing")
	}
	argv := e.Run.Argv
	if len(argv) != 6 || !slices.Equal(argv[:2], []string{"agent", "mark"}) || !strings.HasPrefix(argv[2], "--expect-rev=") ||
		len(strings.Split(strings.TrimPrefix(argv[2], "--expect-rev="), ",")) != 2 || len(e.Run.Rev) != 0 {
		t.Fatalf("mark of two: %q (Rev %q)", argv, e.Run.Rev)
	}
	m.JobStarted(1, argv)
	if !m.JobEvent(vrun.JobEvent{Job: 1, Done: true, Code: vrun.ExitChanged}) {
		t.Fatal("an exit 3 did not reload the screens")
	}
	b := frame(m, 160, 40)
	contains(t, b, view.ChangedElsewhere, "2 selected")

	// Without --expect-rev an exit 3 is only an exit word.
	m, c = homeModel(t)
	keys(t, m, c, typed("ga")...)
	m.JobStarted(2, []string{"config", "apply", "--exit-code"})
	m.JobEvent(vrun.JobEvent{Job: 2, Done: true, Code: 3})
	lacks(t, frame(m, 160, 40), view.ChangedElsewhere)

	// Enter (go there) changes nothing and passes none.
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || vrun.ExpectsRev(e.Run.Argv) {
		t.Fatalf("Enter: %+v", e.Run)
	}
}
