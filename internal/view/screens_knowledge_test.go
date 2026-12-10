package view_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/viewtest"
)

func noteSum(ref, title, typ, project string) knowledge.Summary {
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	return knowledge.Summary{Ref: ref, Title: title, Type: typ, Project: project, Created: t0, Updated: t0}
}

func TestKnowledgeChipsAndStalePill(t *testing.T) {
	f := &viewtest.Fake{
		NoteList: []knowledge.Summary{noteSum("api/pool.md", "Pool sizing", "decision", "api"), noteSum("web/deploy.md", "Deploy", "runbook", "web")},
		Stale: view.KnowledgeStatusJSON{Notes: 2, Stale: 1, Items: []knowledge.Summary{func() knowledge.Summary {
			s := noteSum("api/pool.md", "Pool sizing", "decision", "api")
			s.Stale, s.StaleWhy = true, "internal/db/pool.go changed"
			return s
		}()}},
	}
	s := load(t, f, view.ScreenKnowledge, view.Params{})
	if strings.Join(s.Tabs, " · ") != "all · decision · runbook · how-to · record · incident · note" || s.Tab != "all" {
		t.Fatalf("chips %v tab %q", s.Tabs, s.Tab)
	}
	if len(s.Rows) != 2 || s.Rows[0].Cells[0] != "Pool sizing" || s.Rows[0].Sub != "decision · api" {
		t.Fatalf("rows %+v", s.Rows)
	}
	if len(s.Rows[0].Pills) != 1 || s.Rows[0].Pills[0].Label != "check" || s.Rows[0].Pills[0].State.Tone != view.ToneWarn {
		t.Fatalf("stale pill %+v", s.Rows[0].Pills)
	}
	if len(s.Rows[1].Pills) != 0 {
		t.Fatalf("fresh note has a pill: %+v", s.Rows[1].Pills)
	}
	if f.Calls("Notes") != 1 || f.Calls("Staleness") != 1 {
		t.Fatalf("calls notes %d staleness %d", f.Calls("Notes"), f.Calls("Staleness"))
	}
	// A chip keeps only its type.
	s = load(t, f, view.ScreenKnowledge, view.Params{Tab: "runbook"})
	if s.Tab != "runbook" || len(s.Rows) != 1 || s.Rows[0].ID != "web/deploy.md" {
		t.Fatalf("runbook chip %q %+v", s.Tab, s.Rows)
	}
	// Actions: confirm only when stale; edit and archive always.
	stale := load(t, f, view.ScreenKnowledge, view.Params{}).Rows
	want := []struct {
		id, key, cmd string
		mode, web    view.Mode
	}{
		{"knowledge.confirm", "c", "cairn knowledge confirm api/pool.md", view.ModeRun, view.ModeConfirm},
		{"knowledge.edit", "e", "cairn knowledge edit api/pool.md", view.ModeHandoff, view.ModeShow},
		{"knowledge.archive", "z", "cairn knowledge archive api/pool.md", view.ModeRun, view.ModeConfirm},
	}
	for _, w := range want {
		a, ok := actionByID(stale[0].Actions, w.id)
		if !ok || a.Key != w.key || a.Command() != w.cmd || a.Mode != w.mode || a.Web != w.web {
			t.Errorf("%s: %+v %v", w.id, a, ok)
		}
	}
	if _, ok := actionByID(stale[1].Actions, "knowledge.confirm"); ok {
		t.Errorf("a fresh note offers confirm: %+v", stale[1].Actions)
	}
	// A query runs find, not the list.
	f.Found = view.KnowledgeJSON{Hits: []knowledge.Hit{{Summary: noteSum("web/deploy.md", "Deploy", "runbook", "web")}}}
	s = load(t, f, view.ScreenKnowledge, view.Params{Query: "deploy"})
	if f.Calls("FindNotes") != 1 || f.Calls("Notes") != 3 || f.Calls("Staleness") != 4 || len(s.Rows) != 1 || s.Rows[0].ID != "web/deploy.md" {
		t.Fatalf("find: calls %d/%d rows %+v", f.Calls("FindNotes"), f.Calls("Notes"), s.Rows)
	}
}

func TestKnowledgeEmptySentence(t *testing.T) {
	f := &viewtest.Fake{Root: "/home/u/knowledge"}
	s := load(t, f, view.ScreenKnowledge, view.Params{})
	if s.Empty != "No notes in /home/u/knowledge. Finished tasks leave records here." || len(s.Rows) != 0 {
		t.Fatalf("empty %q", s.Empty)
	}
	if s.Subtitle != "Plain Markdown notes written when work finishes. Each note points at the code it describes and is flagged when that code changes." {
		t.Fatalf("subtitle %q", s.Subtitle)
	}
	// A search with no hit says nothing matches.
	s = load(t, f, view.ScreenKnowledge, view.Params{Query: "zzz"})
	if s.Empty != "Nothing matches." {
		t.Fatalf("no hit %q", s.Empty)
	}
}

func TestKnowledgeStaleBanner(t *testing.T) {
	n := knowledge.Note{Summary: noteSum("api/pool.md", "Pool sizing", "decision", "api"), Body: "Use 20 connections.\n"}
	n.Stale, n.StaleWhy = true, "internal/db/pool.go changed"
	n.Anchors = []knowledge.AnchorState{{Target: "api:internal/db/pool.go", Lines: []int{10, 30}, State: "changed", Why: "31 lines changed"},
		{Target: "api:go.mod", State: "fresh"}}
	f := &viewtest.Fake{NoteList: []knowledge.Summary{n.Summary}, NoteByRef: map[string]knowledge.Note{"api/pool.md": n}}
	s := load(t, f, view.ScreenKnowledge, view.Params{ID: "api/pool.md"})
	d := s.Detail
	if d == nil || d.Title != "Pool sizing" {
		t.Fatalf("detail %+v", d)
	}
	var banner, anchors, body *view.Section
	for i := range d.Sections {
		sec := &d.Sections[i]
		switch {
		case sec.Banner != nil:
			banner = sec
		case sec.Title == "Anchored to":
			anchors = sec
		case sec.Code:
			body = sec
		}
	}
	if banner == nil || banner.Banner.Tone != view.ToneWarn || strings.Join(banner.Lines, "") != "Check if still true: internal/db/pool.go changed" {
		t.Fatalf("banner %+v", banner)
	}
	if anchors == nil || len(anchors.Lines) != 2 || anchors.Lines[0] != "api:internal/db/pool.go:10-30  changed  31 lines changed" ||
		anchors.Lines[1] != "api:go.mod  fresh" {
		t.Fatalf("anchors %+v", anchors)
	}
	if body == nil || strings.Join(body.Lines, "\n") != "Use 20 connections." {
		t.Fatalf("body %+v", body)
	}
	// A fresh note has no banner.
	n.Stale, n.StaleWhy = false, ""
	f.NoteByRef["api/pool.md"] = n
	s = load(t, f, view.ScreenKnowledge, view.Params{ID: "api/pool.md"})
	for _, sec := range s.Detail.Sections {
		if sec.Banner != nil {
			t.Fatalf("fresh note banner %+v", sec)
		}
	}
	// An unknown note is a problem, not a detail.
	s = load(t, f, view.ScreenKnowledge, view.Params{ID: "nope.md"})
	if s.Detail != nil || len(s.Problems) != 1 || !s.Problems[0].Crit {
		t.Fatalf("unknown note %+v", s.Problems)
	}
}

func TestWithStalenessCarriesCount(t *testing.T) {
	s := view.Screen{ID: view.ScreenKnowledge, Rows: []view.Row{{ID: "a.md"}, {ID: "b.md"}}}
	if s.StaleCount != nil {
		t.Fatal("count before any check")
	}
	got := view.WithStaleness(s, view.KnowledgeStatusJSON{Notes: 2, Stale: 1, Items: []knowledge.Summary{{Ref: "b.md"}}})
	if got.StaleCount == nil || *got.StaleCount != 1 {
		t.Fatalf("stale count %v, want 1", got.StaleCount)
	}
}
