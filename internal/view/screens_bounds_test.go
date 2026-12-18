package view_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/viewtest"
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
	if s = load(t, f, view.ScreenHistory, view.Params{More: 4}); len(s.Rows) != 1000 || s.More {
		t.Fatalf("history all rows %d more %v", len(s.Rows), s.More)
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
	hist := histFixture()
	f := &viewtest.Fake{
		Hist: hist,
		Shown: map[string]view.HistoryShowJSON{"000003": {HistoryEvent: hist.Events[0],
			Files: []view.HistoryFileJSON{{Path: "/h/x.toml", Diff: "+token = " + tok + "\n"}}}},
		DoctorRes:   []view.DoctorResult{{ID: "x", Title: "X", Status: "warn", Evidence: "saw " + tok}},
		SettingList: []view.SettingJSON{{Key: "k", Value: tok}},
	}
	for _, c := range []struct {
		id view.ScreenID
		p  view.Params
	}{
		{view.ScreenHistory, view.Params{ID: "000003"}},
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
