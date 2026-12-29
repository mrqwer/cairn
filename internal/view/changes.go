package view

import (
	"context"
	"fmt"
	"path/filepath"
)

// Changes is GET /ui/changes: the project's root, its extra directories
// that are git work trees, and the worktrees of the root (spec Settled 7).
func (s realSource) Changes(ctx context.Context, projectID string) (ChangesJSON, error) {
	if err := CheckID(projectID); err != nil {
		return ChangesJSON{}, err
	}
	ws, err := LoadWorkspace(s.e)
	if err != nil {
		return ChangesJSON{}, err
	}
	var dirs []string
	found := false
	for _, p := range ws.Projects {
		if p.ID == projectID {
			found = true
			for _, d := range p.Paths() {
				if d != "" && filepath.IsAbs(d) {
					dirs = append(dirs, filepath.Clean(d))
				}
			}
		}
	}
	if !found {
		return ChangesJSON{}, fmt.Errorf("no project %s", Safe(projectID))
	}
	return ChangesIn(ctx, s.e.Root, projectID, dirs)
}
