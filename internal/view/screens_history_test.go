package view_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

func histFixture() view.HistoryJSON {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	return view.HistoryJSON{Events: []view.HistoryEvent{
		{ID: "000003", TS: t0, Kind: "config untrust", Summary: "config untrust mcp.srv", Latest: true},
		{ID: "000002", TS: t0.Add(-time.Hour), Kind: "undo", Summary: "undo 000001"},
		{ID: "000001", TS: t0.Add(-2 * time.Hour), Kind: "project edit", Summary: "project edit api", Undone: true},
	}}
}

func TestHistorySubtitleVerbatim(t *testing.T) {
	s := load(t, &viewtest.Fake{}, view.ScreenHistory, view.Params{})
	if s.Subtitle != "Every config change is recorded. Undo restores the file as it was. Undo changes config only; run apply afterwards." {
		t.Fatalf("subtitle %q", s.Subtitle)
	}
	if s.Title != "History" || s.Empty == "" {
		t.Fatalf("screen %+v", s)
	}
}

func TestHistoryPillsUndoneLatest(t *testing.T) {
	f := &viewtest.Fake{Hist: histFixture()}
	s := load(t, f, view.ScreenHistory, view.Params{})
	if len(s.Rows) != 3 {
		t.Fatalf("rows %+v", s.Rows)
	}
	if s.Rows[0].Cells[0] != "4 min ago" || s.Rows[0].Cells[1] != "config untrust mcp.srv" {
		t.Fatalf("row %+v", s.Rows[0])
	}
	pill := func(r view.Row) string {
		var out []string
		for _, p := range r.Pills {
			out = append(out, p.Label+"="+string(p.State.Tone))
		}
		return strings.Join(out, ",")
	}
	if pill(s.Rows[0]) != "latest=info" || pill(s.Rows[1]) != "" || pill(s.Rows[2]) != "undone=idle" {
		t.Fatalf("pills %q %q %q", pill(s.Rows[0]), pill(s.Rows[1]), pill(s.Rows[2]))
	}
	u, ok := actionByID(s.Rows[0].Actions, "history.undo")
	if !ok || u.Command() != "cairn undo 000003" || u.Mode != view.ModeRun || u.Web != view.ModeConfirm || u.Key != "" ||
		strings.Join(u.Preview, " ") != "history show 000003 --json" || u.WebDisabled != "" {
		t.Fatalf("undo %+v", u)
	}
	r, ok := actionByID(s.Rows[0].Actions, "history.restore")
	if !ok || r.Command() != "cairn history restore 000003" || r.Mode != view.ModeHandoff || r.Web != view.ModeShow || r.Key != "" {
		t.Fatalf("restore %+v", r)
	}
	// An undone event and an undo itself offer no undo.
	for _, row := range s.Rows[1:] {
		if _, ok := actionByID(row.Actions, "history.undo"); ok {
			t.Errorf("%s offers undo", row.ID)
		}
	}
	// Detail: absolute time and each file's diff.
	f.Shown = map[string]view.HistoryShowJSON{"000003": {HistoryEvent: f.Hist.Events[0],
		Files: []view.HistoryFileJSON{{Path: "/h/trust.json", Diff: "-a\n+b\n"}}}}
	s = load(t, f, view.ScreenHistory, view.Params{ID: "000003"})
	d := s.Detail
	if d == nil || d.Title != "config untrust mcp.srv" {
		t.Fatalf("detail %+v", d)
	}
	found := false
	for _, fl := range d.Fields {
		found = found || (fl.Label == "Time" && fl.Value == "2026-12-09 12:00:00 UTC")
	}
	if !found {
		t.Fatalf("fields %+v", d.Fields)
	}
	if len(d.Sections) != 1 || d.Sections[0].Title != "/h/trust.json" || !d.Sections[0].Code || strings.Join(d.Sections[0].Lines, "|") != "-a|+b" {
		t.Fatalf("sections %+v", d.Sections)
	}
}

func TestUndoRegrantHandoffAndWebDisabled(t *testing.T) {
	f := &viewtest.Fake{Hist: histFixture(), Regrant: map[string][]string{"000003": {"mcp.srv", "hook.fmt"}},
		Shown: map[string]view.HistoryShowJSON{"000003": {HistoryEvent: histFixture().Events[0]}}}
	s := load(t, f, view.ScreenHistory, view.Params{ID: "000003"})
	for _, as := range [][]view.Action{s.Rows[0].Actions, s.Detail.Actions} {
		u, ok := actionByID(as, "history.undo")
		if !ok || u.Mode != view.ModeHandoff || u.Web != view.ModeConfirm || u.Disabled != "" {
			t.Fatalf("undo %+v", u)
		}
		if u.WebDisabled != "Undoing this gives approvals back (mcp.srv, hook.fmt); run cairn undo 000003 in a terminal" {
			t.Fatalf("web disabled %q", u.WebDisabled)
		}
		if u.WebArgv() != nil {
			t.Fatalf("web argv %v", u.WebArgv())
		}
	}
	if f.Calls("Regrants") != 1 {
		t.Fatalf("regrants calls %d: one batch per load", f.Calls("Regrants"))
	}
	// Regrants that cannot be read: hand off, and the web says so.
	f.RegrantErr = errors.New("history: permission denied")
	s = load(t, f, view.ScreenHistory, view.Params{})
	u, _ := actionByID(s.Rows[0].Actions, "history.undo")
	if u.Mode != view.ModeHandoff || u.WebDisabled != "Whether undoing this gives approvals back could not be checked; run cairn undo 000003 in a terminal" {
		t.Fatalf("undo with unread regrants %+v", u)
	}
}
