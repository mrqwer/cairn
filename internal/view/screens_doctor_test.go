package view_test

import (
	"testing"

	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

func TestDoctorVerdictWord(t *testing.T) {
	cases := []struct {
		statuses []string
		want     view.Pill
	}{
		{[]string{"ok", "skip"}, view.Pill{Label: "all ok", State: view.State{Word: "all ok", Tone: view.ToneOK}}},
		{[]string{"ok", "warn"}, view.Pill{Label: "needs attention", State: view.State{Word: "needs attention", Tone: view.ToneWarn}}},
		{[]string{"ok", "?"}, view.Pill{Label: "needs attention", State: view.State{Word: "needs attention", Tone: view.ToneWarn}}},
		{[]string{"warn", "CRIT"}, view.Pill{Label: "broken", State: view.State{Word: "broken", Tone: view.ToneCrit}}},
	}
	for i, c := range cases {
		var rs []view.DoctorResult
		for _, st := range c.statuses {
			rs = append(rs, view.DoctorResult{ID: "workspace.x", Title: "X", Status: st, Fix: "cairn sync"})
		}
		s := load(t, &viewtest.Fake{DoctorRes: rs}, view.ScreenDoctor, view.Params{Fetch: true})
		if s.Header == nil || *s.Header != c.want {
			t.Errorf("case %d: header %+v", i, s.Header)
		}
		if len(s.Rows) != len(rs) || s.Rows[0].Sub != "fix: cairn sync" {
			t.Errorf("case %d: rows %+v", i, s.Rows)
		}
	}
	tones := map[string]view.Tone{"ok": view.ToneOK, "warn": view.ToneWarn, "CRIT": view.ToneCrit, "?": view.ToneWarn, "skip": view.ToneIdle}
	for w, tone := range tones {
		if got := view.DoctorTone(w); got != tone {
			t.Errorf("%s: %s want %s", w, got, tone)
		}
	}
}

func TestDoctorNotRunWithoutFetch(t *testing.T) {
	f := &viewtest.Fake{DoctorRes: []view.DoctorResult{{ID: "workspace.tmux", Title: "tmux", Status: "ok"}}}
	s := load(t, f, view.ScreenDoctor, view.Params{})
	if f.Calls("Doctor") != 0 || len(s.Rows) != 0 || s.Header != nil || !s.LoadedAt.IsZero() {
		t.Fatalf("doctor ran without fetch: calls %d screen %+v", f.Calls("Doctor"), s)
	}
	if s.Empty != "Doctor has not run in this session. Run it: cairn doctor" {
		t.Fatalf("empty %q", s.Empty)
	}
	s = load(t, f, view.ScreenDoctor, view.Params{Fetch: true})
	if f.Calls("Doctor") != 1 || len(s.Rows) != 1 || s.LoadedAt.IsZero() {
		t.Fatalf("doctor with fetch: calls %d screen %+v", f.Calls("Doctor"), s)
	}
	if s.Subtitle != "Read-only health check. It never changes anything; each warning names the command that fixes it." {
		t.Fatalf("subtitle %q", s.Subtitle)
	}
}

func TestDoctorJumpTable(t *testing.T) {
	cases := map[string]view.ScreenID{
		"workspace.tmux": view.ScreenWorkspaces, "agents.config": view.ScreenTasks, "knowledge.stale": view.ScreenKnowledge,
		"confighub.hub": view.ScreenConfig, "host.policy.applied": view.ScreenHost, "sleep.swap.present": view.ScreenHost,
		"nvidia.units": view.ScreenHost, "gpu.nvidia.units": view.ScreenHost,
	}
	for id, want := range cases {
		if got, ok := view.DoctorJump(id); !ok || got != want {
			t.Errorf("%s: %s %v want %s", id, got, ok, want)
		}
	}
	for _, id := range []string{"x", "workspace", "tasks.x", ""} {
		if got, ok := view.DoctorJump(id); ok {
			t.Errorf("%s jumps to %s", id, got)
		}
	}
}
