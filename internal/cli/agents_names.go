package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// legacyNames reads the old session registry (~/.local/share/ai-sessions.tsv):
// tab-separated name, tool, cwd, native id, unix time, tmux pane. It
// returns the usable names by tool and native id (a later row wins); a
// missing file is no names.
func legacyNames(path string) (map[[2]string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	out := map[[2]string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Split(sc.Text(), "\t")
		if len(fs) < 4 {
			continue
		}
		name := strings.TrimSpace(fs[0])
		if checkConvName(name, false) != nil || fs[1] == "" || fs[3] == "" {
			continue
		}
		out[[2]string{fs[1], fs[3]}] = name
	}
	return out, sc.Err()
}

// importCurated is the part of an import that changes existing records,
// as one recorded event (undo restores names and projects): it names the
// unnamed conversations found in the registry at path (a name set in
// cairn, or an imported one the owner cleared, is never replaced) and,
// with ws, re-derives projects from the cwd (see reassignable; without
// all only for conversations without a project). tool limits both to one
// tool. A dry run writes nothing and also matches created, the records
// the import would add. It returns the names and the project moves by
// conversation id.
func (e *agentsEnv) importCurated(path, tool string, ws *wsState, all, dryRun bool, created []conv.Conversation) (map[string]string, map[string]index.ProjectMove, error) {
	names, err := legacyNames(path)
	if err != nil {
		return nil, nil, err
	}
	cs, err := e.store.List(conv.Filter{Archived: true, Tool: tool})
	if err != nil {
		return nil, nil, err
	}
	if dryRun {
		cs = append(cs, created...)
	}
	named, moved := map[string]string{}, map[string]index.ProjectMove{}
	for _, c := range cs {
		if name, ok := names[[2]string{c.Tool, c.NativeID}]; ok && c.Name == "" && !e.nameImported(c.ID) {
			named[c.ID] = name
		}
		if ws != nil && reassignable(ws, c, all) {
			if p, ok := projectOfDirIn(ws, c.Cwd, convPaths); ok && p.ID != c.Project {
				moved[c.ID] = index.ProjectMove{From: c.Project, To: p.ID}
			}
		}
	}
	if dryRun || len(named)+len(moved) == 0 {
		return named, moved, nil
	}
	ids := make([]string, 0, len(named)+len(moved))
	for _, c := range cs {
		if _, ok := named[c.ID]; ok {
			ids = append(ids, c.ID)
		} else if _, ok := moved[c.ID]; ok {
			ids = append(ids, c.ID)
		}
	}
	var edits []fileEdit
	release, err := e.lockEdit() // from the overlays' read to their write
	if err != nil {
		return nil, nil, err
	}
	defer release()
	for _, id := range ids {
		mv, move := moved[id]
		if move {
			if err := e.pinProject(id, mv.From); err != nil {
				return nil, nil, err
			}
		}
		ed, err := e.curatedEdit(id, func(cu *conv.Curated) {
			if name, ok := named[id]; ok {
				cu.Name, cu.NameImported = name, true
			}
			if move {
				to := mv.To
				cu.Project = &to
			}
		})
		if err != nil {
			return nil, nil, err
		}
		edits = append(edits, ed)
	}
	summary := fmt.Sprintf("import: name %d conversations from %s, move %d to a project", len(named), path, len(moved))
	return named, moved, commitEdits(e.dirs, "agents.import", summary, edits)
}

// nameImported reports whether conversation id was named from the old
// registry before.
func (e *agentsEnv) nameImported(id string) bool {
	b, ok, err := e.store.ReadCurated(id)
	var cu conv.Curated
	return err == nil && ok && cu.Decode(b) == nil && cu.NameImported
}

// pinProject writes the record's project (from) into the overlay of id
// when the overlay holds none. It changes nothing visible; it makes the
// overlay's state before a recorded project change name the old project,
// so undo restores it even after a later record update copied the new one
// into the record.
func (e *agentsEnv) pinProject(id, from string) error {
	return e.store.UpdateCurated(id, func(cu *conv.Curated) bool {
		if cu.Project != nil {
			return false
		}
		cu.Project = &from
		return true
	})
}

// convPaths are the directories that make a conversation's cwd belong to
// p: its root, its dirs and the cwds of its panes.
func convPaths(p workspace.Project) []string {
	out := p.Paths()
	for _, w := range p.Windows {
		for _, pn := range w.Panes {
			// A pane opened above the project (a "remote" shell in ~) says
			// nothing about which project a conversation started there
			// belongs to: only cwds that are not ancestors of the root count.
			if pn.Cwd != "" && !isAncestorOrSelf(pn.Cwd, p.Root) {
				out = append(out, pn.Cwd)
			}
		}
	}
	return out
}

// isAncestorOrSelf reports whether dir is path or one of its parents.
func isAncestorOrSelf(dir, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// reassignable reports whether an import may re-derive the project of c
// from its cwd: not a task's conversation, not one whose project was
// chosen explicitly, not one bound to a pane (resume goes to the pane's
// project), not one whose tool runs or waits for a slot; without all,
// only one without a project.
func reassignable(ws *wsState, c conv.Conversation, all bool) bool {
	if c.Cwd == "" || c.Task != "" || c.ProjectManual || (c.Project != "" && !all) {
		return false
	}
	if c.State == conv.StateQueued || view.LiveState(view.StateOf(c)) {
		return false
	}
	_, _, bound := view.BindingOf(ws, c.ID)
	return !bound
}
