package view_test

import (
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

func TestConvLabelPrefersNameThenTitle(t *testing.T) {
	c := conv.Conversation{ID: "01X", Tool: "codex", Purpose: "the purpose", Summary: "first\nsecond"}
	cases := []struct {
		c     conv.Conversation
		title string
		want  string
	}{
		{conv.Conversation{Name: "named", Tool: "codex"}, "a title", "named"},
		{c, "a title", "a title"},
		{c, "", "the purpose"},
		{conv.Conversation{Tool: "codex", Summary: "first\nsecond"}, "", "first"},
		{conv.Conversation{Tool: "codex"}, "  ", "codex conversation"},
		{conv.Conversation{}, "", "conversation"},
		// the default name cairn gives a new conversation yields to its title
		{conv.Conversation{ID: "01KABCDEFG3X9ZA0", Tool: "claude", Name: "claude-3x9za0"}, "fix login", "fix login"},
		{conv.Conversation{ID: "01KABCDEFG3X9ZA0", Tool: "claude", Name: "claude-3x9za0"}, "", "claude-3x9za0"},
		{conv.Conversation{ID: "01KABCDEFG3X9ZA0", Tool: "claude", Name: "my-name"}, "fix login", "my-name"},
	}
	for _, tc := range cases {
		if got := view.ConvLabel(tc.c, tc.title); got != tc.want {
			t.Errorf("ConvLabel(%+v, %q) = %q, want %q", tc.c, tc.title, got, tc.want)
		}
	}
}

// The Conversations tab names an unnamed conversation by its title and
// orders by the transcript's time.
func TestConversationsTabUsesTitles(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	d := view.TasksData{
		Convs: []conv.Conversation{
			{ID: "01A", Tool: "claude", LastActivityAt: t0.Add(time.Hour)},
			{ID: "01B", Tool: "claude", LastActivityAt: t0},
		},
		States: map[string]string{"01A": conv.StateStopped, "01B": conv.StateStopped},
		Titles: map[string]index.TitleInfo{"01B": {Title: "fix the login flow", LastActive: t0.Add(2 * time.Hour)}},
	}
	s := load(t, &viewtest.Fake{TasksData: d}, view.ScreenTasks, view.Params{Tab: "conversations"})
	if len(s.Rows) != 2 || s.Rows[0].Cells[0] != "fix the login flow" || s.Rows[1].Cells[0] != "claude conversation 01a" {
		t.Fatalf("rows %+v", s.Rows)
	}
}
