package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/board"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// kindProjectRename is the history kind of cairn project rename: the old
// file removed, the new one written, and the conversations moved.
const kindProjectRename = "project.rename"

// newProjectRenameCmd is "cairn project rename <id> <new>" (spec v3 §3.4):
// the project file (id, and the session when it is the id), the live tmux
// session (name and cairn markers) and the conversations of the project,
// in one history event.
func newProjectRenameCmd() *cobra.Command {
	var revs []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "rename <id> <new-id>",
		Short:   "Rename a project: its config, its tmux session and its conversations (undoable)",
		Example: "  cairn project rename api backend",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, to := args[0], args[1]
			if err := checkID(from); err != nil {
				return err
			}
			if err := checkID(to); err != nil {
				return err
			}
			if from == to {
				return fmt.Errorf("project %s is already called %s", from, to)
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			// The lock order of every writer: conversations, then apply.
			release, err := e.lockEdit()
			if err != nil {
				return err
			}
			defer release()
			unlock, err := lockApply(cmd)
			if err != nil {
				return err
			}
			defer unlock()
			if err := checkProjectRev(from, revs); err != nil {
				return err
			}
			o := &projectOut{cmd: cmd, json: asJSON, id: to}
			if err := renameProject(cmd, e, o, from, to); err != nil {
				return err
			}
			return o.flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	addExpectRev(cmd, &revs)
	return cmd
}

func renameProject(cmd *cobra.Command, e *agentsEnv, o *projectOut, from, to string) error {
	dirs := e.dirs
	_, oldPath, data, err := readProjectFile(from, true)
	if err != nil {
		return err
	}
	newPath := projectFile(dirs, to)
	if _, err := wsRoot.Lstat(newPath); err == nil {
		return fmt.Errorf("project %s exists already (%s)", to, newPath)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	raw, err := workspace.Decode(data)
	if err != nil {
		return fmt.Errorf("%s is invalid (%v); fix it with: cairn project edit %s", oldPath, err, from)
	}
	ts, _, err := task.Load(wsRoot, dirs)
	if err != nil {
		return err
	}
	var tasks []string
	for _, t := range ts {
		if t.Project == from {
			tasks = append(tasks, t.Slug)
		}
	}
	if len(tasks) > 0 {
		return fmt.Errorf("project %s has tasks (%s), whose worktrees and branches carry its id; finish them (cairn task finish) before renaming it",
			from, strings.Join(tasks, ", "))
	}
	// The session follows the id unless the file names another one.
	want := raw
	want.ID = to
	text := setTopKey(data, "id", "id = "+strconv.Quote(to))
	oldSession := raw.Session
	if oldSession == "" {
		oldSession = from
	}
	newSession := oldSession
	if raw.Session == "" || raw.Session == from {
		newSession, want.Session = to, ""
		text = setTopKey(text, "session", "")
	}
	after, ok := accept(string(text), want)
	if !ok {
		if after, err = workspace.Marshal(want); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s was rewritten; its comments and formatting were not kept (the previous text is in cairn history)\n", newPath)
	}
	if probs := checkProjectData(to, after, dirs.Home); len(probs) > 0 {
		return fmt.Errorf("%s would be invalid: %s", newPath, strings.Join(probs, "; "))
	}
	// A session of that name that is not this project's stops the rename
	// before anything is written.
	r, _, sess, live := liveProject(cmd, from)
	if live && newSession != sess.Name {
		for _, s := range r.snap.Sessions {
			if s.Name == newSession && s.ID != sess.ID {
				return fmt.Errorf("a tmux session named %q exists already; rename or close it first", newSession)
			}
		}
	}
	edits := []fileEdit{
		{path: oldPath, before: data, beforeExists: true, perm: 0o644},
		{path: newPath, after: after, afterExists: true, perm: 0o644},
	}
	cs, err := e.store.List(conv.Filter{Archived: true, Project: from})
	if err != nil {
		return err
	}
	for _, c := range cs {
		ed, err := e.curatedEdit(c.ID, func(cu *conv.Curated) { cu.Project = &to })
		if err != nil {
			return err
		}
		edits = append(edits, ed)
	}
	bedits, unlockBoard, err := boardRenameEdits(dirs, from, to)
	if err != nil {
		return err
	}
	defer unlockBoard()
	edits = append(edits, bedits...)
	if err := commitEdits(dirs, kindProjectRename, fmt.Sprintf("rename project %s to %s", from, to), edits); err != nil {
		return err
	}
	if err := syncDir(wsRoot.Path(projectsDir(dirs))); err != nil {
		return err
	}
	o.changed = true
	o.say("renamed project %s to %s: %s", from, to, newPath)
	if len(cs) > 0 {
		o.say("moved %d conversations to %s", len(cs), to)
	}
	if live {
		if err := rekeyLive(ctxOf(cmd), r.drv, from, to, newSession); err != nil {
			o.say("the tmux session was not renamed: %v; check with: cairn sync --plan %s", err, to)
		} else {
			o.say("renamed its tmux session to %s", newSession)
		}
	}
	if ve, err := viewEnv(cmd); err == nil && registryNames(ve.DevLogDir(), from) {
		o.say("note: the DevLog project registry still names %s; update it there (the session switcher reads it)", from)
	}
	return nil
}

// boardRenameEdits are the moves of project from's board (tasks and
// notes) to to's, the tasks file's project rewritten, made under the
// board lock (the returned func releases it once the edits are
// committed). A board under to already is refused: two boards are not
// merged.
func boardRenameEdits(dirs xdg.Dirs, from, to string) ([]fileEdit, func(), error) {
	s := boardStore(dirs)
	unlock, err := s.Lock()
	if err != nil {
		return nil, nil, err
	}
	var edits []fileEdit
	for _, p := range [][2]string{{s.TasksPath(from), s.TasksPath(to)}, {s.NotesPath(from), s.NotesPath(to)}} {
		if _, err := wsRoot.Lstat(p[1]); err == nil {
			unlock()
			return nil, nil, fmt.Errorf("project %s has a board already (%s); move or remove it before renaming %s to it", to, p[1], from)
		} else if !errors.Is(err, fs.ErrNotExist) {
			unlock()
			return nil, nil, err
		}
		data, err := wsRoot.ReadFile(p[0])
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			unlock()
			return nil, nil, err
		}
		after := data
		if p[0] == s.TasksPath(from) {
			if after, err = board.Retitle(data, from, to); err != nil {
				unlock()
				return nil, nil, fmt.Errorf("%s: %w; fix it (or move it aside) before renaming", p[0], err)
			}
		}
		edits = append(edits, fileEdit{path: p[0], before: data, beforeExists: true, perm: 0o600},
			fileEdit{path: p[1], after: after, afterExists: true, perm: 0o600})
	}
	return edits, unlock, nil
}

// rekeyLive moves the live session of project from to project to: its
// name to session when they differ, and every cairn marker of from on it.
func rekeyLive(ctx context.Context, drv wsDriver, from, to, session string) error {
	snap, err := drv.Snapshot(ctx)
	if err != nil {
		return err
	}
	s, ok := liveSession(snap, from)
	if !ok {
		return nil
	}
	if session != "" && s.Name != session {
		if err := drv.RenameSession(ctx, s.ID, session); err != nil {
			return err
		}
	}
	if err := drv.SetOption(ctx, "session", s.ID, "@cairn_s", to); err != nil {
		return err
	}
	for _, w := range s.Windows {
		if k, ok := strings.CutPrefix(w.Key, from+"/"); ok {
			if err := drv.SetOption(ctx, "window", w.ID, "@cairn_w", to+"/"+k); err != nil {
				return err
			}
		}
		for _, p := range w.Panes {
			if k, ok := strings.CutPrefix(p.Key, from+"/"); ok {
				if err := drv.SetOption(ctx, "pane", p.ID, "@cairn_p", to+"/"+k); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// kindWindowRename is the history kind of cairn project window rename.
const kindWindowRename = "project.window.rename"

// afterLiveUndo brings the live session in line after an undo, redo or
// restore e of an event of kind whose command changed tmux too.
func afterLiveUndo(cmd *cobra.Command, e history.Event, kind string) {
	switch kind {
	case kindProjectRename:
		afterRenameUndo(cmd, e)
	case kindWindowRename:
		afterWindowRenameUndo(cmd, e)
	}
}

// afterWindowRenameUndo names each live window whose name e changed after
// the config as it is now.
func afterWindowRenameUndo(cmd *cobra.Command, e history.Event) {
	if len(e.Files) != 1 {
		return
	}
	id := strings.TrimSuffix(filepath.Base(e.Files[0].Path), ".toml")
	ws, err := loadWorkspace()
	if err != nil {
		return
	}
	p, ok := ws.Project(id)
	if !ok {
		return
	}
	names := func(data []byte) map[string]string {
		m := map[string]string{}
		if q, err := workspace.Decode(data); err == nil {
			for _, w := range q.Windows {
				m[windowKeyOf(w)] = w.Name
			}
		}
		return m
	}
	before, after := names(e.Files[0].Before), names(e.Files[0].After)
	drv, err := newDriver(socketName(cmd))
	if err != nil {
		return
	}
	unlock, err := lockApply(cmd)
	if err != nil {
		return
	}
	defer unlock()
	for _, w := range p.Windows {
		if before[w.Key] == after[w.Key] {
			continue
		}
		if err := renameLiveWindow(ctxOf(cmd), drv, id, w.Key, w.Name); err != nil {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "the tmux window %s of %s was not renamed back: %v\n", w.Key, id, err)
		}
	}
}

// afterRenameUndo brings the live session in line after an undo (or redo)
// of a project rename, event e: of its two project files the one that
// exists now is the project the session must carry.
func afterRenameUndo(cmd *cobra.Command, e history.Event) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return
	}
	var ids []string
	for _, f := range e.Files {
		if filepath.Dir(f.Path) == projectsDir(dirs) {
			ids = append(ids, strings.TrimSuffix(filepath.Base(f.Path), ".toml"))
		}
	}
	if len(ids) != 2 {
		return
	}
	ws, err := loadWorkspace()
	if err != nil {
		return
	}
	from, to := ids[0], ids[1]
	if _, ok := ws.Project(from); ok {
		from, to = to, from
	}
	p, ok := ws.Project(to)
	if !ok {
		return
	}
	drv, err := newDriver(socketName(cmd))
	if err != nil {
		return
	}
	unlock, err := lockApply(cmd)
	if err != nil {
		return
	}
	defer unlock()
	if err := rekeyLive(ctxOf(cmd), drv, from, to, p.Session); err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "the tmux session of %s was not renamed back: %v; check with: cairn sync --plan %s\n", from, err, to)
	}
}

// registryNames reports whether the DevLog project registry (when there is
// one) mentions project id: the owner's session switcher reads it.
func registryNames(devlog, id string) bool {
	data, err := wsRoot.ReadFile(filepath.Join(devlog, "99_System", "system", "project_registry.json"))
	return err == nil && strings.Contains(string(data), strconv.Quote(id))
}
