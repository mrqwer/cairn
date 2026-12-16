package cli

import (
	"testing"

	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// A pane whose cwd is above the project root (a "remote" shell in ~) must
// not make every conversation started in ~ belong to that project.
func TestConvPathsSkipsPanesAboveRoot(t *testing.T) {
	p := workspace.Project{ID: "barma", Root: "/h/u/projects/barma", Windows: []workspace.Window{
		{Key: "remote", Panes: []workspace.Pane{{Cwd: "/h/u"}}},
		{Key: "all", Panes: []workspace.Pane{{Cwd: "/h/u/projects"}}},
		{Key: "same", Panes: []workspace.Pane{{Cwd: "/h/u/projects/barma"}}},
		{Key: "elsewhere", Panes: []workspace.Pane{{Cwd: "/h/u/projects/binai-gateway"}}},
	}}
	got := map[string]bool{}
	for _, d := range convPaths(p) {
		got[d] = true
	}
	if got["/h/u"] || got["/h/u/projects"] {
		t.Fatalf("ancestor of the root counted: %v", got)
	}
	if !got["/h/u/projects/barma"] || !got["/h/u/projects/binai-gateway"] {
		t.Fatalf("root or a sibling dir missing: %v", got)
	}
}
