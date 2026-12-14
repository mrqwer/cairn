package tui_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/view"
)

// g a opens the triage view (with the selected project's tab); Enter
// resumes, Space selects several and the triage keys act on them all, m
// picks the project, d asks first.
func TestTriageKeys(t *testing.T) {
	m, c := homeModel(t)
	keys(t, m, c, typed("ga")...)
	b := frame(m, 160, 40)
	contains(t, b, "Triage", "project api", "login", "cache", "older")
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || !slices.Equal(e.Run.Argv, []string{"agents", "resume", "01C1"}) {
		t.Fatalf("Enter: %+v", e.Run)
	}
	keys(t, m, c, typed("  ")...) // login and cache
	contains(t, frame(m, 160, 40), "✓")
	if e := keys(t, m, c, typed("*")...); e.Run == nil || strings.Join(e.Run.Argv, " ") != "agents mark 01C1 01C3 important" {
		t.Fatalf("*: %+v", e.Run)
	}
	keys(t, m, c, typed("m")...) // on older, the selection was used
	contains(t, frame(m, 160, 40), "move to project · web", "move to project · none")
	e := keys(t, m, c, append(typed("web"), key(term.KeyEnter))...)
	if e.Run == nil || strings.Join(e.Run.Argv, " ") != "agents move 01C0 --project=web" {
		t.Fatalf("m: %+v", e.Run)
	}
	if e := keys(t, m, c, typed("d")...); e.Run != nil {
		t.Fatalf("d ran without asking: %+v", e.Run)
	}
	contains(t, frame(m, 160, 40), `"older" (codex · api)`)
	if e := keys(t, m, c, typed("y")...); e.Run == nil || strings.Join(e.Run.Argv, " ") != "agents archive 01C0" {
		t.Fatalf("d y: %+v", e.Run)
	}
	if e := keys(t, m, c, typed("u")...); e.Run != nil || !strings.Contains(lines(frame(m, 160, 40))[39], view.NothingArchived) {
		t.Fatalf("u on a live conversation: %+v", e.Run)
	}
}

// The palette reaches triage; the preview shows the selected
// conversation's transcript; Tab goes through the quick filters.
func TestTriagePaletteTabsPreview(t *testing.T) {
	m, c := homeModel(t)
	m.SetSize(160, 40)
	keys(t, m, c, palette("triage", false)...)
	frame(m, 160, 40)
	run(t, m, c, m.Poll()) // the first preview is asked on the timer
	b := frame(m, 160, 40)
	contains(t, b, "Triage", "the login form loops")
	keys(t, m, c, key(term.KeyTab)) // project api
	keys(t, m, c, key(term.KeyTab)) // unassigned
	b = frame(m, 160, 40)
	contains(t, b, view.TriageEmpty[:20])
	lacks(t, b, "login")
}
