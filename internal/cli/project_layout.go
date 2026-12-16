package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/rev"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// The project layout commands of spec v3 §3.4: windows and dirs of a
// declared project. Each takes the apply lock, checks --expect-rev,
// edits the project file as text (comments kept), records one history
// event and, where the command says so, applies the change to the live
// session.

// projectResult is the --json output of a project layout command: the
// project, its file's revision after the change, and what was done.
type projectResult struct {
	Project string   `json:"project"`
	Rev     string   `json:"rev"`
	Changed bool     `json:"changed"`
	Lines   []string `json:"lines"`
}

// projectOut collects a command's output lines and prints them as text or,
// with --json, as a projectResult.
type projectOut struct {
	cmd     *cobra.Command
	json    bool
	id      string
	changed bool
	lines   []string
}

func (o *projectOut) say(format string, a ...any) {
	o.lines = append(o.lines, fmt.Sprintf(format, a...))
}

func (o *projectOut) flush() error {
	if !o.json {
		for _, l := range o.lines {
			_, _ = fmt.Fprintln(o.cmd.OutOrStdout(), l)
		}
		return nil
	}
	r := projectResult{Project: o.id, Changed: o.changed, Lines: o.lines}
	if r.Lines == nil {
		r.Lines = []string{}
	}
	if dirs, err := xdg.Resolve(os.Getenv); err == nil {
		if data, err := wsRoot.ReadFile(projectFile(dirs, o.id)); err == nil {
			r.Rev = rev.Of(data)
		}
	}
	return writeJSON(o.cmd.OutOrStdout(), r)
}

// layoutCmd builds a project layout command: run gets the output and the
// args, with the apply lock held and --expect-rev checked against args[0].
func layoutCmd(use, short, example string, nargs int, run func(cmd *cobra.Command, o *projectOut, args []string) error) *cobra.Command {
	var revs []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:     use,
		Short:   short,
		Example: example,
		Args:    cobra.ExactArgs(nargs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			unlock, err := lockApply(cmd)
			if err != nil {
				return err
			}
			defer unlock()
			if err := checkProjectRev(args[0], revs); err != nil {
				return err
			}
			o := &projectOut{cmd: cmd, json: asJSON, id: args[0]}
			if err := run(cmd, o, args); err != nil {
				return err
			}
			return o.flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	addExpectRev(cmd, &revs)
	return cmd
}

// editProject changes project id's file through change (which returns the
// text edit, or an error that stops the command) and records it as one
// event; changed is false when the file would stay as it is. The caller
// holds the apply lock.
func editProject(cmd *cobra.Command, id, kind, summary string,
	change func(raw *workspace.Project, before []byte) (func(workspace.Project) ([]byte, bool), error)) (changed bool, err error) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return false, err
	}
	var cerr error
	f, warn, err := projectEdit(dirs, id, func(raw *workspace.Project, before []byte) func(workspace.Project) ([]byte, bool) {
		var text func(workspace.Project) ([]byte, bool)
		text, cerr = change(raw, before)
		return text
	})
	if cerr != nil {
		return false, cerr
	}
	if err != nil {
		return false, err
	}
	if string(f.before) == string(f.after) {
		return false, nil
	}
	if warn != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
	}
	return true, commitEdits(dirs, kind, summary, []fileEdit{f})
}

// findWindow is the index of the window of raw named by ref: its key, else
// its name (one window only).
func findWindow(raw workspace.Project, ref string) (int, error) {
	d := raw
	d.Windows = slices.Clone(raw.Windows)
	for i := range d.Windows {
		d.Windows[i].Panes = nil
	}
	d.ApplyDefaults("/")
	for i, w := range d.Windows {
		if w.Key == ref {
			return i, nil
		}
	}
	found := -1
	for i, w := range d.Windows {
		if w.Name == ref {
			if found >= 0 {
				return -1, fmt.Errorf("project %s has more than one window named %q; give its key", raw.ID, ref)
			}
			found = i
		}
	}
	if found < 0 {
		keys := make([]string, len(d.Windows))
		for i, w := range d.Windows {
			keys[i] = w.Key
		}
		return -1, fmt.Errorf("project %s has no window %q (windows: %s)", raw.ID, ref, strings.Join(keys, ", "))
	}
	return found, nil
}

// windowKeyOf is the key of window w as ApplyDefaults gives it.
func windowKeyOf(w workspace.Window) string {
	if w.Key != "" {
		return w.Key
	}
	k, _ := workspace.TrySlug(w.Name)
	return k
}

// atIndex turns --at N (1-based, 0 = the end) into an index into n+extra
// places.
func atIndex(at, n int) (int, error) {
	if at == 0 {
		return n, nil
	}
	if at < 1 || at > n+1 {
		return 0, fmt.Errorf("--at %d: give a position from 1 to %d", at, n+1)
	}
	return at - 1, nil
}

var plainArg = regexp.MustCompile(`^[A-Za-z0-9_./:=@%+,-]+$`)

// commandArgv is --cmd as a pane's run: split on spaces when every word is
// plain, else run by sh -c.
func commandArgv(c string) []string {
	f := strings.Fields(c)
	for _, w := range f {
		if !plainArg.MatchString(w) {
			return []string{"sh", "-c", c}
		}
	}
	return f
}

// liveSession is the session of project id in snap.
func liveSession(snap tmux.Snapshot, id string) (tmux.Session, bool) {
	for _, s := range snap.Sessions {
		if s.Key == id {
			return s, true
		}
	}
	return tmux.Session{}, false
}

// liveProject is the driver, the snapshot and the defaulted config of
// project id when its session runs (ok false otherwise, or without tmux).
func liveProject(cmd *cobra.Command, id string) (r *wsRun, p workspace.Project, s tmux.Session, ok bool) {
	r, err := prepareRead(cmd)
	if err != nil || r.drv == nil {
		return nil, p, s, false
	}
	if p, ok = r.ws.Project(id); !ok {
		return nil, p, s, false
	}
	s, ok = liveSession(r.snap, id)
	return r, p, s, ok
}

// orderLiveWindows puts the managed windows of session s in the order of
// p's config: the first goes before the first managed window, each next
// one right after the one before it, so the windows in between keep
// their order and move as little as possible.
func orderLiveWindows(ctx context.Context, drv wsDriver, p workspace.Project, s tmux.Session) error {
	pos := map[string]int{}
	for i, w := range p.Windows {
		pos[p.ID+"/"+w.Key] = i
	}
	live := slices.Clone(s.Windows) // tmux order, every window
	var want []tmux.Window
	for _, w := range live {
		if _, ok := pos[w.Key]; ok {
			want = append(want, w)
		}
	}
	slices.SortStableFunc(want, func(a, b tmux.Window) int { return pos[a.Key] - pos[b.Key] })
	idx := func(id string) int { return slices.IndexFunc(live, func(w tmux.Window) bool { return w.ID == id }) }
	move := func(src, dst tmux.Window, before bool) error {
		if err := drv.MoveWindow(ctx, src.ID, dst.ID, before); err != nil {
			return err
		}
		live = slices.Delete(live, idx(src.ID), idx(src.ID)+1)
		at := idx(dst.ID)
		if !before {
			at++
		}
		live = slices.Insert(live, at, src)
		return nil
	}
	for i, w := range want {
		if i == 0 {
			first := live[slices.IndexFunc(live, func(x tmux.Window) bool { _, ok := pos[x.Key]; return ok })]
			if first.ID != w.ID {
				if err := move(w, first, true); err != nil {
					return err
				}
			}
			continue
		}
		if j := idx(want[i-1].ID); j+1 < len(live) && live[j+1].ID == w.ID {
			continue
		}
		if err := move(w, want[i-1], false); err != nil {
			return err
		}
	}
	return nil
}

func newProjectWindowCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "window", Short: "Add, remove, rename and move the windows of a project"}
	cmd.AddCommand(newWindowAddCmd(), newWindowRmCmd(), newWindowRenameCmd(), newWindowMvCmd())
	return cmd
}

func newWindowAddCmd() *cobra.Command {
	var cwd, command string
	var at int
	cmd := layoutCmd("add <project> <name>", "Add a window to a project (created in its live session too)",
		"  cairn project window add api logs --cmd 'tail -f log/dev.log'\n  cairn project window add api tests --cwd test --at 2", 2,
		func(cmd *cobra.Command, o *projectOut, args []string) error {
			id, name := args[0], args[1]
			key, ok := workspace.TrySlug(name)
			if !ok {
				return fmt.Errorf("window name %q has no letters or digits for a key", name)
			}
			pane := workspace.Pane{}
			if cwd != "" {
				pane.Cwd = cwd
				if cwd == "~" || strings.HasPrefix(cwd, "~/") {
					dirs, err := xdg.Resolve(os.Getenv)
					if err != nil {
						return err
					}
					pane.Cwd = filepath.Join(dirs.Home, strings.TrimPrefix(cwd[1:], "/"))
				}
			}
			if command != "" {
				pane.Role, pane.Run = workspace.RoleCommand, commandArgv(command)
			}
			changed, err := editProject(cmd, id, "project.window.add", fmt.Sprintf("add window %s to project %s", name, id),
				func(raw *workspace.Project, before []byte) (func(workspace.Project) ([]byte, bool), error) {
					for _, w := range raw.Windows {
						if windowKeyOf(w) == key {
							return nil, fmt.Errorf("project %s already has a window with key %s", id, key)
						}
					}
					i, err := atIndex(at, len(raw.Windows))
					if err != nil {
						return nil, err
					}
					w := workspace.Window{Key: key, Name: name}
					if pane.Cwd != "" || pane.Role != "" {
						w.Panes = []workspace.Pane{pane}
					}
					raw.Windows = slices.Insert(raw.Windows, i, w)
					return func(want workspace.Project) ([]byte, bool) { return addWindowText(before, want, i) }, nil
				})
			if err != nil {
				return err
			}
			o.changed = changed
			o.say("added window %s to project %s", name, id)
			r, p, s, live := liveProject(cmd, id)
			if !live {
				return nil
			}
			var ops []reconcile.Op
			for _, op := range r.plan(id, false) {
				if op.Kind == reconcile.KindCreateWindow && op.WindowKey == key {
					ops = append(ops, op)
				}
			}
			for _, res := range reconcile.Apply(ctxOf(cmd), r.drv, r.ws.Projects, ops) {
				if res.Err != nil {
					o.say("the window is in the config but was not created in tmux: %v; run: cairn sync %s", res.Err, id)
					return nil
				}
			}
			o.say("created it in tmux session %s", s.Name)
			if at != 0 {
				return placeLive(cmd, o, r, p)
			}
			return nil
		})
	cmd.Flags().StringVar(&cwd, "cwd", "", "the pane's directory (relative to the project root, absolute or ~/...)")
	cmd.Flags().StringVar(&command, "cmd", "", "the command the pane runs (split on spaces; with shell syntax run by sh -c)")
	cmd.Flags().IntVar(&at, "at", 0, "position among the project's windows, from 1 (default: last)")
	return cmd
}

// placeLive orders the live windows of project p after a config change.
func placeLive(cmd *cobra.Command, o *projectOut, r *wsRun, p workspace.Project) error {
	snap, err := r.drv.Snapshot(ctxOf(cmd))
	if err != nil {
		return err
	}
	s, ok := liveSession(snap, p.ID)
	if !ok {
		return nil
	}
	if err := orderLiveWindows(ctxOf(cmd), r.drv, p, s); err != nil {
		o.say("the window order is in the config, but tmux did not take it: %v", err)
	}
	return nil
}

func newWindowRmCmd() *cobra.Command {
	return layoutCmd("rm <project> <window>", "Remove a window from a project (its live window is closed when only idle shells run in it)",
		"  cairn project window rm api logs", 2,
		func(cmd *cobra.Command, o *projectOut, args []string) error {
			id, ref := args[0], args[1]
			var key string
			changed, err := editProject(cmd, id, "project.window.rm", fmt.Sprintf("remove window %s from project %s", ref, id),
				func(raw *workspace.Project, before []byte) (func(workspace.Project) ([]byte, bool), error) {
					i, err := findWindow(*raw, ref)
					if err != nil {
						return nil, err
					}
					if len(raw.Windows) == 1 {
						return nil, fmt.Errorf("window %s is the only window of project %s; a project keeps at least one", ref, id)
					}
					key = windowKeyOf(raw.Windows[i])
					raw.Windows = slices.Delete(raw.Windows, i, i+1)
					return func(want workspace.Project) ([]byte, bool) { return removeWindowText(before, want, i) }, nil
				})
			if err != nil {
				return err
			}
			o.changed = changed
			o.say("removed window %s from project %s", key, id)
			r, _, s, live := liveProject(cmd, id)
			if !live {
				return nil
			}
			for _, w := range s.Windows {
				if w.Key != id+"/"+key {
					continue
				}
				if !windowIdle(r.drv, w, id+"/"+key) {
					o.say("its tmux window %s has a pane made by hand or a running process and is left open; close it in tmux when done", w.ID)
					return nil
				}
				if err := r.drv.KillWindow(ctxOf(cmd), w.ID); err != nil {
					o.say("its tmux window %s was not closed: %v", w.ID, err)
					return nil
				}
				o.say("closed its tmux window %s (idle shells only)", w.ID)
			}
			return nil
		})
}

// windowIdle reports whether every pane of w carries a marker of window key
// and is an idle shell (what sync --prune would close).
func windowIdle(drv wsDriver, w tmux.Window, key string) bool {
	if len(w.Panes) == 0 {
		return false
	}
	for _, p := range w.Panes {
		if !strings.HasPrefix(p.Key, key+"/") || p.Dead || !tmux.IsShell(p.Cmd) {
			return false
		}
		if idle, err := drv.PaneIdle(p.PID); err != nil || !idle {
			return false
		}
	}
	return true
}

func newWindowRenameCmd() *cobra.Command {
	return layoutCmd("rename <project> <window> <new-name>", "Rename a window of a project (and its live window)",
		"  cairn project window rename api logs journal", 3,
		func(cmd *cobra.Command, o *projectOut, args []string) error {
			id, ref, name := args[0], args[1], args[2]
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("the new window name is empty")
			}
			var key string
			changed, err := editProject(cmd, id, kindWindowRename, fmt.Sprintf("rename window %s of project %s to %s", ref, id, name),
				func(raw *workspace.Project, before []byte) (func(workspace.Project) ([]byte, bool), error) {
					i, err := findWindow(*raw, ref)
					if err != nil {
						return nil, err
					}
					// The key stays (the live window's marker carries it):
					// a key implied by the old name is written out.
					key = windowKeyOf(raw.Windows[i])
					raw.Windows[i].Key, raw.Windows[i].Name = key, name
					return func(want workspace.Project) ([]byte, bool) { return setWindowKeysText(before, want, i) }, nil
				})
			if err != nil {
				return err
			}
			o.changed = changed
			o.say("renamed window %s of project %s to %s", key, id, name)
			if r, _, _, live := liveProject(cmd, id); live {
				if err := renameLiveWindow(ctxOf(cmd), r.drv, id, key, name); err != nil {
					o.say("its tmux window was not renamed: %v", err)
				}
			}
			return nil
		})
}

func newWindowMvCmd() *cobra.Command {
	var at int
	cmd := layoutCmd("mv <project> <window> --at <n>", "Move a window of a project to another position (and in its live session)",
		"  cairn project window mv api logs --at 1", 2,
		func(cmd *cobra.Command, o *projectOut, args []string) error {
			id, ref := args[0], args[1]
			if at < 1 {
				return fmt.Errorf("--at is required: the new position, from 1")
			}
			var key string
			changed, err := editProject(cmd, id, "project.window.mv", fmt.Sprintf("move window %s of project %s to %d", ref, id, at),
				func(raw *workspace.Project, before []byte) (func(workspace.Project) ([]byte, bool), error) {
					i, err := findWindow(*raw, ref)
					if err != nil {
						return nil, err
					}
					if at > len(raw.Windows) {
						return nil, fmt.Errorf("--at %d: project %s has %d windows", at, id, len(raw.Windows))
					}
					key = windowKeyOf(raw.Windows[i])
					w := raw.Windows[i]
					raw.Windows = slices.Insert(slices.Delete(raw.Windows, i, i+1), at-1, w)
					return func(want workspace.Project) ([]byte, bool) { return moveWindowText(before, want, i, at-1) }, nil
				})
			if err != nil {
				return err
			}
			o.changed = changed
			o.say("moved window %s of project %s to position %d", key, id, at)
			if r, p, _, live := liveProject(cmd, id); live {
				return placeLive(cmd, o, r, p)
			}
			return nil
		})
	cmd.Flags().IntVar(&at, "at", 0, "the new position, from 1")
	return cmd
}

func newProjectDirCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "dir", Short: "Add or remove the extra directories of a project"}
	cmd.AddCommand(
		layoutCmd("add <project> <dir>", "Add a directory to a project (conversations started there belong to it)",
			"  cairn project dir add api ~/src/api-docs", 2,
			func(cmd *cobra.Command, o *projectOut, args []string) error {
				return editDirs(cmd, o, args[0], args[1], true)
			}),
		layoutCmd("rm <project> <dir>", "Remove a directory from a project",
			"  cairn project dir rm api ~/src/api-docs", 2,
			func(cmd *cobra.Command, o *projectOut, args []string) error {
				return editDirs(cmd, o, args[0], args[1], false)
			}))
	return cmd
}

// editDirs adds dir to (or removes it from) the dirs of project id. A dir
// is kept as given when it starts with ~ or is relative (to the root);
// else it is made absolute.
func editDirs(cmd *cobra.Command, o *projectOut, id, dir string, add bool) error {
	if dir == "" {
		return fmt.Errorf("the directory is empty")
	}
	d := dir
	if !strings.HasPrefix(d, "~") && filepath.IsAbs(d) {
		d = filepath.Clean(d)
	}
	verb, kind := "removed", "project.dir.rm"
	if add {
		verb, kind = "added", "project.dir.add"
	}
	changed, err := editProject(cmd, id, kind, fmt.Sprintf("%s dir %s in project %s", verb, d, id),
		func(raw *workspace.Project, before []byte) (func(workspace.Project) ([]byte, bool), error) {
			has := slices.Contains(raw.Dirs, d)
			switch {
			case add && has, !add && !has:
				return nil, nil
			case add:
				raw.Dirs = append(raw.Dirs, d)
			default:
				raw.Dirs = slices.DeleteFunc(raw.Dirs, func(x string) bool { return x == d })
			}
			line := ""
			if len(raw.Dirs) > 0 {
				line = "dirs = " + tomlStrings(raw.Dirs)
			}
			return func(want workspace.Project) ([]byte, bool) {
				return accept(string(setTopKey(before, "dirs", line)), want)
			}, nil
		})
	if err != nil {
		return err
	}
	o.changed = changed
	if !changed {
		if add {
			o.say("project %s already has dir %s", id, d)
		} else {
			o.say("project %s has no dir %s", id, d)
		}
		return nil
	}
	o.say("%s dir %s in project %s", verb, d, id)
	return nil
}
