package view_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

func TestBoundedLists(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var hist view.HistoryJSON
	for i := 1000; i > 0; i-- {
		hist.Events = append(hist.Events, view.HistoryEvent{ID: fmt.Sprintf("%06d", i), TS: t0, Kind: "project edit", Summary: "edit"})
	}
	f := &viewtest.Fake{Hist: hist}
	s := load(t, f, view.ScreenHistory, view.Params{})
	if len(s.Rows) != 200 || !s.More {
		t.Fatalf("history rows %d more %v", len(s.Rows), s.More)
	}
	if f.Calls("Regrants") != 1 {
		t.Fatalf("regrants calls %d", f.Calls("Regrants"))
	}
	if s = load(t, f, view.ScreenHistory, view.Params{More: 4}); len(s.Rows) != 1000 || s.More {
		t.Fatalf("history all rows %d more %v", len(s.Rows), s.More)
	}

	var notes []knowledge.Summary
	for i := range 2001 {
		notes = append(notes, noteSum(fmt.Sprintf("n%04d.md", i), "Note", "note", "api"))
	}
	f = &viewtest.Fake{NoteList: notes}
	s = load(t, f, view.ScreenKnowledge, view.Params{})
	if len(s.Rows) != 500 || !s.More {
		t.Fatalf("notes rows %d more %v", len(s.Rows), s.More)
	}
	if s = load(t, f, view.ScreenKnowledge, view.Params{More: 1}); len(s.Rows) != 1000 || !s.More {
		t.Fatalf("notes page 2 rows %d more %v", len(s.Rows), s.More)
	}
	if s = load(t, f, view.ScreenKnowledge, view.Params{More: 4}); len(s.Rows) != 2001 || s.More {
		t.Fatalf("notes all rows %d more %v", len(s.Rows), s.More)
	}
}

// screenStrings is every string reachable from v.
func screenStrings(v reflect.Value, out *[]string) {
	switch v.Kind() {
	case reflect.String:
		*out = append(*out, v.String())
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			screenStrings(v.Elem(), out)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			screenStrings(v.Index(i), out)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				screenStrings(v.Field(i), out)
			}
		}
	}
}

func TestFreeTextRedactedInScreens(t *testing.T) {
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	n := knowledge.Note{Summary: noteSum("api/pool.md", "Pool", "note", "api"), Body: "token " + tok + "\n"}
	n.Stale, n.StaleWhy = true, "why "+tok
	h := hubFixture()
	h.Report.Items[0].Renderings[0].Diff = "+ key = \"" + tok + "\"\n"
	h.Report.Items[0].Renderings[0].Fix = "cairn config trust mcp.srv " + tok
	hist := histFixture()
	f := &viewtest.Fake{
		NoteList:  []knowledge.Summary{n.Summary},
		NoteByRef: map[string]knowledge.Note{"api/pool.md": n},
		HubData:   h,
		Hist:      hist,
		Shown: map[string]view.HistoryShowJSON{"000003": {HistoryEvent: hist.Events[0],
			Files: []view.HistoryFileJSON{{Path: "/h/x.toml", Diff: "+token = " + tok + "\n"}}}},
		Host:        view.HostPlanJSON{Root: []view.HostActionJSON{{Kind: "WriteFile", Path: "/etc/x", Content: "k=" + tok + "\n", Pending: true}}},
		DoctorRes:   []view.DoctorResult{{ID: "x", Title: "X", Status: "warn", Evidence: "saw " + tok}},
		SettingList: []view.SettingJSON{{Key: "k", Value: tok}},
	}
	for _, c := range []struct {
		id view.ScreenID
		p  view.Params
	}{
		{view.ScreenKnowledge, view.Params{ID: "api/pool.md"}},
		{view.ScreenConfig, view.Params{ID: "mcp.srv"}},
		{view.ScreenHistory, view.Params{ID: "000003"}},
		{view.ScreenHost, view.Params{Fetch: true}},
		{view.ScreenDoctor, view.Params{Fetch: true}},
		{view.ScreenSettings, view.Params{}},
	} {
		s := load(t, f, c.id, c.p)
		var all []string
		screenStrings(reflect.ValueOf(s), &all)
		joined := strings.Join(all, "\n")
		if strings.Contains(joined, tok) {
			t.Errorf("%s shows the token", c.id)
		}
		if !strings.Contains(joined, index.Mask) {
			t.Errorf("%s: no redaction mark found", c.id)
		}
	}
}
