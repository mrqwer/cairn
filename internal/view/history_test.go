package view

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/history"
)

func TestOriginOnlyTUIWebOrTmux(t *testing.T) {
	for v, want := range map[string]string{
		"tui": "tui", "web": "web", "tmux": "tmux", "hook": "", "": "", "cli": "", "TUI": "", "web\n": "", " web": "", "tui,web": "",
	} {
		got := OriginFromEnv(func(k string) string {
			if k != "CAIRN_ORIGIN" {
				t.Fatalf("read %s", k)
			}
			return v
		})
		if got != want {
			t.Errorf("CAIRN_ORIGIN=%q: got %q, want %q", v, got, want)
		}
	}
}

func hev(id, kind, summary string) history.Event {
	return history.Event{ID: id, TS: time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC), Kind: kind, Summary: summary}
}

func TestHistoryJSONUndoneAndLatest(t *testing.T) {
	// Newest first, as Store.List returns them.
	evs := []history.Event{
		hev("000005", history.KindUndo, "undo 000004: edit d"),
		hev("000004", "edit", "edit d"),
		hev("000003", history.KindRestore, "restore 000001: edit a"),
		hev("000002", "edit", "edit b\x1b[31m"),
		hev("000001", "edit", "edit a"),
	}
	evs[3].Origin = "web"
	got := HistoryOf(evs, 0)
	if len(got.Events) != 5 {
		t.Fatalf("events %+v", got.Events)
	}
	for _, e := range got.Events {
		if e.Undone != (e.ID == "000004") {
			t.Errorf("%s undone=%v", e.ID, e.Undone)
		}
		// A bare undo skips undo and restore events and undone ones.
		if e.Latest != (e.ID == "000002") {
			t.Errorf("%s latest=%v", e.ID, e.Latest)
		}
	}
	if s := got.Events[3]; s.Summary != "edit b" || s.Origin != "web" {
		t.Fatalf("summary %q origin %q", s.Summary, s.Origin)
	}
	if id := LatestUndoable(evs); id != "000002" {
		t.Fatalf("latest undoable %q", id)
	}
	// The limit cuts the list, not the undone or latest marks.
	lim := HistoryOf(evs, 1)
	if len(lim.Events) != 1 || lim.Events[0].ID != "000005" {
		t.Fatalf("limit %+v", lim.Events)
	}
	lim = HistoryOf(evs[:0], 3)
	b, _ := json.Marshal(lim)
	if string(b) != `{"events":[]}` {
		t.Fatalf("empty %s", b)
	}
}

func TestHistoryShowJSONRedactsNeverSnapshots(t *testing.T) {
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	e := hev("000007", "agents.hooks.install", "install hooks")
	e.Files = []history.FileChange{{Path: "/home/u/.codex/config.toml",
		Before: []byte("a = 1\n"), After: []byte("a = 1\ntoken = \"" + tok + "\"\n"), BeforeExists: true, AfterExists: true}}
	got := HistoryShowOf(e, true, false)
	if !got.Undone || got.Latest || got.ID != "000007" || len(got.Files) != 1 {
		t.Fatalf("show %+v", got)
	}
	if got.Files[0].Path != "/home/u/.codex/config.toml" || !strings.Contains(got.Files[0].Diff, "+ ") {
		t.Fatalf("file %+v", got.Files[0])
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, bad := range []string{tok, base64.StdEncoding.EncodeToString(e.Files[0].After), `"before"`, `"after"`, `"before_exists"`} {
		if strings.Contains(out, bad) {
			t.Fatalf("output holds %q:\n%s", bad, out)
		}
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "ts", "kind", "summary", "origin", "undone", "latest", "files"} {
		if _, ok := m[k]; !ok {
			t.Errorf("key %s missing: %s", k, out)
		}
	}
}

func TestDamagedStop(t *testing.T) {
	evs := []history.Event{ // newest first
		{ID: "000004", Kind: "undo", Summary: "undo 000003: x"},
		{ID: "000003", Kind: "edit"},
		{ID: "000002", Kind: history.KindDamaged},
		{ID: "000001", Kind: "edit"},
	}
	if LatestUndoable(evs) != "" || DamagedStop(evs) != "000002" {
		t.Fatalf("latest %q stop %q", LatestUndoable(evs), DamagedStop(evs))
	}
	if DamagedStop(evs[2:]) != "000002" || DamagedStop(evs[3:]) != "" || LatestUndoable(evs[3:]) != "000001" {
		t.Fatal("stop without newer events")
	}
}
