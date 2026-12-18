package view_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents"
	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

func TestConvCtxCells(t *testing.T) {
	for _, c := range []struct {
		x            view.ConvCtx
		cell, cmp, l string
		tone         view.Tone
	}{
		{view.ConvCtx{}, "", "", "", view.ToneIdle},
		{view.ConvCtx{Compactions: 1}, "", "⟲1", "⟲1", view.ToneIdle},
		{view.ConvCtx{Pct: 79, Tokens: 79, Window: 100}, "79%", "", "ctx 79%", view.ToneIdle},
		{view.ConvCtx{Pct: 80, Tokens: 80, Window: 100, Compactions: 2}, "80%", "⟲2", "ctx 80% ⟲2", view.ToneWarn},
		{view.ConvCtx{Pct: 95, Tokens: 95, Window: 100}, "95%", "", "ctx 95%", view.ToneCrit},
	} {
		if c.x.CtxCell() != c.cell || c.x.CompactCell() != c.cmp || view.CtxLine(c.x) != c.l || c.x.Tone() != c.tone {
			t.Errorf("%+v: %q %q %q %v", c.x, c.x.CtxCell(), c.x.CompactCell(), view.CtxLine(c.x), c.x.Tone())
		}
	}
}

// The triage view (Conversations) shows CTX and ⟲; a CTX from 80 % is a
// coloured pill; an observed state has the lighter glyph.
func TestTriageCtxColumns(t *testing.T) {
	f := triageFake()
	f.TasksData.Ctx = map[string]view.ConvCtx{"01NEW": {Pct: 91, Tokens: 182000, Window: 200000, Compactions: 3}}
	f.TasksData.States["01LOOSE"] = conv.StateWorking
	f.TasksData.Observed = map[string]bool{"01LOOSE": true}
	s, err := view.Load(context.Background(), f, view.ScreenTriage, view.Params{})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Columns[5:7]; got[0] != "CTX" || got[1] != "⟲" {
		t.Fatalf("columns %v", s.Columns)
	}
	for _, r := range s.Rows {
		switch r.ID {
		case "01NEW":
			if r.Cells[5] != "91%" || r.Cells[6] != "⟲3" || len(r.Pills) != 1 || r.Pills[0].Label != "91%" || r.Pills[0].State.Tone != view.ToneWarn {
				t.Errorf("ctx row %+v", r)
			}
		case "01LOOSE":
			if r.Glyph != "◔" || r.State.Tone != view.ToneIdle || r.Cells[5] != "" {
				t.Errorf("observed row %+v", r)
			}
		}
	}
}

// ConvCtxs reads a transcript through the adapter's model windows;
// ObservedStates matches a hand-started process (a fake scan).
func TestConvCtxsAndObserved(t *testing.T) {
	home := t.TempDir()
	dirs := xdg.Dirs{Home: home, Config: filepath.Join(home, ".config", "cairn"), State: filepath.Join(home, ".local", "state", "cairn"), Cache: filepath.Join(home, ".cache", "cairn")}
	e := view.Env{Dirs: dirs, Root: fsx.Root{Dir: "/"}}
	p := filepath.Join(home, ".claude", "projects", "-w", "n1.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","timestamp":"2026-12-01T10:00:05Z","message":{"id":"m1","model":"claude-opus-4-5","usage":{"input_tokens":10,"cache_read_input_tokens":169990,"cache_creation_input_tokens":0}}}` + "\n"
	if err := os.WriteFile(p, []byte(`{"type":"user","message":{"role":"user","content":"hi"}}`+"\n"+line), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := []conv.Conversation{{ID: "01A", Tool: "claude", NativeID: "n1", Cwd: "/w", TranscriptRef: p}}
	titles := view.ConvTitles(e, cs)
	x := view.ConvCtxs(e, cs, titles)["01A"]
	if x.Pct != 85 || x.Window != 200000 || x.Model != "claude-opus-4-5" || x.Path != p {
		t.Fatalf("ctx %+v", x)
	}

	old := view.ScanProcs
	t.Cleanup(func() { view.ScanProcs = old })
	view.ScanProcs = func(context.Context, []adapter.Adapter) []agents.ToolProc {
		return []agents.ToolProc{{PID: 9, Tool: "claude", Args: []string{"--resume", "n1"}}}
	}
	now := titles["01A"].LastActive.Add(10 * time.Second)
	got := view.ObservedStates(context.Background(), e, cs, map[string]string{"01A": conv.StateStopped}, titles, now)
	if got["01A"] != conv.StateWorking {
		t.Fatalf("observed %v", got)
	}
	// A conversation cairn tracks (a live state) is never observed.
	if got = view.ObservedStates(context.Background(), e, cs, map[string]string{"01A": conv.StateIdle}, titles, now); len(got) != 0 {
		t.Fatalf("tracked observed %v", got)
	}
}

// An observed state is never answerable, even in a bound pane.
func TestObservedNotAnswerable(t *testing.T) {
	c := view.HomeConv{ID: "01A", State: conv.StateIdle, Bound: true}
	if len(view.AnswerActions(c)) == 0 {
		t.Fatal("bound idle has no reply")
	}
	c.Observed = true
	if a := view.AnswerActions(c); len(a) != 0 {
		t.Fatalf("observed: %+v", a)
	}
}

// A conversation the tool continued under a new id counts the
// compactions of its earlier transcripts too (PriorNativeIDs), a copied
// boundary once.
func TestConvCtxsPriorTranscripts(t *testing.T) {
	home := t.TempDir()
	dirs := xdg.Dirs{Home: home, Config: filepath.Join(home, ".config", "cairn"), State: filepath.Join(home, ".local", "state", "cairn"), Cache: filepath.Join(home, ".cache", "cairn")}
	e := view.Env{Dirs: dirs, Root: fsx.Root{Dir: "/"}}
	dir := filepath.Join(home, ".claude", "projects", "-w")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	bound := func(id string) string {
		return `{"type":"system","subtype":"compact_boundary","uuid":"` + id + `","timestamp":"2026-12-01T11:00:00Z"}` + "\n"
	}
	asst := `{"type":"assistant","timestamp":"2026-12-01T12:00:05Z","message":{"id":"m1","model":"claude-opus-5-5","usage":{"input_tokens":10,"cache_read_input_tokens":99990,"cache_creation_input_tokens":0}}}` + "\n"
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("old.jsonl", bound("b1")+asst+bound("b2")+asst+bound("b3")+asst)
	write("new.jsonl", bound("b3")+asst+bound("b4")+asst)
	cs := []conv.Conversation{{ID: "01A", Tool: "claude", NativeID: "new", PriorNativeIDs: []string{"old"}, Cwd: "/w"}}
	x := view.ConvCtxs(e, cs, view.ConvTitles(e, cs))["01A"]
	if x.Compactions != 4 || x.Pct != 10 || x.Window != 1000000 {
		t.Fatalf("ctx %+v", x)
	}
}
