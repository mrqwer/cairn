package view_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/viewtest"
)

func triageFake() *viewtest.Fake {
	f := homeFake()
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	f.TasksData.Convs = append(f.TasksData.Convs,
		conv.Conversation{ID: "01LOOSE", Name: "loose", Tool: "agy", LastActivityAt: at.Add(-2 * time.Hour), Tags: []string{conv.MarkOpen}},
		conv.Conversation{ID: "01KEEP", Name: "keep", Tool: "codex", Project: "api", LastActivityAt: at.Add(-5 * time.Hour), Tags: []string{conv.MarkImportant}},
	)
	f.TasksData.States["01LOOSE"], f.TasksData.States["01KEEP"] = "stopped", "stopped"
	return f
}

func triageIDs(t *testing.T, f *viewtest.Fake, p view.Params) []string {
	t.Helper()
	s, err := view.Load(context.Background(), f, view.ScreenTriage, p)
	if err != nil || s.Triage == nil {
		t.Fatalf("load: %v %+v", err, s)
	}
	var ids []string
	for _, r := range s.Rows {
		ids = append(ids, r.ID)
	}
	return ids
}

// The triage view lists every conversation newest first; its tabs are
// the quick filters (the current project's when one is known).
func TestTriageTabs(t *testing.T) {
	f := triageFake()
	for _, c := range []struct {
		p    view.Params
		want []string
	}{
		{view.Params{}, []string{"01NEW", "01WAIT", "01LOOSE", "01OLD", "01KEEP"}},
		{view.Params{Tab: view.Unassigned}, []string{"01LOOSE"}},
		{view.Params{Tab: view.TabOpen}, []string{"01LOOSE"}},
		{view.Params{Tab: view.TabImportant}, []string{"01KEEP"}},
		{view.Params{Tab: view.TabArchived}, []string{"01ARCH"}},
		{view.Params{Tab: view.TabProjectPrefix + "api", ID: "api"}, []string{"01NEW", "01WAIT", "01OLD", "01KEEP"}},
	} {
		if got := triageIDs(t, f, c.p); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: %v, want %v", c.p, got, c.want)
		}
	}
	s, _ := view.Load(context.Background(), f, view.ScreenTriage, view.Params{ID: "api"})
	if !slices.Contains(s.Tabs, "project api") || s.Triage.Projects[0] != "api" {
		t.Errorf("tabs %v projects %v", s.Tabs, s.Triage.Projects)
	}
	for _, r := range s.Rows {
		if r.ID == "01KEEP" && r.Cells[0] != conv.GlyphImportant || r.ID == "01LOOSE" && r.Cells[3] != "—" {
			t.Errorf("row %+v", r)
		}
	}
}

// Triage actions act on all targets; a mark every target has is
// cleared; archive and unarchive follow the targets' state.
func TestTriageActions(t *testing.T) {
	a := view.HomeConv{ID: "01A", Important: true}
	b := view.HomeConv{ID: "01B", Important: true, Open: true, Archived: true}
	by := map[string]view.Action{}
	for _, x := range view.TriageActions(a, []view.HomeConv{a, b}) {
		if !view.KeyAllowed(x.Key, x.ID) || x.Key != "" && !strings.Contains(view.MapKeys, x.Key) {
			t.Errorf("action %s key %q not in the shared map", x.ID, x.Key)
		}
		by[x.Key] = x
	}
	if got := strings.Join(by["*"].Argv, " "); got != "agent mark 01A 01B -important" {
		t.Errorf("* %q", got)
	}
	if got := strings.Join(by["o"].Argv, " "); got != "agent mark 01A 01B open" {
		t.Errorf("o %q", got)
	}
	if got := strings.Join(view.MoveTo(by["m"], "").Argv, " "); got != "agent move 01A 01B --project=none" {
		t.Errorf("m %q", got)
	}
	if strings.Join(by["d"].Argv, " ") != "agent archive 01A" || strings.Join(by["u"].Argv, " ") != "agent unarchive 01B" {
		t.Errorf("archive/unarchive %+v %+v", by["d"], by["u"])
	}
	if _, ok := view.GoAction(view.TriageActions(a, []view.HomeConv{a})); !ok {
		t.Error("no Enter action")
	}
}

// On home, conversations marked open or important come right after the
// waiting and working ones, before the most recent.
func TestHomeMarkedFirst(t *testing.T) {
	s, err := view.Load(context.Background(), triageFake(), view.ScreenHome, view.Params{})
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, c := range s.Home.Projects[0].Convs {
		labels = append(labels, c.Label)
	}
	if want := []string{"prod", "keep", "fix salary", "old"}; !reflect.DeepEqual(labels, want) {
		t.Errorf("order %q, want %q", labels, want)
	}
}
