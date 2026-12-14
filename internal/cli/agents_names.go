package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/workspace"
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

// importNames names the unnamed conversations found in the registry at
// path (a name set in cairn is never replaced) and records it as one
// history event; on a dry run nothing is written. It returns the names
// given by conversation id.
func (e *agentsEnv) importNames(path string, dryRun bool) (map[string]string, error) {
	names, err := legacyNames(path)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	cs, err := e.store.List(conv.Filter{Archived: true})
	if err != nil {
		return nil, err
	}
	named := map[string]string{}
	var edits []fileEdit
	for _, c := range cs {
		name, ok := names[[2]string{c.Tool, c.NativeID}]
		if !ok || c.Name != "" {
			continue
		}
		named[c.ID] = name
		if dryRun {
			continue
		}
		ed, err := e.curatedEdit(c.ID, func(cu *conv.Curated) { cu.Name = name })
		if err != nil {
			return nil, err
		}
		edits = append(edits, ed)
	}
	if len(edits) > 0 {
		if err := commitEdits(e.dirs, "agents.import-names", fmt.Sprintf("name %d conversations from %s", len(edits), path), edits); err != nil {
			return nil, err
		}
	}
	return named, nil
}

// convPaths are the directories that make a conversation's cwd belong to
// p: its root, its dirs and the cwds of its panes.
func convPaths(p workspace.Project) []string {
	out := p.Paths()
	for _, w := range p.Windows {
		for _, pn := range w.Panes {
			if pn.Cwd != "" {
				out = append(out, pn.Cwd)
			}
		}
	}
	return out
}

// assignProjects re-derives the project of every conversation from its
// cwd (the deepest root, dir or pane cwd wins). Without all, only
// conversations without a project get one; with all, a derived project
// replaces another. A task's conversation and a cwd no project holds keep
// theirs. It returns the new projects by conversation id.
func (e *agentsEnv) assignProjects(ws *wsState, all, dryRun bool) (map[string]string, error) {
	moved := map[string]string{}
	err := e.store.Txn(func(cs []conv.Conversation) ([]conv.Conversation, error) {
		var out []conv.Conversation
		for _, c := range cs {
			if c.Cwd == "" || c.Task != "" || (c.Project != "" && !all) {
				continue
			}
			p, ok := projectOfDirIn(ws, c.Cwd, convPaths)
			if !ok || p.ID == c.Project {
				continue
			}
			moved[c.ID] = p.ID
			c.Project = p.ID
			out = append(out, c)
		}
		if dryRun {
			return nil, nil
		}
		return out, nil
	})
	return moved, err
}
