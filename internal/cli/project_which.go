package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// whichRunner runs git for project which (a seam for tests).
var whichRunner execx.Runner = execx.OSRunner{}

// whichJSON is project which --json: where a path sits. Every field is
// empty (task null) when no project contains it.
type whichJSON struct {
	Path    string     `json:"path"`
	Project string     `json:"project"`
	Root    string     `json:"root"`
	Rel     string     `json:"rel"`
	Branch  string     `json:"branch"`
	Task    *whichTask `json:"task"`
}

type whichTask struct {
	ID     string `json:"id"`
	Slug   string `json:"slug"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Branch string `json:"branch"`
}

// resolvePath is p absolute with symlinks resolved; a part that does not
// exist yet is kept as written below its nearest existing parent.
func resolvePath(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for cur := p; ; cur = filepath.Dir(cur) {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{real}, rest...)...)
		}
		if filepath.Dir(cur) == cur {
			return p
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
	}
}

func within(root, p string) (string, bool) {
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// whichOf finds the project, checkout and task that contain path.
func whichOf(path string) (whichJSON, error) {
	w := whichJSON{Path: resolvePath(path)}
	ws, err := loadWorkspace()
	if err != nil {
		return w, err
	}
	active := map[string]bool{}
	for _, p := range ws.Projects {
		active[p.ID] = p.Status == workspace.StatusActive
	}
	var ps []knowledge.Project
	for _, p := range view.KnowledgeProjects(ws, wsRoot) {
		if !active[p.ID] {
			continue // spec §5.2: active projects only
		}
		p.Root = resolvePath(p.Root)
		for j := range p.Worktrees {
			p.Worktrees[j] = resolvePath(p.Worktrees[j])
		}
		for j := range p.Dirs {
			p.Dirs[j] = resolvePath(p.Dirs[j])
		}
		ps = append(ps, p)
	}
	p, ok := knowledge.ProjectOfDir(ps, w.Path)
	if !ok {
		return w, nil
	}
	w.Project = p.ID
	for _, c := range append(append([]string{p.Root}, p.Dirs...), p.Worktrees...) {
		if rel, ok := within(c, w.Path); ok && len(c) > len(w.Root) {
			w.Root, w.Rel = c, rel
		}
	}
	if br, err := (task.Git{R: whichRunner, Dir: w.Root}).CurrentBranch(); err == nil {
		w.Branch = br
	}
	ts, _, err := task.Load(wsRoot, ws.Dirs)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return w, err
	}
	for _, t := range ts {
		if t.Project != p.ID || (t.Status != task.StatusOpen && t.Status != task.StatusReview) {
			continue
		}
		// Every repo of the task: a path in its second worktree is the task too.
		for _, r := range t.Repos {
			hit := false
			if r.Worktree != "" {
				hit = resolvePath(r.Worktree) == w.Root
			} else {
				hit = resolvePath(r.Repo) == w.Root && w.Branch != "" && r.Branch == w.Branch
			}
			if hit {
				w.Task = &whichTask{ID: t.ID, Slug: t.Slug, Title: ui.SafeLine(t.Title), Status: t.Status, Branch: r.Branch}
				return w, nil
			}
		}
	}
	return w, nil
}

func newProjectWhichCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "which [path]",
		Short: "Show the project, task and branch that contain a path (default: the current directory)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := ""
			if len(args) == 1 {
				path = args[0]
			}
			if path == "" || !filepath.IsAbs(path) {
				wd, err := os.Getwd()
				if err != nil {
					return err
				}
				path = filepath.Join(wd, path)
			}
			w, err := whichOf(path)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, w)
			}
			if w.Project == "" {
				_, _ = fmt.Fprintf(out, "no project contains %s\n", ui.SafeLine(w.Path))
				return nil
			}
			parts := []string{w.Project}
			if w.Task != nil {
				parts = append(parts, w.Task.Slug)
			}
			if w.Branch != "" {
				parts = append(parts, ui.SafeLine(w.Branch))
			}
			_, _ = fmt.Fprintln(out, strings.Join(parts, " · "))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}
