package view_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/viewtest"
)

func TestSettingsLayerTagAndHint(t *testing.T) {
	f := &viewtest.Fake{SettingList: []view.SettingJSON{
		{Key: "tasks.worktree_root", Value: "~/wt", Layer: "user", File: "/h/.config/cairn/cairn.toml", Changed: true},
		{Key: "tasks.branch_prefix", Value: "task", Layer: "defaults", File: "embedded"},
	}}
	s := load(t, f, view.ScreenSettings, view.Params{})
	if s.Subtitle != "Every location has a default and can be changed. Nothing is hardcoded." || len(s.Actions) != 0 {
		t.Fatalf("screen %+v", s)
	}
	if len(s.Rows) != 2 {
		t.Fatalf("rows %+v", s.Rows)
	}
	r := s.Rows[0]
	if strings.Join(r.Cells, "|") != "tasks.worktree_root|~/wt|changed|/h/.config/cairn/cairn.toml" || len(r.Actions) != 0 {
		t.Fatalf("row %+v", r)
	}
	if len(r.Pills) != 1 || r.Pills[0].Label != "changed" {
		t.Fatalf("tag %+v", r.Pills)
	}
	if r.Sub != "Where tasks that ask for a worktree get one." {
		t.Fatalf("hint %q", r.Sub)
	}
	if s.Rows[1].Cells[2] != "default" || s.Rows[1].Pills[0].Label != "default" || s.Rows[1].Sub != "" {
		t.Fatalf("default row %+v", s.Rows[1])
	}
	hints := map[string]string{
		"tasks.worktree_root": "Where tasks that ask for a worktree get one.",
		"tasks.branch_prefix": "",
		"tmux.socket":         "",
		"nope":                "",
	}
	for k, want := range hints {
		if got := view.Hint(k); got != want {
			t.Errorf("Hint(%s) = %q want %q", k, got, want)
		}
	}
}
