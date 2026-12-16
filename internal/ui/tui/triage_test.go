package tui_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
	vrun "github.com/mrqwer/cairn/v3/internal/view/run"
)

// g a opens the triage view (with the selected project's tab); Enter
// resumes, Space selects several and the triage keys act on them all, m
// picks the project, d asks first.
func TestTriageKeys(t *testing.T) {
	m, c := homeModel(t)
	keys(t, m, c, typed("ga")...)
	b := frame(m, 160, 40)
	contains(t, b, "Triage", "project api", "login", "cache", "older")
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01C1"}) {
		t.Fatalf("Enter: %+v", e.Run)
	}
	keys(t, m, c, typed("  ")...) // login and cache
	contains(t, frame(m, 160, 40), "✓")
	contains(t, frame(m, 160, 40), "2 selected")
	e := keys(t, m, c, typed("*")...)
	if e.Run == nil || strings.Join(plain(e.Run.Argv), " ") != "agent mark 01C1 01C3 important" {
		t.Fatalf("*: %+v", e.Run)
	}
	m.JobStarted(1, e.Run.Argv) // a failed run keeps the selection
	m.JobEvent(vrun.JobEvent{Job: 1, Done: true, Code: 1})
	contains(t, frame(m, 160, 40), "2 selected")
	e = keys(t, m, c, typed("*")...)
	m.JobStarted(2, e.Run.Argv) // a success clears it
	m.JobEvent(vrun.JobEvent{Job: 2, Done: true, Code: 0})
	lacks(t, frame(m, 160, 40), "selected")
	keys(t, m, c, typed("m")...) // on older, the selection was used
	contains(t, frame(m, 160, 40), "move to project · web", "move to project · none")
	e = keys(t, m, c, append(typed("web"), key(term.KeyEnter))...)
	if e.Run == nil || strings.Join(plain(e.Run.Argv), " ") != "agent move 01C0 --project=web" {
		t.Fatalf("m: %+v", e.Run)
	}
	if e := keys(t, m, c, typed("d")...); e.Run != nil {
		t.Fatalf("d ran without asking: %+v", e.Run)
	}
	contains(t, frame(m, 160, 40), `"older" (codex · api)`)
	if e := keys(t, m, c, typed("y")...); e.Run == nil || strings.Join(plain(e.Run.Argv), " ") != "agent archive 01C0" {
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

// Every screen draws before its load arrives (a real loop draws while
// the load runs): on first entry, after Tab, and when triage is entered
// again from another project.
func TestScreensDrawBeforeLoad(t *testing.T) {
	for _, r := range "dhtkcsowa" {
		m, c := homeModel(t)
		m.Key(term.Key{Code: term.KeyRune, Rune: 'g'})
		e := m.Key(term.Key{Code: term.KeyRune, Rune: r})
		for _, w := range []int{80, 120, 160} {
			frame(m, w, 40)
		}
		run(t, m, c, e)
		e = m.Key(key(term.KeyTab))
		frame(m, 120, 40)
		run(t, m, c, e)
	}
	m, c := homeModel(t)
	keys(t, m, c, typed("ga")...)
	keys(t, m, c, typed("q")...)
	keys(t, m, c, typed("j")...) // the web project
	m.Key(term.Key{Code: term.KeyRune, Rune: 'g'})
	m.Key(term.Key{Code: term.KeyRune, Rune: 'a'})
	frame(m, 160, 40)
}

// In triage, Enter in the filter keeps it and goes back to the list
// (nothing runs); Space then selects among the hits; Esc clears the
// filter, a second Esc the selection, x too.
func TestTriageFilterThenSelect(t *testing.T) {
	m, c := homeModel(t)
	keys(t, m, c, typed("ga")...)
	keys(t, m, c, typed("/older")...)
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run != nil {
		t.Fatalf("Enter in the filter ran %v", e.Run.Argv)
	}
	keys(t, m, c, typed(" ")...)
	b := frame(m, 160, 40)
	contains(t, b, "/older", "1 selected")
	lacks(t, b, "login")
	keys(t, m, c, key(term.KeyEsc)) // the filter goes, the selection stays
	contains(t, frame(m, 160, 40), "1 selected", "login")
	keys(t, m, c, typed("d")...)
	if l := lines(frame(m, 160, 40))[39]; !strings.Contains(l, `Archive conversation "older" (codex · api)?`) {
		t.Fatalf("question %q", l)
	}
	keys(t, m, c, typed("n")...)
	keys(t, m, c, key(term.KeyEsc)) // a second Esc: the selection goes
	lacks(t, frame(m, 160, 40), "selected")
	keys(t, m, c, typed("gg  ")...)
	keys(t, m, c, typed("d")...)
	if l := lines(frame(m, 160, 40))[39]; !strings.Contains(l, `Archive 2 conversations: "login", "cache"?`) {
		t.Fatalf("question %q", l)
	}
	keys(t, m, c, typed("n")...)
	keys(t, m, c, typed("x")...)
	lacks(t, frame(m, 160, 40), "selected")
}

// The triage rows use home's state glyphs; at 80 columns the footer keeps
// the triage keys m * o d.
func TestTriageGlyphsAndNarrowFooter(t *testing.T) {
	m, c := homeModel(t)
	keys(t, m, c, typed("ga")...)
	contains(t, frame(m, 160, 40), "◐ working", "○ stopped")
	last := lines(frame(m, 80, 24))[23]
	for _, k := range []string{"m move", "* important", "o open", "d archive"} {
		if !strings.Contains(last, k) {
			t.Fatalf("80 columns footer lacks %q: %q", k, last)
		}
	}
}
