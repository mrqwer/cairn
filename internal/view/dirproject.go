package view

import (
	"path/filepath"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/agents/task"
	"github.com/mrqwer/cairn/v4/internal/fsx"
)

// DirProject is a registered project with the directories it owns: its
// root, its extra dirs and the worktrees of its tasks.
type DirProject struct {
	ID, Root  string
	Worktrees []string
	// Dirs are the project's extra directories (workspace dirs).
	Dirs []string
}

// ProjectDirs are the registered projects of w with the worktrees of their
// tasks (an unreadable task store adds none).
func ProjectDirs(w *Workspace, root fsx.Root) []DirProject {
	var out []DirProject
	idx := map[string]int{}
	for _, p := range w.Projects {
		idx[p.ID] = len(out)
		out = append(out, DirProject{ID: p.ID, Root: p.Root, Dirs: append([]string(nil), p.Dirs...)})
	}
	if ts, _, err := task.Load(root, w.Dirs); err == nil {
		for _, t := range ts {
			i, ok := idx[t.Project]
			if !ok {
				continue
			}
			for _, r := range t.Repos {
				if r.Worktree != "" {
					out[i].Worktrees = append(out[i].Worktrees, r.Worktree)
				}
			}
		}
	}
	return out
}

func containsDir(root, dir string) bool {
	if root == "" {
		return false
	}
	r, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// ProjectOfDir is the project whose root, dir or task worktree contains
// dir; the longest such path wins, and on equal length a root beats
// another project's dir or worktree.
func ProjectOfDir(ps []DirProject, dir string) (DirProject, bool) {
	var best DirProject
	bestScore, found := -1, false
	for _, p := range ps {
		for i, c := range append(append([]string{p.Root}, p.Dirs...), p.Worktrees...) {
			score := 2 * len(filepath.Clean(c))
			if i == 0 {
				score++
			}
			if containsDir(c, dir) && score > bestScore {
				best, bestScore, found = p, score, true
			}
		}
	}
	return best, found
}
