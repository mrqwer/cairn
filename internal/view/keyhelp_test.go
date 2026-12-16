package view_test

import (
	"testing"

	"github.com/mrqwer/cairn/v3/internal/view"
)

func TestRefreshCommandEveryScreen(t *testing.T) {
	for _, id := range view.Screens {
		if view.RefreshCommand(id, "") == "" {
			t.Errorf("%s has no refresh command", id)
		}
	}
	if got := view.RefreshCommand(view.ScreenTasks, view.TabUsage); got != "cairn agent usage --by project" {
		t.Errorf("usage tab: %q", got)
	}
	if got := view.RefreshCommand(view.ScreenTasks, view.TabConversations); got != "cairn agent ls" {
		t.Errorf("conversations tab: %q", got)
	}
	if view.SearchCommand(view.ScreenKnowledge) == "" || view.SearchCommand(view.ScreenWorkspaces) != "" {
		t.Error("search command")
	}
}
