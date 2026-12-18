package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/adopt"
	"github.com/mrqwer/cairn/v4/internal/capture"
	"github.com/mrqwer/cairn/v4/internal/history"
	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/workspace"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// managedTarget returns the live session cairn capture <name> means when
// name is a managed project: the session marked with project id name, else
// the session named name when it is managed. ok is false otherwise (name is
// then an unmanaged session, or nothing). A configured project id always
// means that project: with no live session of its own, err says so rather
// than another project's session of that name being picked.
func managedTarget(snap tmux.Snapshot, name string, configured bool) (tmux.Session, bool, error) {
	for _, s := range snap.Sessions {
		if s.Key == name {
			return s, true, nil
		}
	}
	if configured {
		return tmux.Session{}, false, fmt.Errorf("project %s has no live tmux session; start it with: cairn sync", name)
	}
	if s, err := capture.Find(snap, name); err == nil && s.Key != "" {
		return s, true, nil
	}
	return tmux.Session{}, false, nil
}

// kindCaptureDrift is the history kind of a drift capture; its Ops are a
// driftOps, so undo can take the markers back and restore set them again.
const kindCaptureDrift = "capture.drift"

// driftOps records the markers a drift capture set.
type driftOps struct {
	Project   string      `json:"project"`
	SessionID string      `json:"session_id"`
	Session   string      `json:"session"`
	Marks     []driftMark `json:"marks"`
}

type driftMark struct {
	Scope  string `json:"scope"`
	Target string `json:"target"`
	Name   string `json:"name"`
	Value  string `json:"value"`
	// Window is the tmux window a pane mark's pane was in.
	Window string `json:"window,omitempty"`
}

func (o driftOps) marks() []adopt.Mark {
	out := make([]adopt.Mark, 0, len(o.Marks))
	for _, m := range o.Marks {
		out = append(out, adopt.Mark{Scope: m.Scope, Target: m.Target, Name: m.Name, Value: m.Value})
	}
	return out
}

// captureDrift is cairn capture on a managed session (spec §7, drift): it
// proposes adding the windows and panes made by hand to the project file;
// with write it marks them (adopt.Apply: only cairn's user options, each
// verified on a fresh snapshot, rolled back on failure), then writes the
// file as a text edit and records it in history. A failed write removes
// the markers again. tmux objects are never created, moved or killed.
func captureDrift(cmd *cobra.Command, drv wsDriver, snap tmux.Snapshot, s tmux.Session, write, force, yes bool) error {
	id := s.Key
	ws, err := loadWorkspace()
	if err != nil {
		return err
	}
	def, ok := ws.Project(id)
	if !ok {
		return fmt.Errorf("tmux session %q carries the marker of project %s, which is not in the config; remove the markers with: cairn project import --release %s",
			s.Name, id, id)
	}
	// Renames are kept first (their own event), then what was made by hand.
	renamed, renamedRev, err := keepRenames(cmd, id, write, yes)
	if err != nil {
		return err
	}
	dirs, path, before, err := readProjectFile(id, write)
	if err != nil {
		return err
	}
	raw, err := workspace.Decode(before)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	isIdle := func(pid int) bool {
		ok, err := drv.PaneIdle(pid)
		return err == nil && ok
	}
	res, err := capture.Drift(raw, s, capture.Options{Root: def.Root, IsIdle: isIdle})
	if renamed > 0 && errors.Is(err, capture.ErrNothing) {
		if !write {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "\n# keep them: cairn project import %s --keep\n", id)
		}
		return nil
	}
	if err != nil {
		return err
	}
	notes := res.Notes
	if len(snap.Skipped) > 0 {
		note := skippedNote(snap.Skipped)
		warn := "warning: " + note
		if st, styled := styleFor(cmd.ErrOrStderr()); styled {
			warn = st.Red(warn)
		}
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
		if write && !force {
			return fmt.Errorf("refusing to write: tmux listed lines cairn could not parse, so windows or panes may be missing from the capture; "+
				"check the proposal (%s) and re-run with %s to save it anyway", printHint(cmd, id), forceHint(cmd))
		}
		notes = append([]string{note}, notes...)
	}
	f, warn, err := projectEdit(dirs, id, func(p *workspace.Project, before []byte) func(workspace.Project) ([]byte, bool) {
		orig := *p
		*p = res.Project
		return func(want workspace.Project) ([]byte, bool) { return driftText(before, orig, want) }
	})
	if err != nil {
		return err
	}
	marks := newMarks(snap, adopt.Markers(res))
	if err := adopt.Check(snap, marks); err != nil {
		return fmt.Errorf("cannot capture into project %s: %w", id, err)
	}
	out := cmd.OutOrStdout()
	newWin := map[string]bool{}
	for _, w := range res.Project.Windows[len(raw.Windows):] {
		newWin[w.Key] = true
	}
	var adds []string
	for _, r := range res.Mapping {
		if newWin[r.WindowKey] {
			adds = append(adds, fmt.Sprintf("window %s (tmux window %s) pane %d (tmux pane %s)", r.WindowKey, r.WindowID, r.Pane, r.PaneID))
		} else {
			adds = append(adds, fmt.Sprintf("pane %d of window %s (tmux pane %s)", r.Pane, r.WindowKey, r.PaneID))
		}
	}
	printDriftProposal(out, s, id, path, adds, f.before, f.after, notes)
	if !write {
		if viaImport(cmd) {
			_, _ = fmt.Fprintf(out, "\n# keep it: cairn project import %s --keep\n", id)
		} else {
			_, _ = fmt.Fprintf(out, "\n# keep it: cairn capture %s --write\n", id)
		}
		return nil
	}
	ctx := ctxOf(cmd)
	// On a terminal the proposal is a question (the ui hands the terminal
	// over for it); a script, or the web after its own preview, says --write.
	if !yes && interactive(cmd.InOrStdin()) {
		ok, err := ask(ctx, cmd.InOrStdin(), out, "Keep them in project "+id+"?")
		if err != nil {
			return err
		}
		if !ok {
			_, _ = fmt.Fprintln(out, "nothing changed")
			return nil
		}
	}
	unlock, err := lockApply(cmd)
	if err != nil {
		return err
	}
	defer unlock()
	if warn != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
	}
	// keepRenames checked the revision the UI showed and wrote the renames:
	// from then on the file must be what it wrote.
	revs := expectedRevs(cmd)
	if renamedRev != "" && revs != nil {
		revs = []string{renamedRev}
	}
	if err := checkProjectRev(id, revs); err != nil {
		return err
	}
	if now, err := wsRoot.ReadFile(path); err != nil || string(now) != string(f.before) {
		return fmt.Errorf("%s changed while the proposal was shown; nothing was written, run cairn project import %s --print again", path, id)
	}
	if err := adopt.Apply(ctx, drv, snap, marks); err != nil {
		return err
	}
	err = ctx.Err()
	if err == nil {
		err = writeDrift(dirs, f, s, id, marks, res.Mapping)
	}
	if err != nil {
		// History may have failed after the file was written: put the
		// file back, or apply would create the unmarked windows again.
		if rerr := f.put(f.before, f.beforeExists); rerr != nil {
			err = fmt.Errorf("%w; restoring %s failed: %v", err, path, rerr)
		}
		return undoDriftMarks(ctx, drv, marks, id, err)
	}
	_, _ = fmt.Fprintf(out, "\nmarked %s, %s\nwrote %s\nRun: cairn sync --plan %s\n",
		ui.Plural(len(res.Project.Windows)-len(raw.Windows), "new window", "new windows"),
		ui.Plural(len(res.Mapping), "new pane", "new panes"), path, id)
	return nil
}

// writeDrift writes the project file and records it with the markers set
// (driftOps), so undo can remove exactly those.
func writeDrift(dirs xdg.Dirs, f fileEdit, s tmux.Session, id string, marks []adopt.Mark, mapping []capture.PaneRef) error {
	o := driftOps{Project: id, SessionID: s.ID, Session: s.Name, Marks: []driftMark{}}
	window := map[string]string{}
	for _, r := range mapping {
		window[r.PaneID] = r.WindowID
	}
	for _, m := range marks {
		dm := driftMark{Scope: m.Scope, Target: m.Target, Name: m.Name, Value: m.Value}
		if m.Scope == "pane" {
			dm.Window = window[m.Target]
		}
		o.Marks = append(o.Marks, dm)
	}
	ops, err := json.Marshal(o)
	if err != nil {
		return err
	}
	if err := f.put(f.after, f.afterExists); err != nil {
		return fmt.Errorf("write %s: %w", f.path, err)
	}
	if _, err := historyStore(dirs).AppendOps(kindCaptureDrift, fmt.Sprintf("capture what was made by hand in session %s into project %s", s.Name, id),
		[]history.FileChange{{Path: f.path, Before: f.before, After: f.after, BeforeExists: f.beforeExists, AfterExists: f.afterExists}}, ops); err != nil {
		return fmt.Errorf("changes written but not recorded in history: %w", err)
	}
	return nil
}

// driftOpsOf decodes the markers a capture.drift event set.
func driftOpsOf(e history.Event) (driftOps, error) {
	var o driftOps
	if err := json.Unmarshal(e.Ops, &o); err != nil {
		return o, fmt.Errorf("event %s: cannot read the markers it set: %w", e.ID, err)
	}
	return o, nil
}

// syncDriftMarks keeps the markers of drift captures in line with the
// config after an undo or a restore (e, the event that was just recorded):
// for every capture.drift event on a file e wrote, each marker it set is
// set again when its window (and pane) is in the file now, and removed when
// it is not. Undo, redo (undo of the undo) and restore of any event are
// thus covered alike. Marks are only set in the recorded session (same id,
// name and project marker) on objects that carry no other marker
// (adopt.Check), and only removed while they carry the recorded value.
// origin is the kind of the event e reverts or restores: for a capture, a
// marker that is on no object of this tmux server is said so.
func syncDriftMarks(cmd *cobra.Command, s history.Store, e history.Event, origin string) error {
	written := map[string]bool{}
	for _, f := range e.Files {
		written[f.Path] = true
	}
	all, err := s.List(0)
	if err != nil {
		return err
	}
	type capt struct {
		o       driftOps
		set     []adopt.Mark
		setWin  []string // the recorded window of each set mark (panes)
		removed []adopt.Mark
	}
	var caps []capt
	for _, ev := range all {
		if ev.Kind != kindCaptureDrift || len(ev.Files) != 1 || !written[ev.Files[0].Path] {
			continue
		}
		o, err := driftOpsOf(ev)
		if err != nil {
			return err
		}
		var cur *workspace.Project
		if data, err := wsRoot.ReadFile(ev.Files[0].Path); err == nil {
			if p, err := workspace.Decode(data); err == nil {
				cur = &p
			}
		}
		c := capt{o: o}
		for i, m := range o.marks() {
			if inConfig(cur, o.Project, m.Value) {
				c.set = append(c.set, m)
				c.setWin = append(c.setWin, o.Marks[i].Window)
			} else {
				c.removed = append(c.removed, m)
			}
		}
		caps = append(caps, c)
	}
	if len(caps) == 0 {
		return nil
	}
	drv, err := newDriver(socketName(cmd))
	if err != nil {
		return fmt.Errorf("the config is changed, but the markers of cairn project import could --print not be brought in line (%v); check with: cairn sync --plan --prune", err)
	}
	unlock, err := lockApply(cmd)
	if err != nil {
		return err
	}
	defer unlock()
	ctx := ctxOf(cmd)
	snap, err := drv.Snapshot(ctx)
	if err != nil {
		return err
	}
	key := liveKeys(snap)
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	removed, set, recorded := 0, 0, 0
	var errs []error
	for _, c := range caps {
		recorded += len(c.o.Marks)
		var gone []adopt.Mark
		for _, m := range c.removed {
			if key[m.Target] == m.Value {
				gone = append(gone, m)
			}
		}
		if err := adopt.Unmark(ctx, drv, gone); err != nil {
			errs = append(errs, err)
		} else {
			removed += len(gone)
		}
		live := false
		for _, ses := range snap.Sessions {
			live = live || (ses.ID == c.o.SessionID && ses.Name == c.o.Session && ses.Key == c.o.Project)
		}
		var todo []adopt.Mark
		for i, m := range c.set {
			if key[m.Target] == m.Value {
				continue
			}
			if !live {
				_, _ = fmt.Fprintf(errOut, "not marked: %s: session %s of project %s is gone\n", m, ui.SafeLine(c.o.Session), c.o.Project)
				continue
			}
			if why := remarkRefusal(snap, c.o, c.setWin[i], m, todo); why != "" {
				_, _ = fmt.Fprintf(errOut, "not marked: %s: %s\n", m, ui.SafeLine(why))
				continue
			}
			if err := adopt.Check(snap, []adopt.Mark{m}); err != nil {
				_, _ = fmt.Fprintf(errOut, "not marked: %s\n", ui.SafeLine(err.Error()))
				continue
			}
			todo = append(todo, m)
		}
		if err := adopt.Apply(ctx, drv, snap, todo); err != nil {
			errs = append(errs, err)
		} else {
			set += len(todo)
		}
	}
	if removed > 0 {
		_, _ = fmt.Fprintf(out, "removed %s cairn project import set --print; those windows and panes are made by hand again\n", ui.Plural(removed, "marker", "markers"))
	}
	if set > 0 {
		_, _ = fmt.Fprintf(out, "set %s again\n", ui.Plural(set, "marker", "markers"))
	}
	if removed == 0 && set == 0 && origin == kindCaptureDrift {
		_, _ = fmt.Fprintf(out, "none of the %d markers of cairn project import were --print found on this tmux server; nothing to change there\n", recorded)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("the config is changed, but bringing the markers of cairn project import in --print line failed: %w; check with: cairn sync --plan --prune", err)
	}
	return nil
}

// remarkRefusal says why mark m of capture o may not be set again on snap
// ("" when it may): the object must be in the recorded session (by id); a
// pane must be in its recorded window (older records: a window carrying, or
// about to receive in batch, "<project>/<window>"); and no other live
// object may carry m's value already. tmux keeps ids across move-window and
// reuses them after a server restart, so an id alone proves nothing.
func remarkRefusal(snap tmux.Snapshot, o driftOps, window string, m adopt.Mark, batch []adopt.Mark) string {
	var sess *tmux.Session
	var win *tmux.Window
	found := false
	for si := range snap.Sessions {
		ses := &snap.Sessions[si]
		for wi := range ses.Windows {
			w := &ses.Windows[wi]
			if m.Scope == "window" && w.ID == m.Target {
				sess, win, found = ses, w, true
			}
			for _, p := range w.Panes {
				if m.Scope == "pane" && p.ID == m.Target {
					sess, win, found = ses, w, true
				}
			}
		}
	}
	switch {
	case !found:
		return "it no longer exists"
	case sess.ID != o.SessionID:
		return fmt.Sprintf("it is now in session %s, not in session %s", sess.Name, o.Session)
	}
	if m.Scope == "pane" {
		winKey := m.Value[:max(strings.LastIndex(m.Value, "/"), 0)]
		ok := false
		switch {
		case window != "":
			ok = win.ID == window
		case win.Key == winKey:
			ok = true
		default:
			for _, b := range batch {
				ok = ok || (b.Scope == "window" && b.Target == win.ID && b.Value == winKey)
			}
		}
		if !ok {
			want := window
			if want == "" {
				want = winKey
			}
			return fmt.Sprintf("it is now in window %s, not in window %s", win.ID, want)
		}
	}
	for _, ses := range snap.Sessions {
		if ses.Key == m.Value && ses.ID != m.Target {
			return fmt.Sprintf("session %s already carries %s", ses.ID, m.Value)
		}
		for _, w := range ses.Windows {
			if w.Key == m.Value && w.ID != m.Target {
				return fmt.Sprintf("window %s already carries %s", w.ID, m.Value)
			}
			for _, p := range w.Panes {
				if p.Key == m.Value && p.ID != m.Target {
					return fmt.Sprintf("pane %s already carries %s", p.ID, m.Value)
				}
			}
		}
	}
	return ""
}

// inConfig reports whether marker value (of project id) names a window, or
// a pane position of a window, of p (nil: no file).
func inConfig(p *workspace.Project, id, value string) bool {
	if p == nil || p.ID != id {
		return false
	}
	rest, ok := strings.CutPrefix(value, id+"/")
	if !ok {
		return false
	}
	win, pos, isPane := strings.Cut(rest, "/")
	for _, w := range p.Windows {
		k := w.Key
		if k == "" {
			k, _ = workspace.TrySlug(w.Name)
		}
		if k != win {
			continue
		}
		if !isPane {
			return true
		}
		n, err := strconv.Atoi(pos)
		return err == nil && n >= 1 && n <= max(len(w.Panes), 1)
	}
	return false
}

// liveKeys maps every tmux object id of snap to its cairn marker.
func liveKeys(snap tmux.Snapshot) map[string]string {
	key := map[string]string{}
	for _, s := range snap.Sessions {
		key[s.ID] = s.Key
		for _, w := range s.Windows {
			key[w.ID] = w.Key
			for _, p := range w.Panes {
				key[p.ID] = p.Key
			}
		}
	}
	return key
}

// newMarks drops the marks that are already in place (the session's,
// and those of the windows that only got panes): a failed capture must
// remove only the markers it set. An object carrying another marker stays
// in, so adopt.Check refuses it.
func newMarks(snap tmux.Snapshot, marks []adopt.Mark) []adopt.Mark {
	key := liveKeys(snap)
	var out []adopt.Mark
	for _, m := range marks {
		if key[m.Target] != m.Value {
			out = append(out, m)
		}
	}
	return out
}

// undoDriftMarks removes the markers a failed drift capture set.
func undoDriftMarks(ctx context.Context, drv wsDriver, marks []adopt.Mark, id string, cause error) error {
	if errors.Is(cause, context.Canceled) {
		cause = fmt.Errorf("capture interrupted: %w", cause)
	}
	if err := adopt.Unmark(ctx, drv, marks); err != nil {
		return fmt.Errorf("%w; removing the new markers failed (cairn sync --plan %s lists them as not in the config): %v", cause, id, err)
	}
	return fmt.Errorf("%w; the new markers were removed again, nothing was captured", cause)
}

// driftText is before with the panes added to orig's windows inserted
// after each window's last pane and the new windows appended, rendered as
// workspace.Marshal renders them; ok only when it decodes to want.
func driftText(before []byte, orig, want workspace.Project) ([]byte, bool) {
	lines := strings.Split(string(before), "\n")
	ws, ok := windowsOf(scanBlocks(lines))
	if !ok || len(ws) != len(orig.Windows) || len(want.Windows) < len(orig.Windows) {
		return nil, false
	}
	for i := len(ws) - 1; i >= 0; i-- {
		n := len(orig.Windows[i].Panes)
		if len(want.Windows[i].Panes) == n {
			continue
		}
		body, ok := windowsText(want, want.Windows[i])
		if !ok {
			return nil, false
		}
		blocks := strings.Split(body, "\n[[windows.panes]]\n")[1:]
		if n == 0 || len(blocks) < n {
			return nil, false
		}
		var add []string
		for _, b := range blocks[n:] {
			add = append(add, "", "[[windows.panes]]")
			add = append(add, strings.Split(strings.TrimRight(b, "\n"), "\n")...)
		}
		lines = insertLines(lines, ws[i].end(), add)
	}
	if extra := want.Windows[len(orig.Windows):]; len(extra) > 0 {
		body, ok := windowsText(want, extra...)
		if !ok {
			return nil, false
		}
		for len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		lines = append(lines, strings.Split(strings.TrimRight(body, "\n"), "\n")...)
		lines = append(lines, "")
	}
	return accept(strings.Join(lines, "\n"), want)
}

// windowsText renders windows ws of p as workspace.Marshal does, from the
// first "[[windows]]" on (with the blank line before it).
func windowsText(p workspace.Project, ws ...workspace.Window) (string, bool) {
	data, err := workspace.Marshal(workspace.Project{ID: p.ID, Root: p.Root, Windows: ws})
	if err != nil {
		return "", false
	}
	i := strings.Index(string(data), "\n[[windows]]\n")
	if i < 0 {
		return "", false
	}
	return string(data[i:]), true
}

// printDriftProposal prints the lines capture adds to the project file
// ("+ " lines; the edit only inserts), then the notes. When the file had to
// be rewritten, the whole new file is shown.
func printDriftProposal(w io.Writer, s tmux.Session, id, path string, adds []string, before, after []byte, notes []string) {
	st, styled := styleFor(w)
	head := fmt.Sprintf("# cairn project import --print: made by hand in tmux session %q -> project %s (%s)", s.Name, id, path)
	if styled {
		head = st.Bold(head)
	}
	_, _ = fmt.Fprintln(w, head)
	for _, a := range adds {
		_, _ = fmt.Fprintln(w, "# adds "+ui.SafeLine(a))
	}
	_, _ = fmt.Fprintln(w)
	old := strings.Split(string(before), "\n")
	nu := strings.Split(string(after), "\n")
	j := 0
	for _, l := range nu {
		if j < len(old) && old[j] == l {
			j++
			continue
		}
		line := strings.TrimRight("+ "+l, " ")
		if styled {
			line = st.Green(line)
		}
		_, _ = fmt.Fprintln(w, line)
	}
	if j < len(old) {
		// Not a pure insertion: the file is rewritten; show it whole.
		_, _ = fmt.Fprintf(w, "# the file is rewritten (comments and formatting not kept):\n%s", after)
	}
	if len(notes) > 0 {
		_, _ = fmt.Fprintln(w)
	}
	for _, n := range notes {
		line := "# note: " + oneLine(n)
		if styled {
			line = st.Yellow(line)
		}
		_, _ = fmt.Fprintln(w, line)
	}
}
