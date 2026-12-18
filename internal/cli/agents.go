package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/agents"
	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/hooks"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/agents/profile"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Seams for tests: the runner of tool commands (list, native delete), the
// tmux driver of the server an agent pane runs in, and the tool launcher of
// the pane wrapper.
var (
	agentRunner execx.Runner = execx.OSRunner{}
	paneDriver               = func(socketFile string) (wsDriver, error) {
		if _, err := exec.LookPath("tmux"); err != nil {
			return nil, errNoTmux
		}
		c := tmux.NewClient("")
		c.SocketFile = socketFile
		return c, nil
	}
	runTool = runToolGroup
)

// runToolGroup runs the tool in the pane's terminal, in its own process
// group (the terminal's foreground group when there is a terminal, so
// Ctrl-C still reaches it). When ctx ends (agents switch) the whole group
// gets SIGTERM, and SIGKILL after toolStopGrace; it returns only when no
// process of the group is left (a wrapper's child included), so the
// conversation is never resumed while the old tool still runs. The
// terminal settings the tool may have left are then restored.
func runToolGroup(ctx context.Context, argv, env []string, dir string) (int, error) {
	c := exec.Command(argv[0], argv[1:]...) //nolint:gosec // argv comes from the user's adapter
	c.Env = env
	if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
		c.Dir = dir
	}
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	tty := isTerminal(os.Stdin)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if tty {
		c.SysProcAttr.Foreground, c.SysProcAttr.Ctty = true, 0 // the child's stdin
	}
	restore := saveTerminal(os.Stdin, os.Stdout)
	if err := c.Start(); err != nil {
		return 0, err
	}
	pgid := c.Process.Pid
	waited := make(chan error, 1)
	go func() { waited <- c.Wait() }()
	var err error
	stopped := false
	select {
	case err = <-waited:
	case <-ctx.Done():
		stopped = true
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		kill := time.Now().Add(toolStopGrace)
		select {
		case err = <-waited:
		case <-time.After(time.Until(kill)):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			err = <-waited
		}
		waitGroupGone(pgid, kill)
	}
	if tty {
		takeTerminal(os.Stdin)
	}
	if stopped {
		restore()
		return -1, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return 0, err
}

// toolStopGrace is how long a tool stopped for a switch may take to exit
// before its process group is killed.
var toolStopGrace = 10 * time.Second

// waitGroupGone waits until process group pgid is empty, killing it at
// kill (and again every second after); it gives up a minute after kill
// (a process stuck in the kernel cannot be waited for).
func waitGroupGone(pgid int, kill time.Time) {
	alive := func() bool {
		err := syscall.Kill(-pgid, 0)
		return err == nil || errors.Is(err, syscall.EPERM)
	}
	for give := kill.Add(time.Minute); alive() && time.Now().Before(give); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(kill) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			kill = time.Now().Add(time.Second)
		}
	}
}

// takeTerminal makes cairn's process group the terminal's foreground
// group again after the tool's group had it (SIGTTOU, which a background
// group gets for this, is ignored meanwhile).
func takeTerminal(in *os.File) {
	signal.Ignore(syscall.SIGTTOU)
	defer signal.Reset(syscall.SIGTTOU)
	_ = unix.IoctlSetPointerInt(int(in.Fd()), unix.TIOCSPGRP, syscall.Getpgrp())
}

// saveTerminal returns what puts the terminal in back as it is now: its
// settings, the main screen and a visible cursor (a stopped full-screen
// tool may leave them changed). Nothing when in is not a terminal.
func saveTerminal(in, out *os.File) func() {
	old, err := unix.IoctlGetTermios(int(in.Fd()), term.IoctlGetTermios)
	if err != nil {
		return func() {}
	}
	return func() {
		_ = unix.IoctlSetTermios(int(in.Fd()), term.IoctlSetTermios, old)
		if isTerminal(out) {
			_, _ = out.WriteString("\x1b[?1049l\x1b[?25h")
		}
	}
}

// agentSelf is the cairn executable agent panes run.
func agentSelf() string {
	p, err := exePath()
	if err != nil {
		return "cairn"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

// agentStore is the conversation store of d on the cli's filesystem root.
func agentStore(d xdg.Dirs) conv.Store { return view.AgentStore(d, wsRoot) }

// agentsEnv is the loaded agent configuration and records.
type agentsEnv struct {
	dirs     xdg.Dirs
	store    conv.Store
	adapters map[string]adapter.Adapter
	lerrs    []adapter.LoadError
	// editHeld: this command holds the conversation edit lock (lockEdit).
	editHeld bool
	// eventOps are recorded on the history event of the next unbind.
	eventOps json.RawMessage
}

func loadAgents() (*agentsEnv, error) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil, err
	}
	as, lerrs, err := adapter.Load(wsRoot, dirs)
	if err != nil {
		return nil, err
	}
	e := &agentsEnv{dirs: dirs, store: agentStore(dirs), adapters: map[string]adapter.Adapter{}, lerrs: lerrs}
	for _, a := range as {
		e.adapters[a.Name] = a
	}
	return e, nil
}

func (e *agentsEnv) adapter(name string) (adapter.Adapter, bool) {
	a, ok := e.adapters[name]
	return a, ok
}

// resolve finds a conversation (archived included) by id, unique name or
// unique id prefix of at least 4 characters.
func (e *agentsEnv) resolve(ref string) (conv.Conversation, error) {
	all, err := e.store.List(conv.Filter{Archived: true})
	if err != nil {
		return conv.Conversation{}, err
	}
	for _, c := range all {
		if c.ID == ref {
			return c, nil
		}
	}
	pick := func(match func(conv.Conversation) bool) (conv.Conversation, bool, error) {
		var hits []conv.Conversation
		for _, c := range all {
			if match(c) {
				hits = append(hits, c)
			}
		}
		switch len(hits) {
		case 0:
			return conv.Conversation{}, false, nil
		case 1:
			return hits[0], true, nil
		}
		ids := make([]string, len(hits))
		for i, c := range hits {
			ids[i] = c.ID
		}
		return conv.Conversation{}, false, fmt.Errorf("%q matches several conversations: %s", ref, strings.Join(ids, ", "))
	}
	if c, ok, err := pick(func(c conv.Conversation) bool { return c.Name == ref }); ok || err != nil {
		return c, err
	}
	if len(ref) >= 4 {
		up := strings.ToUpper(ref)
		if c, ok, err := pick(func(c conv.Conversation) bool { return strings.HasPrefix(c.ID, up) }); ok || err != nil {
			return c, err
		}
		// The end of the id, as agent ls labels an untitled conversation
		// ("claude conversation k3x9za"); the whole label works too.
		tool, sfx, _ := strings.Cut(ref, " conversation ")
		if sfx == "" {
			tool, sfx = "", ref
		}
		sfx = strings.ToUpper(sfx)
		if c, ok, err := pick(func(c conv.Conversation) bool {
			return len(sfx) >= 4 && strings.HasSuffix(c.ID, sfx) && (tool == "" || c.Tool == tool)
		}); ok || err != nil {
			return c, err
		}
	}
	return conv.Conversation{}, fmt.Errorf("no conversation %q (see: cairn agent ls --archived)", ref)
}

func convTitle(c conv.Conversation) string {
	if c.Name != "" {
		return c.Name
	}
	return c.ID
}

// notRunning takes the conversation lock so the record is not changed under
// a running tool; release it when done.
func (e *agentsEnv) notRunning(c conv.Conversation) (func(), error) {
	rel, err := agents.AcquireConvLocks(e.store, c)
	var el conv.ErrLocked
	if errors.As(err, &el) {
		return nil, fmt.Errorf("%s is in use: its tool runs in a pane (%v); exit the tool first", convTitle(c), err)
	}
	return rel, err
}

// notRunningOrQueued is notRunning for archive and rm: a pane waiting in
// the agent queue holds the lock but runs no tool; it is taken out of the
// queue (atomically with its admission, so it cannot start meanwhile) and
// gives up, and the pane may then be removed.
func (e *agentsEnv) notRunningOrQueued(c conv.Conversation) (func(), error) {
	rel, err := e.notRunning(c)
	if err == nil {
		return rel, nil
	}
	if ok, derr := agents.Dequeue(e.store, c.ID); derr == nil && ok {
		return func() {}, nil
	}
	return nil, err
}

// fileEdit is one file change of a recorded operation.
type fileEdit struct {
	path                      string
	before, after             []byte
	beforeExists, afterExists bool
	perm                      fs.FileMode
}

func (f fileEdit) put(data []byte, exists bool) error {
	if !exists {
		return wsRoot.Remove(f.path)
	}
	return wsRoot.WriteAtomic(f.path, data, f.perm)
}

// commitEdits writes the edits and records them as one history event. A
// failed write rolls back the files already written. It is a
// compare-and-swap: holding the conversation store lock (which
// UpdateCurated and SeedCurated hold too), it writes only when every file
// is still as read (its before); else nothing is written and the command
// exits 3 (changed elsewhere), so no change made meanwhile is lost.
func commitEdits(dirs xdg.Dirs, kind, summary string, edits []fileEdit) error {
	return commitEditsOps(dirs, kind, summary, edits, nil)
}

// commitEditsOps is commitEdits with ops recorded on the event.
func commitEditsOps(dirs xdg.Dirs, kind, summary string, edits []fileEdit, ops json.RawMessage) error {
	var todo []fileEdit
	for _, f := range edits {
		if f.beforeExists != f.afterExists || !bytes.Equal(f.before, f.after) {
			todo = append(todo, f)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	var changes []history.FileChange
	err := agentStore(dirs).Locked(func() error {
		for _, f := range todo {
			now, err := wsRoot.ReadFile(f.path)
			exists := err == nil
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if exists != f.beforeExists || !bytes.Equal(now, f.before) {
				return &ChangedError{What: ui.SafeLine(f.path) + " changed while this command ran; nothing was written, try again"}
			}
		}
		var done []fileEdit
		for _, f := range todo {
			if err := f.put(f.after, f.afterExists); err != nil {
				for _, d := range done {
					_ = d.put(d.before, d.beforeExists)
				}
				return fmt.Errorf("write %s: %w", f.path, err)
			}
			done = append(done, f)
			changes = append(changes, history.FileChange{Path: f.path, Before: f.before, After: f.after,
				BeforeExists: f.beforeExists, AfterExists: f.afterExists})
		}
		return nil
	})
	if err != nil {
		return err
	}
	ev, err := historyStore(dirs).AppendOps(kind, summary, changes, ops)
	if err != nil {
		return fmt.Errorf("changes written but not recorded in history: %w", err)
	}
	lastEvent = ev.ID
	return nil
}

// lastEvent is the id of the history event commitEdits recorded last.
var lastEvent string

// curatedEdit prepares a change of the curated overlay of id.
func (e *agentsEnv) curatedEdit(id string, fn func(*conv.Curated)) (fileEdit, error) {
	if err := e.store.SeedCurated(id); err != nil {
		return fileEdit{}, err
	}
	before, _, err := e.store.ReadCurated(id)
	if err != nil {
		return fileEdit{}, err
	}
	var cu conv.Curated
	if err := cu.Decode(before); err != nil {
		return fileEdit{}, fmt.Errorf("%s: %w", e.store.CuratedPath(id), err)
	}
	fn(&cu)
	return fileEdit{path: e.store.CuratedPath(id), before: before, beforeExists: true,
		after: cu.Encode(), afterExists: true, perm: 0o600}, nil
}

// projectEdit prepares a change of project id's file: decoded, changed by
// change, which returns the text edit (nil when it cannot do one). A text
// edit that decodes to the changed project keeps the user's comments and
// layout; otherwise the file is re-rendered and warn says so. The result is
// validated.
func projectEdit(dirs xdg.Dirs, id string, change func(raw *workspace.Project, before []byte) func(want workspace.Project) ([]byte, bool)) (f fileEdit, warn string, err error) {
	_, path, before, err := readProjectFile(id, true)
	if err != nil {
		return fileEdit{}, "", err
	}
	p, err := workspace.Decode(before)
	if err != nil {
		return fileEdit{}, "", fmt.Errorf("%s: %w", path, err)
	}
	orig, _ := workspace.Decode(before)
	text := change(&p, before)
	var after []byte
	switch {
	case sameProject(orig, p):
		after = before
	case text != nil:
		var ok bool
		if after, ok = text(p); !ok {
			after = nil
		}
	}
	if after == nil {
		if after, err = workspace.Marshal(p); err != nil {
			return fileEdit{}, "", err
		}
		warn = fmt.Sprintf("warning: %s was rewritten; its comments and formatting were not kept (the previous text is in cairn history)", path)
	}
	if probs := checkProjectData(id, after, dirs.Home); len(probs) > 0 {
		return fileEdit{}, "", fmt.Errorf("%s would become invalid: %s", path, strings.Join(probs, "; "))
	}
	return fileEdit{path: path, before: before, beforeExists: true, after: after, afterExists: true, perm: 0o644}, warn, nil
}

// addBindingEdit binds convID in window (named name when it is created) of
// project id; no change when bound already.
func addBindingEdit(dirs xdg.Dirs, id, convID, window, name string) (f fileEdit, key, warn string, err error) {
	f, warn, err = projectEdit(dirs, id, func(p *workspace.Project, before []byte) func(workspace.Project) ([]byte, bool) {
		var ok bool
		if key, ok = p.AgentPaneKey(convID); ok {
			return nil
		}
		key = p.AddAgentPaneIn(window, name, convID)
		wi := 0
		for i, w := range p.Windows {
			if w.Key == window {
				wi = i
			}
		}
		return func(want workspace.Project) ([]byte, bool) { return addPaneText(before, want, wi) }
	})
	return f, key, warn, err
}

// removeBindingsEdit unbinds convIDs from project id, one text edit
// after the other so the file keeps its comments; windows names the
// window each one left (the unbound ones only).
func removeBindingsEdit(dirs xdg.Dirs, id string, convIDs []string) (f fileEdit, windows map[string]string, warn string, err error) {
	windows = map[string]string{}
	f, warn, err = projectEdit(dirs, id, func(p *workspace.Project, before []byte) func(workspace.Project) ([]byte, bool) {
		cur, textOK := before, true
		for _, convID := range convIDs {
			wi := -1
			for i, w := range p.Windows {
				for _, pn := range w.Panes {
					if pn.Role == workspace.RoleAgent && pn.Agent == convID {
						wi = i
					}
				}
			}
			n := len(p.Windows)
			window, pos, ok := p.RemoveAgentPane(convID)
			if !ok {
				continue
			}
			windows[convID] = window
			if textOK {
				var t []byte
				if t, textOK = removePaneText(cur, *p, wi, pos, len(p.Windows) < n); textOK {
					cur = t
				}
			}
		}
		if !textOK {
			return nil
		}
		return func(want workspace.Project) ([]byte, bool) { return accept(string(cur), want) }
	})
	return f, windows, warn, err
}

// renameWindowEdit names the own window of c (if it is bound in one)
// after name: the project file edit, and the project and window key to
// rename live. The caller holds the apply lock.
func (e *agentsEnv) renameWindowEdit(cmd *cobra.Command, c conv.Conversation, name string) (edits []fileEdit, project, window string, err error) {
	ws, err := loadWorkspace()
	if err != nil {
		return nil, "", "", err
	}
	p, _, bound := view.BindingOf(ws, c.ID)
	if !bound {
		return nil, "", "", nil
	}
	wkey, wname := workspace.ConvWindow(c.ID, convLabel(conv.Conversation{Name: name}))
	f, warn, err := projectEdit(e.dirs, p.ID, func(raw *workspace.Project, before []byte) func(workspace.Project) ([]byte, bool) {
		if !raw.RenameConvWindow(c.ID, wname) {
			return nil
		}
		window = wkey
		for i, w := range raw.Windows {
			if w.Key == wkey {
				return func(want workspace.Project) ([]byte, bool) { return renameWindowText(before, want, i) }
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", "", err
	}
	if warn != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
	}
	return []fileEdit{f}, p.ID, window, nil
}

// renameLiveWindow names the running window of project with key window.
func renameLiveWindow(ctx context.Context, d wsDriver, project, window, name string) error {
	snap, err := d.Snapshot(ctx)
	if err != nil {
		return err
	}
	for _, s := range snap.Sessions {
		if s.Key != project {
			continue
		}
		for _, w := range s.Windows {
			if w.Key == project+"/"+window {
				return d.RenameWindow(ctx, w.ID, name)
			}
		}
	}
	return nil
}

// syncPaneKeys records in each conversation of project p the key of the
// pane it is bound to (keys are positional and move when a pane is removed).
func (e *agentsEnv) syncPaneKeys(p workspace.Project) {
	for _, w := range p.Windows {
		for _, pn := range w.Panes {
			if pn.Role != workspace.RoleAgent {
				continue
			}
			key, _ := p.AgentPaneKey(pn.Agent)
			_, _ = e.store.Update(pn.Agent, func(c *conv.Conversation) error { c.Pane = key; return nil })
		}
	}
}

// unbind removes the pane binding of c (one history event together with
// the curated change, if any), then the live pane: it is first moved off
// its key (to an orphan key), the reconciler then moves the other agent
// panes to their keys by identity, and the pane is killed last (it may be
// the caller's own). Interrupted anywhere, no two panes share a key. drv is
// called only when there is a live pane to change.
func (e *agentsEnv) unbind(cmd *cobra.Command, c conv.Conversation, curated func(*conv.Curated), kind, summary string, drv func() (wsDriver, error)) error {
	return e.unbindMany(cmd, []conv.Conversation{c}, curated, kind, summary, drv)
}

// unbindMany is unbind of several conversations as one history event.
func (e *agentsEnv) unbindMany(cmd *cobra.Command, cs []conv.Conversation, curated func(*conv.Curated), kind, summary string, drv func() (wsDriver, error)) error {
	relEdit, err := e.lockEdit() // until the overlays are written
	if err != nil {
		return err
	}
	defer relEdit()
	unlock, err := lockApply(cmd)
	if err != nil {
		return err
	}
	defer unlock()
	ws, err := loadWorkspace()
	if err != nil {
		return err
	}
	var edits []fileEdit
	byProject := map[string][]string{}
	var projects []string
	for _, c := range cs {
		if p, _, bound := view.BindingOf(ws, c.ID); bound {
			if byProject[p.ID] == nil {
				projects = append(projects, p.ID)
			}
			byProject[p.ID] = append(byProject[p.ID], c.ID)
		}
	}
	type live struct{ project, window, conv string }
	var lives []live
	for _, pid := range projects {
		pe, windows, warn, err := removeBindingsEdit(e.dirs, pid, byProject[pid])
		if err != nil {
			return err
		}
		if warn != "" {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
		}
		edits = append(edits, pe)
		for _, id := range byProject[pid] {
			lives = append(lives, live{pid, windows[id], id})
		}
	}
	if curated != nil {
		for _, c := range cs {
			ce, err := e.curatedEdit(c.ID, curated)
			if err != nil {
				return err
			}
			edits = append(edits, ce)
		}
	}
	if err := commitEditsOps(e.dirs, kind, summary, edits, e.eventOps); err != nil {
		return err
	}
	relEdit()
	for _, c := range cs {
		_, _ = e.store.Update(c.ID, func(r *conv.Conversation) error { r.Pane = ""; return nil })
	}
	if len(lives) == 0 {
		return nil
	}
	ws2, err := loadWorkspace()
	if err != nil {
		return err
	}
	for _, pid := range projects {
		if np, ok := ws2.Project(pid); ok {
			e.syncPaneKeys(np)
		}
	}
	d, err := drv()
	if err != nil {
		return nil // no tmux: the config is updated, nothing live to change
	}
	for _, l := range lives {
		if err := unbindLive(ctxOf(cmd), d, ws2, l.project, l.window, l.conv); err != nil {
			return err
		}
	}
	return nil
}

// unbindLive retires the live pane of conversation convID in window.
func unbindLive(ctx context.Context, d wsDriver, ws *wsState, project, window, convID string) error {
	snap, err := d.Snapshot(ctx)
	if err != nil {
		return err
	}
	prefix := project + "/" + window + "/"
	target := ""
	for _, s := range snap.Sessions {
		if s.Key != project {
			continue
		}
		for _, w := range s.Windows {
			if w.Key != project+"/"+window {
				continue
			}
			for _, tp := range w.Panes {
				if tp.Agent == convID && strings.HasPrefix(tp.Key, prefix) {
					target = tp.ID
				}
			}
		}
	}
	if target != "" {
		if err := d.SetOption(ctx, "pane", target, "@cairn_p", prefix+"orphan-"+strings.TrimPrefix(target, "%")); err != nil {
			return err
		}
	}
	if snap, err = d.Snapshot(ctx); err != nil {
		return err
	}
	ops := nonDestructive(reconcile.Plan(ws.Projects, snap, reconcile.Options{Only: project}))
	for _, r := range reconcile.Apply(ctx, d, ws.Projects, ops) {
		if r.Err != nil {
			return fmt.Errorf("%s: %w", opText(r.Op), r.Err)
		}
	}
	if target != "" {
		return d.KillPane(ctx, target)
	}
	return nil
}

// bind makes sure c has an agent pane in its project and commits that with
// extra edits as one history event, under the apply lock so two concurrent
// resumes cannot bind the conversation twice. It records the pane key.
func (e *agentsEnv) bind(cmd *cobra.Command, c conv.Conversation, extra []fileEdit, kind, summary string) (string, error) {
	window, name := e.windowFor(c)
	return e.bindIn(cmd, c, window, name, extra, kind, summary)
}

// bindIn is bind into window (named name when it is created).
func (e *agentsEnv) bindIn(cmd *cobra.Command, c conv.Conversation, window, name string, extra []fileEdit, kind, summary string) (string, error) {
	unlock, err := lockApply(cmd)
	if err != nil {
		return "", err
	}
	defer unlock()
	pe, key, warn, err := addBindingEdit(e.dirs, c.Project, c.ID, window, name)
	if err != nil {
		return "", err
	}
	if warn != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
	}
	if err := commitEdits(e.dirs, kind, summary, append([]fileEdit{pe}, extra...)); err != nil {
		return "", err
	}
	_, err = e.store.Update(c.ID, func(r *conv.Conversation) error { r.Pane = key; return nil })
	return key, err
}

// applyProject runs the reconciler (non-destructive) for project. Without
// create it does nothing when the project's session is not running.
func applyProject(cmd *cobra.Command, project string, create bool) (running bool, err error) {
	unlock, err := lockApply(cmd)
	if err != nil {
		return false, err
	}
	defer unlock()
	r, err := prepare(cmd)
	if err != nil {
		return false, err
	}
	for _, s := range r.snap.Sessions {
		running = running || s.Key == project
	}
	if !running && !create {
		return false, nil
	}
	ops := nonDestructive(r.plan(project, false))
	for _, op := range ops {
		if view.IsSkip(op) {
			return running, fmt.Errorf("cannot apply %s: %s", project, op.Detail)
		}
	}
	if actionable(ops) {
		if err := renderResults(cmd.OutOrStdout(), reconcile.Apply(ctxOf(cmd), r.drv, r.ws.Projects, ops)); err != nil {
			return running, err
		}
	}
	return true, nil
}

// jumpToPane selects the pane marked key and brings the user to its session.
func jumpToPane(cmd *cobra.Command, project, key string) error {
	socket := socketName(cmd)
	drv, err := newDriver(socket)
	if err != nil {
		return err
	}
	ctx := ctxOf(cmd)
	snap, err := drv.Snapshot(ctx)
	if err != nil {
		return err
	}
	for _, s := range snap.Sessions {
		if s.Key != project {
			continue
		}
		for _, w := range s.Windows {
			for _, p := range w.Panes {
				if p.Key == key {
					if err := drv.SelectPane(ctx, p.ID); err != nil {
						return err
					}
					return switchOrAttach(cmd, drv, socket, s.Name, s.ID)
				}
			}
		}
	}
	return fmt.Errorf("pane %s is not running; see: cairn sync --plan %s", key, project)
}

// newAgentsCmd is "cairn agent". Its help lists the daily verbs; the rest
// are hidden and listed by "cairn agent more".
func newAgentsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "AI agent conversations: list, start, open, name, move, archive",
	}
	cmd.AddCommand(newAgentsNewCmd(), newAgentsOpenCmd(), newAgentsLsCmd(), newAgentsNameCmd(), newAgentsShowCmd(),
		newAgentsTagCmd(), newAgentsMoveCmd(), newAgentsMarkCmd(), newAgentsArchiveCmd(), newAgentsRestartCmd(), newAgentsUnarchiveCmd(), newAgentsCleanCmd(), newAgentsRmCmd(), newAgentsSetCmd(), silent(newAgentsPaneCmd()), newAgentsDoctorCmd(),
		newAgentsImportCmd(), newAgentsFindCmd(), newAgentsIndexCmd(), newAgentsProfileCmd(), newAgentsUsageCmd(),
		newAgentsWatchCmd(), newAgentsForkCmd(), newAgentsQuotaCmd(), newAgentsSwitchCmd(),
		newAgentsAnswerCmd(false), newAgentsAnswerCmd(true), newAgentsSendCmd(), newAgentsKeysCmd(), newAgentsHooksCmd(),
		newAgentsMigrateWindowsCmd(), newMoreCmd())
	hideAllBut(cmd, "ls", "new", "open", "restart", "name", "move", "mark", "archive", "clean")
	cmd.AddCommand(oldSpelling(newAgentsResumeCmd(), "resume", "open"), oldSpelling(newAgentsJumpCmd(), "jump", "open"))
	return annotate(cmd, annFooter, "\nMore: cairn agent more --help")
}

// newAgentsOpenCmd is "agent open": go to a conversation's pane, opening
// it if needed; without an argument the one waiting for you longest.
func newAgentsOpenCmd() *cobra.Command {
	cmd := renamed(newAgentsResumeCmd(), "open")
	cmd.Use = "open [<id|name>] [--cwd DIR]"
	cmd.Short = "Go to a conversation, opening its pane if needed; no argument: the one waiting longest"
	cmd.Example = "  cairn agent open\n" +
		"  cairn agent open \"fix login\"\n" +
		"  cairn agent open 01J9 --cwd ~/src/api"
	cmd.Args = cobra.MaximumNArgs(1)
	resume := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			c, err := e.longestWaiting()
			if err != nil {
				return err
			}
			args = []string{c.ID}
		}
		return resume(cmd, args)
	}
	return cmd
}

// projectOfDir is the project whose root or one of its dirs contains dir;
// the deepest such path wins, and on equal depth a root beats another
// project's dir.
func projectOfDir(ws *wsState, dir string) (workspace.Project, bool) {
	return projectOfDirIn(ws, dir, workspace.Project.Paths)
}

// projectOfDirIn is projectOfDir over the paths of each project that
// paths gives, the root first.
func projectOfDirIn(ws *wsState, dir string, paths func(workspace.Project) []string) (workspace.Project, bool) {
	var best workspace.Project
	bestScore, found := -1, false
	for _, p := range ws.Projects {
		for i, c := range paths(p) {
			rel, err := filepath.Rel(c, dir)
			if c == "" || err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
				continue
			}
			score := 2 * len(filepath.Clean(c))
			if i == 0 {
				score++
			}
			if score > bestScore {
				best, bestScore, found = p, score, true
			}
		}
	}
	return best, found
}

// noSwitch reports whether this run must leave the tmux client where it
// is: --no-switch, or CAIRN_NO_SWITCH=1, which agent panes export so that
// a tool running cairn never moves the user.
func noSwitch(cmd *cobra.Command) bool {
	if os.Getenv(agents.NoSwitchEnv) == "1" {
		return true
	}
	ns, _ := cmd.Flags().GetBool("no-switch")
	return ns
}

// checkSwitchable fails when the tmux client this runs in is not on
// cairn's server, so that the switch could not happen; callers check it
// before they create anything.
func checkSwitchable(cmd *cobra.Command) error {
	here := tmuxClientSocket()
	drv, err := newDriver(socketName(cmd))
	if err == nil {
		var same bool
		if same, err = onServerOf(ctxOf(cmd), drv, here); err == nil && same {
			return nil
		}
	}
	why := ""
	if err != nil {
		why = " (" + err.Error() + ")"
	}
	return fmt.Errorf("you are inside another tmux server (%s) than cairn's%s; nothing was created: run it with --no-switch, or from a pane of cairn's server", ui.SafeLine(here), ui.SafeLine(why))
}

// addSwitchFlags adds --no-switch and --client to a command that brings
// the tmux client to a conversation.
func addSwitchFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("no-switch", false, "leave the tmux client where it is (also when CAIRN_NO_SWITCH=1, as in agent panes)")
	cmd.Flags().String("client", "", "tmux client to switch (a key binding passes '#{client_name}'; default: the one this runs in)")
}

func newAgentsNewCmd() *cobra.Command {
	var name, project, taskRef, profileName, cwd, acctFlag string
	var now, refresh bool
	cmd := &cobra.Command{
		Use:   "new <tool>",
		Short: "Start a new conversation in a window of its own in a project",
		Example: "  cairn agent new claude\n" +
			"  cairn agent new codex --project api --name \"fix login\"\n" +
			"  bind -n M-u run-shell -b -c \"#{pane_current_path}\" \"cairn agent new claude --client '#{client_name}' >/dev/null\"",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			a, ok := e.adapter(args[0])
			if !ok {
				names := make([]string, 0, len(e.adapters))
				for n := range e.adapters {
					names = append(names, n)
				}
				sort.Strings(names)
				return fmt.Errorf("unknown tool %q (one of: %s)", args[0], strings.Join(names, ", "))
			}
			ws, err := loadWorkspace()
			if err != nil {
				return err
			}
			manual := project != "" // an explicit project is never re-derived
			var tk task.Task
			if taskRef != "" {
				ts, err := view.LoadTasks(envFor(e.dirs), cmd.ErrOrStderr())
				if err != nil {
					return err
				}
				if tk, err = task.Find(ts, taskRef); err != nil {
					return err
				}
				if project == "" {
					project = tk.Project
				} else if project != tk.Project {
					return fmt.Errorf("task %s belongs to project %s, not %s", tk.Slug, tk.Project, project)
				}
			}
			fromCwd := project == "" && cwd == ""
			p, err := projectFor(ws, project)
			if err != nil {
				return err
			}
			switch {
			case cwd == "" && tk.ID != "":
				cwd = tk.Repos[0].Repo
				if tk.Repos[0].Worktree != "" {
					cwd = tk.Repos[0].Worktree
				}
			case fromCwd:
				// The project came from here: the tool starts here too.
				cwd, err = os.Getwd()
			case cwd == "":
				cwd = p.Root
			default:
				cwd, err = filepath.Abs(cwd)
			}
			if err != nil {
				return err
			}
			if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() {
				return fmt.Errorf("working directory %s does not exist", cwd)
			}
			if err := checkConvName(name, true); err != nil {
				return err
			}
			if err := checkProfileFlag(profileName); err != nil {
				return err
			}
			setup, err := e.launchProfile(a, p, profileName, tk.Profile, "")
			if err != nil {
				return err
			}
			if err := checkRefreshFlag(acctFlag, refresh); err != nil {
				return err
			}
			if acctFlag == account.Auto {
				best, err := e.autoAccount(cmd, a, refresh)
				if err != nil {
					return err
				}
				acctFlag = best.Name
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), autoNote(best))
			}
			acct, err := e.launchAccount(a, p, acctFlag, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			inTmux := os.Getenv("TMUX") != ""
			switching := inTmux && !noSwitch(cmd)
			if inTmux && !cmd.Flags().Changed("now") {
				now = true
			}
			if switching {
				if err := checkSwitchable(cmd); err != nil {
					return err
				}
			}
			// The pane needs a usable tmux: without one nothing is recorded
			// (no conversation left "starting" that can never start).
			if err := probeTmux(cmd); err != nil {
				return err
			}
			t := time.Now().UTC()
			c := conv.Conversation{ID: conv.NewID(t, nil), Tool: a.Name, Account: acct, Name: name, Project: p.ID, ProjectManual: manual, Task: tk.ID,
				Cwd: cwd, Profile: profileName, Risk: len(setup.risky) > 0, State: conv.StateStarting, CreatedAt: t, LastActivityAt: t}
			if tk.ID != "" {
				c.Worktree, c.Branch = tk.Repos[0].Worktree, tk.Repos[0].Branch
			}
			if a.Capabilities.PreassignID {
				c.NativeID = agents.NewNativeID()
			}
			if c.Name == "" {
				c.Name = a.Name + "-" + strings.ToLower(c.ID[len(c.ID)-6:])
			}
			if err := e.store.Put(c); err != nil {
				return err
			}
			// Any later failure (the pane, the session) leaves the record
			// failed, never "starting".
			defer func() {
				if err != nil {
					_, _ = e.store.Update(c.ID, func(r *conv.Conversation) error {
						if r.State != conv.StateStarting {
							return conv.ErrNoChange
						}
						r.State = conv.StateFailed
						return nil
					})
				}
			}()
			if err := e.store.SeedCurated(c.ID); err != nil {
				return err
			}
			key, err := e.bind(cmd, c, nil, "agents.new", fmt.Sprintf("new agent %s (%s) in %s", c.Name, a.Name, p.ID))
			if err != nil {
				return err
			}
			if now {
				if err := agents.RequestStart(e.store, c.ID); err != nil {
					return err
				}
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "created agent %s (%s, %s) in %s, pane %s\n", ui.SafeLine(c.Name), c.ID, a.Name, p.ID, key)
			if acct != "" {
				_, _ = fmt.Fprintf(out, "account %s\n", acct)
			}
			setup.report(out, a.Name, p.ID)
			e.admitNew(out, cmd.ErrOrStderr(), c)
			if switching {
				// From a tmux client (a key binding, a shell): open the
				// session if needed and go to the new window.
				if _, err := applyProject(cmd, p.ID, true); err != nil {
					return err
				}
				return jumpToPane(cmd, p.ID, key)
			}
			// Inside tmux an immediate start opens the session too.
			running, err := applyProject(cmd, p.ID, inTmux && now)
			if err != nil {
				return err
			}
			if !running {
				_, _ = fmt.Fprintf(out, "the session of %s is not running; start it with: cairn open %s\n", p.ID, p.ID)
			} else if !now {
				_, _ = fmt.Fprintln(out, "the tool starts when you attach to the session (or use --now)")
				attachHint(out, socketName(cmd))
			} else if inTmux {
				_, _ = fmt.Fprintf(out, "go to it with: cairn agent open %s\n", c.ID)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "conversation name (default: <tool>-<id suffix>)")
	f.StringVar(&project, "project", "", "project (default: the one containing the current directory)")
	f.StringVar(&taskRef, "task", "", "task (id or slug): its project, worktree and window")
	f.StringVar(&profileName, "profile", "", "profile (default: the task's, else the project's default_profile; see: cairn agent profile ls)")
	f.StringVar(&cwd, "cwd", "", "working directory of the tool (default: the current directory when the project comes from it, else the project root)")
	f.BoolVar(&now, "now", false, "start the tool at once instead of on first attach (default inside tmux)")
	f.StringVar(&acctFlag, "account", "", "account to run on, or auto: the logged-in one with the most headroom (default: [agents.account] of the project, else of cairn.toml, else main; see: cairn account ls)")
	f.BoolVar(&refresh, "refresh", false, "with --account auto: ask every tool for its limits first (else the cache must be under 10 min old)")
	addSwitchFlags(cmd)
	return cmd
}

// probeTmux checks that the tmux server agent panes go to can be used:
// tmux installed and its socket reachable (a missing server is fine: it is
// started). A seam for tests.
var probeTmux = func(cmd *cobra.Command) error {
	e, err := viewEnv(cmd)
	if err != nil {
		return err
	}
	drv, err := newDriver(e.Socket)
	if err != nil {
		return err
	}
	_, err = drv.Snapshot(ctxOf(cmd))
	return err
}

// checkConvName rejects names a tool could misread: control characters,
// and a leading "-" (names are passed in tool argv, e.g. --name {name}).
func checkConvName(name string, emptyOK bool) error {
	switch {
	case name == "" && !emptyOK:
		return errors.New("the name must not be empty")
	case hasControlChars(name):
		return errors.New("the name must not contain control characters")
	case strings.HasPrefix(name, "-"):
		return fmt.Errorf("the name %q must not start with \"-\"", name)
	}
	return nil
}

func hasControlChars(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0
}

func newAgentsResumeCmd() *cobra.Command {
	var cwdFlag string
	cmd := &cobra.Command{
		Use:   "resume <id|name> [--cwd DIR]",
		Short: "Jump to a conversation's pane, opening one (and unarchiving) if needed",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			c, err := e.resolve(args[0])
			if err != nil {
				return err
			}
			ws, err := loadWorkspace()
			if err != nil {
				return err
			}
			// Resumed: read for Needs you (a lost mark only shows it again).
			_ = view.MarkSeen(e.store.Root, e.dirs, c.ID, time.Now())
			here := ""
			if c.Project == "" || cwdFlag != "" {
				dir, err := resumeDir(cwdFlag, c.Cwd, e.dirs.Home)
				if err != nil {
					return err
				}
				if p, ok := projectOfDir(ws, dir); ok && c.Project == "" {
					// Attach: the conversation now belongs to the project.
					if c, err = e.store.Update(c.ID, func(r *conv.Conversation) error {
						r.Project, r.Cwd = p.ID, dir
						// Its own directory (the TUI resuming outside tmux)
						// is no choice of the user's.
						r.ProjectManual = r.ProjectManual || cwdFlag != "" && dir != c.Cwd
						return nil
					}); err != nil {
						return err
					}
					// An overlay that holds a project (an import moved it)
					// would hide the attach.
					if _, ok, err := e.store.ReadCurated(c.ID); err == nil && ok {
						_ = e.store.UpdateCurated(c.ID, func(cu *conv.Curated) bool {
							if cu.Project == nil {
								return false
							}
							cu.Project = &p.ID
							return true
						})
					}
				} else {
					here = dir // this resume only; the record keeps its directory
				}
			}
			var extra []fileEdit
			relEdit := func() {}
			if c.ArchivedAt != nil {
				// Un-archiving writes the overlay: under the edit lock
				// from its read to its write.
				if relEdit, err = e.lockEdit(); err != nil {
					return err
				}
				defer relEdit()
				ce, err := e.curatedEdit(c.ID, func(cu *conv.Curated) { cu.ArchivedAt = nil })
				if err != nil {
					return err
				}
				extra = append(extra, ce)
			}
			summary := "resume agent " + convTitle(c)
			if here != "" {
				if err := commitEdits(e.dirs, "agents.resume", summary, extra); err != nil {
					return err
				}
				relEdit()
				out := cmd.OutOrStdout()
				where := "here"
				if os.Getenv("TMUX") != "" {
					where = "in a new tmux window"
				}
				if c.Project == "" {
					_, _ = fmt.Fprintf(out, "%s has no project: resuming it %s in %s.\n"+
						"To give it one: cairn project add <id> --root <dir> (a root holding %s), then cairn agent open %s --cwd <dir in it>\n",
						convTitle(c), where, ui.SafeLine(here), ui.SafeLine(here), c.ID)
				} else {
					_, _ = fmt.Fprintf(out, "resuming %s %s in %s (its directory stays %s)\n",
						convTitle(c), where, ui.SafeLine(here), ui.SafeLine(c.Cwd))
				}
				return resumeHere(cmd, e, c, here)
			}
			p, key, bound := view.BindingOf(ws, c.ID)
			if bound {
				if err := commitEdits(e.dirs, "agents.resume", summary, extra); err != nil {
					return err
				}
			} else {
				if p, err = ws.RequireProject(c.Project); err != nil {
					return err
				}
				if key, err = e.bind(cmd, c, extra, "agents.resume", summary); err != nil {
					return err
				}
			}
			relEdit()
			// Start at once unless the tool already runs in its pane.
			if rel, err := e.notRunning(c); err == nil {
				rel()
				e.admitNew(cmd.OutOrStdout(), cmd.ErrOrStderr(), c)
				if err := agents.RequestStart(e.store, c.ID); err != nil {
					return err
				}
			}
			if _, err := applyProject(cmd, p.ID, true); err != nil {
				return err
			}
			if noSwitch(cmd) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "resumed %s in pane %s; go to it with: cairn agent open %s\n", convTitle(c), key, c.ID)
				return nil
			}
			return jumpToPane(cmd, p.ID, key)
		},
	}
	addSwitchFlags(cmd)
	cmd.Flags().StringVar(&cwdFlag, "cwd", "", "directory to resume in (a conversation without a project; inside a project's root it attaches it)")
	return cmd
}

// resumeDir is where a conversation is resumed: flag (made absolute; it
// must be a directory), else its known directory if it still is one, else
// home.
func resumeDir(flag, known, home string) (string, error) {
	isDir := func(d string) bool { fi, err := os.Stat(d); return err == nil && fi.IsDir() }
	if flag != "" {
		d, err := filepath.Abs(flag)
		if err != nil {
			return "", err
		}
		if !isDir(d) {
			return "", fmt.Errorf("--cwd %s is not a directory", ui.SafeLine(d))
		}
		return d, nil
	}
	if known != "" && filepath.IsAbs(known) && isDir(known) {
		return known, nil
	}
	return home, nil
}

// resumeHere resumes c in dir outside its project's panes: inside tmux
// ($TMUX set) in a new window of the current session running the pane
// wrapper, otherwise the wrapper runs in this terminal. Either way the tool
// keeps cairn's locks, state and hooks.
func resumeHere(cmd *cobra.Command, e *agentsEnv, c conv.Conversation, dir string) error {
	if err := agents.RequestStart(e.store, c.ID); err != nil {
		return err
	}
	if os.Getenv("TMUX") != "" {
		// -c is expanded as a format; the command's argv only needs a
		// trailing ';' escaped (as internal/tmux does for panes).
		argv := []string{"new-window", "-c", tmux.EscFormat(dir), "--"}
		if noSwitch(cmd) {
			argv = []string{"new-window", "-d", "-c", tmux.EscFormat(dir), "--"}
		}
		for _, a := range []string{agentSelf(), "agents", "pane", c.ID, "--now", "--dir", dir} {
			argv = append(argv, tmux.EscSemi(a))
		}
		if out, err := exec.CommandContext(cmd.Context(), "tmux", argv...).CombinedOutput(); err != nil {
			return fmt.Errorf("tmux new-window: %v: %s", err, ui.SafeLine(strings.TrimSpace(string(out))))
		}
		return nil
	}
	pc := newAgentsPaneCmd()
	pc.SetIn(cmd.InOrStdin())
	pc.SetOut(cmd.OutOrStdout())
	pc.SetErr(cmd.ErrOrStderr())
	pc.SetContext(cmd.Context())
	for k, v := range map[string]string{"now": "true", "dir": dir} {
		if err := pc.Flags().Set(k, v); err != nil {
			return err
		}
	}
	return pc.RunE(pc, []string{c.ID})
}

func newAgentsLsCmd() *cobra.Command {
	var f conv.Filter
	var asJSON, all, ids, open, important, withCtx bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List conversations, newest first",
		Example: "  cairn agent ls\n" +
			"  cairn agent ls --project api --open\n" +
			"  cairn agent ls --ctx",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			if all {
				f.Archived = true
			}
			if err := firstOpenImport(cmd, e, asJSON); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				rows, err := view.ConversationsCtx(ctxOf(cmd), envFor(e.dirs), f, withCtx)
				if err != nil {
					return err
				}
				return writeJSON(out, rows)
			}
			cs, err := e.store.List(f)
			if err != nil {
				return err
			}
			titles := view.ConvTitles(envFor(e.dirs), cs)
			at := func(c conv.Conversation) time.Time {
				if ti, ok := titles[c.ID]; ok {
					return ti.LastActive
				}
				return c.LastActivityAt
			}
			shown := cs[:0]
			for _, c := range cs {
				marked := open && conv.Open(c) || important && conv.Important(c)
				if (open || important) && !marked {
					continue
				}
				if all || !titles[c.ID].NoPrompt || liveState(c.State) {
					shown = append(shown, c)
				}
			}
			sort.SliceStable(shown, func(i, j int) bool { return at(shown[i]).After(at(shown[j])) })
			if len(shown) == 0 {
				_, _ = fmt.Fprintln(out, "no conversations")
				return nil
			}
			st, styled := styleFor(out)
			idCol := func(s string) string {
				if ids {
					return ui.Pad(s, 26) + " "
				}
				return ""
			}
			env := envFor(e.dirs)
			states := make(map[string]string, len(shown))
			for _, c := range shown {
				states[c.ID] = view.ConvState(e.store, c)
			}
			observed := view.ObservedStates(ctxOf(cmd), env, shown, states, titles, time.Now())
			var ctxs map[string]view.ConvCtx
			ctxCol := func(_ view.ConvCtx, s string) string { return "" }
			if withCtx {
				ctxs = view.ConvCtxs(env, shown, titles)
				ctxCol = func(x view.ConvCtx, s string) string {
					if s == "" {
						s = ui.Pad(x.CtxCell(), 4) + " " + ui.Pad(x.CompactCell(), 3)
						if styled && x.Tone() == view.ToneCrit {
							s = st.Red(s)
						} else if styled && x.Tone() == view.ToneWarn {
							s = st.Yellow(s)
						}
					}
					return s + " "
				}
			}
			head := fmt.Sprintf("     %s%s %s %s %s %s%s", idCol("ID"), ui.Pad("NAME", 40), ui.Pad("TOOL", 8),
				ui.Pad("PROJECT", 14), ui.Pad("STATE", 9), ctxCol(view.ConvCtx{}, "CTX  ⟲  "), "AGE")
			if styled {
				head = st.Dim(head)
			}
			_, _ = fmt.Fprintln(out, head)
			now := time.Now()
			for _, c := range shown {
				state := c.State
				if c.ArchivedAt != nil {
					state = conv.StateArchived
				}
				if o := observed[c.ID]; o != "" {
					state = "~" + o // observed from a process started by hand
				}
				badge := ui.Pad(profile.Badge(c.Risk), 1)
				if styled && c.Risk {
					badge = st.Yellow(badge)
				}
				name := view.ConvLabel(c, titles[c.ID].Title)
				age := "-"
				if t := at(c); !t.IsZero() {
					age = view.Age(now.Sub(t))
				}
				_, _ = fmt.Fprintf(out, "%s %s %s%s %s %s %s %s%s\n", badge, ui.Pad(conv.MarkGlyph(c), 2), idCol(c.ID), ui.Pad(ui.Truncate(name, 40), 40), ui.Pad(ui.SafeLine(c.Tool), 8),
					ui.Pad(ui.SafeLine(c.Project), 14), ui.Pad(state, 9), ctxCol(ctxs[c.ID], ""), age)
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.Project, "project", "", "only this project")
	fl.StringVar(&f.Task, "task", "", "only this task")
	fl.StringVar(&f.Tool, "tool", "", "only this tool")
	fl.StringVar(&f.State, "state", "", "only this state")
	fl.StringVar(&f.Tag, "tag", "", "only conversations with this tag")
	fl.BoolVar(&f.Archived, "archived", false, "include archived conversations")
	fl.BoolVar(&all, "all", false, "include archived conversations and those without a user prompt")
	fl.BoolVar(&ids, "ids", false, "show the id column")
	fl.BoolVar(&open, "open", false, "only conversations marked open")
	fl.BoolVar(&important, "important", false, "only conversations marked important")
	fl.BoolVar(&withCtx, "ctx", false, "show context use (CTX: last input / model window) and compactions (⟲)")
	fl.BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// liveState reports whether a conversation in state s has a running or
// queued tool: it is listed even before its first prompt.
func liveState(s string) bool {
	switch s {
	case conv.StateStarting, conv.StateWorking, conv.StateWaiting, conv.StateQueued:
		return true
	}
	return false
}

// locateTranscript is the transcript file of c: its transcript_ref, else
// the adapter's history.locator with the native id (exactly one match).
func (e *agentsEnv) locateTranscript(c conv.Conversation) (string, error) {
	a, _ := e.adapter(c.Tool)
	return view.LocateTranscript(envFor(e.dirs), a, c)
}

func newAgentsShowCmd() *cobra.Command {
	var tail int
	var asJSON, compaction bool
	cmd := &cobra.Command{
		Use:   "show <id|name>",
		Short: "Show the last lines of a conversation's transcript (redacted)",
		Example: "  cairn agent show api-fix\n" +
			"  cairn agent show api-fix --compaction",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if tail < 1 || tail > view.MaxTailLines {
				return fmt.Errorf("--tail must be 1..%d", view.MaxTailLines)
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			c, err := e.resolve(args[0])
			if err != nil {
				return err
			}
			a, _ := e.adapter(c.Tool)
			if compaction {
				return showCompaction(cmd.OutOrStdout(), e, a, c, asJSON)
			}
			tj, err := view.TranscriptTail(envFor(e.dirs), a, c, tail)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, tj)
			}
			if tj.Note != "" {
				_, _ = fmt.Fprintln(out, tj.Note)
			}
			for _, l := range tj.Lines {
				_, _ = fmt.Fprintf(out, "%s  %s\n", l.Role, l.Text)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&tail, "tail", view.DefaultTailLines, "number of lines (1..200)")
	cmd.Flags().BoolVar(&compaction, "compaction", false, "show the last compaction summary instead (redacted, read-only)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// compactionJSON is cairn agent show --compaction --json.
type compactionJSON struct {
	ID          string     `json:"id"`
	Compactions int        `json:"compactions"`
	LastCompact *time.Time `json:"last_compact,omitempty"`
	Summary     string     `json:"summary"`
}

// showCompaction prints the last compaction summary of c's transcript
// (spec v3 §8.4: the detail shows it read-only), redacted, each line made
// safe.
func showCompaction(out io.Writer, e *agentsEnv, a adapter.Adapter, c conv.Conversation, asJSON bool) error {
	env := envFor(e.dirs)
	cs := []conv.Conversation{c}
	x := view.ConvCtxs(env, cs, view.ConvTitles(env, cs))[c.ID]
	sum, err := index.CtxSummary(x.Path, a.History.Parser, x.SummaryAt, a.History.SecretFields)
	if err != nil {
		return fmt.Errorf("reading the transcript of %s: %s", convTitle(c), ui.SafeLine(err.Error()))
	}
	var lines []string
	for _, l := range strings.Split(sum, "\n") {
		lines = append(lines, ui.SafeLine(l))
	}
	sum = strings.TrimSpace(strings.Join(lines, "\n"))
	if asJSON {
		j := compactionJSON{ID: c.ID, Compactions: x.Compactions, Summary: sum}
		if !x.LastCompact.IsZero() {
			j.LastCompact = &x.LastCompact
		}
		return writeJSON(out, j)
	}
	if sum == "" {
		_, _ = fmt.Fprintf(out, "no compaction summary for %s (%d compactions)\n", ui.SafeLine(convTitle(c)), x.Compactions)
		return nil
	}
	_, _ = fmt.Fprintf(out, "compaction %d of %s, %s:\n%s\n", x.Compactions, ui.SafeLine(convTitle(c)),
		x.LastCompact.Local().Format("2006-01-02 15:04"), sum)
	return nil
}

func newAgentsNameCmd() *cobra.Command {
	var purpose string
	var apply bool
	var revs []string
	cmd := &cobra.Command{
		Use:   "name <id> [<name>]",
		Short: "Name a conversation; without a name, suggest one from its first prompt",
		Example: "  cairn agent name 01J9 \"fix login\"\n" +
			"  cairn agent name 01J9",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			cs, release, err := e.lockResolve(args[:1], revs)
			if err != nil {
				return err
			}
			defer release()
			c := cs[0]
			out := cmd.OutOrStdout()
			name, setPurpose := "", cmd.Flags().Changed("purpose")
			if len(args) == 2 {
				name = strings.TrimSpace(args[1])
			} else {
				path, err := e.locateTranscript(c)
				if err != nil {
					return err
				}
				prompt, err := agents.FirstPrompt(path)
				if err != nil {
					return fmt.Errorf("%s: %w", ui.SafeLine(path), err)
				}
				// The prompt is untrusted transcript text: no control
				// sequences reach the terminal or the record.
				sname, spurpose := agents.SuggestName(ui.SafeLine(prompt))
				if sname == "" {
					return errors.New("no name could be suggested from the first prompt")
				}
				name = sname
				if !setPurpose {
					purpose, setPurpose = spurpose, true
				}
				_, _ = fmt.Fprintf(out, "suggested name: %s\npurpose: %s\n", name, purpose)
				if !apply {
					_, _ = fmt.Fprintf(out, "apply with: cairn agent name %s --apply\n", c.ID)
					return nil
				}
			}
			if err := checkConvName(name, false); err != nil {
				return err
			}
			if hasControlChars(purpose) {
				return errors.New("the purpose must not contain control characters")
			}
			ce, err := e.curatedEdit(c.ID, func(cu *conv.Curated) {
				cu.Name = name
				if setPurpose {
					cu.Purpose = purpose
				}
			})
			if err != nil {
				return err
			}
			unlock, err := lockApply(cmd)
			if err != nil {
				return err
			}
			defer unlock()
			edits, project, window, err := e.renameWindowEdit(cmd, c, name)
			if err != nil {
				return err
			}
			if err := commitEdits(e.dirs, "agents.name", fmt.Sprintf("name agent %s: %s", c.ID, name), append([]fileEdit{ce}, edits...)); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "named %s: %s\n", c.ID, name)
			if window != "" {
				if d, err := newDriver(socketName(cmd)); err == nil {
					_ = renameLiveWindow(ctxOf(cmd), d, project, window, workspace.ConvWindowMark+convLabel(conv.Conversation{Name: name}))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&purpose, "purpose", "", "one-line purpose")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply the suggested name")
	addExpectRev(cmd, &revs)
	return cmd
}

func newAgentsTagCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tag <id> +tag -tag ...",
		Short: "Add (+tag or tag) and remove (-tag) tags",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			c, err := e.resolve(args[0])
			if err != nil {
				return err
			}
			type op struct {
				add bool
				tag string
			}
			var ops []op
			for _, a := range args[1:] {
				o := op{add: true, tag: a}
				switch {
				case strings.HasPrefix(a, "+"):
					o.tag = a[1:]
				case strings.HasPrefix(a, "-"):
					o = op{add: false, tag: a[1:]}
				}
				if o.tag == "" || strings.ContainsAny(o.tag, ",") || strings.IndexFunc(o.tag, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 {
					return fmt.Errorf("invalid tag %q: no spaces, commas or control characters", a)
				}
				ops = append(ops, o)
			}
			var tags []string
			release, err := e.lockEdit()
			if err != nil {
				return err
			}
			defer release()
			ce, err := e.curatedEdit(c.ID, func(cu *conv.Curated) {
				for _, o := range ops {
					i := -1
					for j, t := range cu.Tags {
						if t == o.tag {
							i = j
						}
					}
					switch {
					case o.add && i < 0:
						cu.Tags = append(cu.Tags, o.tag)
					case !o.add && i >= 0:
						cu.Tags = append(cu.Tags[:i], cu.Tags[i+1:]...)
					}
				}
				tags = cu.Tags
			})
			if err != nil {
				return err
			}
			if err := commitEdits(e.dirs, "agents.tag", fmt.Sprintf("tag agent %s: %s", c.ID, strings.Join(args[1:], " ")), []fileEdit{ce}); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", convTitle(c), strings.Join(tags, ", "))
			return nil
		},
	}
	// "-tag" after the id is an argument, not a flag.
	cmd.Flags().SetInterspersed(false)
	return cmd
}

// rawKeys returns a switch to single-key input when in is a terminal.
func rawKeys(in io.Reader) func() (restore func()) {
	f, ok := in.(*os.File)
	if !ok || !isTerminal(f) {
		return nil
	}
	return func() func() {
		fd := int(f.Fd())
		old, err := unix.IoctlGetTermios(fd, term.IoctlGetTermios)
		if err != nil {
			return func() {}
		}
		raw := *old
		raw.Lflag &^= unix.ICANON | unix.ECHO
		raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
		if unix.IoctlSetTermios(fd, term.IoctlSetTermios, &raw) != nil {
			return func() {}
		}
		return func() { _ = unix.IoctlSetTermios(fd, term.IoctlSetTermios, old) }
	}
}

func newAgentsPaneCmd() *cobra.Command {
	var now bool
	var dir string
	cmd := &cobra.Command{
		Use:    "pane <id>",
		Short:  "Run inside an agent pane: show the conversation and start its tool lazily",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			// Ctrl-C belongs to the tool: keep SIGINT caught for the whole
			// life of the wrapper so it never ends the pane (the tool gets
			// the default disposition back at exec).
			sigint := make(chan os.Signal, 1)
			signal.Notify(sigint, os.Interrupt)
			defer signal.Stop(sigint)
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			socketFile, _, _ := strings.Cut(os.Getenv("TMUX"), ",")
			paneID := os.Getenv("TMUX_PANE")
			drv := func() (wsDriver, error) {
				if socketFile != "" {
					return paneDriver(socketFile)
				}
				return newDriver(socketName(cmd))
			}
			env := agents.PaneEnv{
				Store:   e.store,
				Adapter: e.adapter,
				Attached: func(ctx context.Context) (bool, error) {
					if socketFile == "" || paneID == "" {
						return true, nil // not in tmux: the user is here
					}
					c := tmux.NewClient("")
					c.SocketFile = socketFile
					return c.SessionAttached(ctx, paneID)
				},
				Run:     runTool,
				Keys:    cmd.InOrStdin(),
				RawKeys: rawKeys(cmd.InOrStdin()),
				Out:     cmd.OutOrStdout(),
				Now:     now,
				Dir:     dir,
				Root:    wsRoot,
				Home:    e.dirs.Home,
				Runner:  agentRunner,
				Hooks: func(a adapter.Adapter, c conv.Conversation) ([]string, error) {
					return hooks.Inject(a, c.ID, agentSelf(), e.dirs, wsRoot)
				},
				Activity:    terminalActivity(cmd.InOrStdin()),
				ProfileArgs: e.paneProfileArgs(cmd.OutOrStdout()),
				Account:     e.paneAccount,
				Close: func(c conv.Conversation) error {
					return e.unbind(cmd, c, nil, "agents.close", "close agent pane of "+convTitle(c), drv)
				},
				Archive: func(c conv.Conversation) error {
					t := time.Now().UTC()
					var cur func(*conv.Curated)
					if _, ok, _ := e.store.Get(c.ID); ok {
						cur = func(cu *conv.Curated) { cu.ArchivedAt = &t }
					}
					return e.unbind(cmd, c, cur, "agents.archive", "archive agent "+convTitle(c), drv)
				},
			}
			q := agentQueue(e.dirs, e.store, cmd.OutOrStdout())
			env.Queue = &q
			err = agents.RunPane(ctx, env, args[0])
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&now, "now", false, "start the tool without waiting for a client")
	cmd.Flags().StringVar(&dir, "dir", "", "run the tool in this directory this time (the record keeps its own)")
	return cmd
}

// terminalActivity reports when the pane's terminal last showed output:
// the kernel moves a tty's modification time when it is written to (in
// steps of a few seconds), so no tmux call is needed. nil when in is not a
// terminal.
func terminalActivity(in io.Reader) func() (time.Time, error) {
	f, ok := in.(*os.File)
	if !ok || !isTerminal(f) {
		return nil
	}
	return func() (time.Time, error) {
		fi, err := f.Stat()
		if err != nil {
			return time.Time{}, err
		}
		return fi.ModTime(), nil
	}
}
