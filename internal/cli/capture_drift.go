package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/adopt"
	"github.com/mrqwer/cairn/internal/capture"
	"github.com/mrqwer/cairn/internal/tmux"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/workspace"
)

// managedTarget returns the live session cairn capture <name> means when
// name is a managed project: the session marked with project id name, else
// the session named name when it is managed. ok is false otherwise (name is
// then an unmanaged session, or nothing).
func managedTarget(snap tmux.Snapshot, name string) (tmux.Session, bool) {
	for _, s := range snap.Sessions {
		if s.Key == name {
			return s, true
		}
	}
	if s, err := capture.Find(snap, name); err == nil && s.Key != "" {
		return s, true
	}
	return tmux.Session{}, false
}

// captureDrift is cairn capture on a managed session (spec §7, drift): it
// proposes adding the windows and panes made by hand to the project file;
// with write it marks them (adopt.Apply: only cairn's user options, each
// verified on a fresh snapshot, rolled back on failure), then writes the
// file as a text edit and records it in history. A failed write removes
// the markers again. tmux objects are never created, moved or killed.
func captureDrift(cmd *cobra.Command, drv wsDriver, snap tmux.Snapshot, s tmux.Session, write, force bool) error {
	id := s.Key
	ws, err := loadWorkspace()
	if err != nil {
		return err
	}
	def, ok := ws.Project(id)
	if !ok {
		return fmt.Errorf("tmux session %q carries the marker of project %s, which is not in the config; remove the markers with: cairn adopt --release %s",
			s.Name, id, id)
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
				"check the proposal (cairn capture %s) and re-run with --write --force to save it anyway", id)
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
		_, _ = fmt.Fprintf(out, "\n# keep it: cairn capture %s --write\n", id)
		return nil
	}
	if warn != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
	}
	ctx := ctxOf(cmd)
	if err := adopt.Apply(ctx, drv, snap, marks); err != nil {
		return err
	}
	err = ctx.Err()
	if err == nil {
		err = commitEdits(dirs, "capture", fmt.Sprintf("capture what was made by hand in session %s into project %s", s.Name, id), []fileEdit{f})
	}
	if err != nil {
		// History may have failed after the file was written: put the
		// file back, or apply would create the unmarked windows again.
		if rerr := f.put(f.before, f.beforeExists); rerr != nil {
			err = fmt.Errorf("%w; restoring %s failed: %v", err, path, rerr)
		}
		return undoDriftMarks(ctx, drv, marks, id, err)
	}
	_, _ = fmt.Fprintf(out, "\nmarked %s, %s\nwrote %s\nRun: cairn plan %s\n",
		ui.Plural(len(res.Project.Windows)-len(raw.Windows), "new window", "new windows"),
		ui.Plural(len(res.Mapping), "new pane", "new panes"), path, id)
	return nil
}

// newMarks drops the marks of objects that already carry a cairn marker
// (the session and the windows that only got panes): a failed capture
// must remove only the markers it set, never the session's own.
func newMarks(snap tmux.Snapshot, marks []adopt.Mark) []adopt.Mark {
	marked := map[string]bool{}
	for _, s := range snap.Sessions {
		marked[s.ID] = s.Key != ""
		for _, w := range s.Windows {
			marked[w.ID] = w.Key != ""
			for _, p := range w.Panes {
				marked[p.ID] = p.Key != ""
			}
		}
	}
	var out []adopt.Mark
	for _, m := range marks {
		if !marked[m.Target] {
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
		return fmt.Errorf("%w; removing the new markers failed (cairn plan %s lists them as not in the config): %v", cause, id, err)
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
	head := fmt.Sprintf("# cairn capture: made by hand in tmux session %q -> project %s (%s)", s.Name, id, path)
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
