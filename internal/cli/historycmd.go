package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func openHistory() (history.Store, error) {
	return openHistoryCtx(context.Background())
}

// openHistoryCtx is openHistory whose lock waits end when ctx is done.
func openHistoryCtx(ctx context.Context) (history.Store, error) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return history.Store{}, err
	}
	return historyStoreCtx(ctx, dirs), nil
}

// safeField is a one-line field of an event as printed: redacted, then
// stripped of control characters.
func safeField(s string) string { return ui.SafeLine(index.Redact(s)) }

func newHistoryCmd() *cobra.Command {
	var n int
	var asJSON, showJSON bool
	cmd := &cobra.Command{
		Use:   "history",
		Short: "List recorded config changes (newest first)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := openHistory()
			if err != nil {
				return err
			}
			all, err := s.List(0)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), view.HistoryOf(all, n))
			}
			undone := history.UndoneIDs(all)
			out := cmd.OutOrStdout()
			st, styled := styleFor(out)
			if len(all) == 0 {
				_, _ = fmt.Fprintln(out, "no history yet")
				return nil
			}
			for i, e := range all {
				if n > 0 && i >= n {
					break
				}
				mark := ""
				if undone[e.ID] {
					mark = "  (undone)"
				}
				ts := e.TS.Local().Format("2006-01-02 15:04")
				if styled {
					_, _ = fmt.Fprintf(out, "%s  %s  %-16s %s%s\n", st.Bold(e.ID), st.Dim(ts), safeField(e.Kind), safeField(e.Summary), st.Dim(mark))
					continue
				}
				_, _ = fmt.Fprintf(out, "%s  %s  %-16s %s%s\n", e.ID, ts, safeField(e.Kind), safeField(e.Summary), mark)
			}
			return nil
		},
	}
	cmd.Flags().IntVarP(&n, "limit", "n", 20, "number of events to show (0 = all)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the events as JSON")
	show := &cobra.Command{
		Use:   "show <id>",
		Short: "Show the file changes of an event",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := openHistory()
			if err != nil {
				return err
			}
			e, err := s.Get(args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if showJSON {
				all, err := s.List(0)
				if err != nil {
					return err
				}
				return writeJSON(out, view.HistoryShowOf(e, history.UndoneIDs(all)[e.ID], view.LatestUndoable(all) == e.ID))
			}
			_, _ = fmt.Fprintf(out, "%s  %s  %s  %s\n", e.ID, e.TS.Local().Format("2006-01-02 15:04:05"), safeField(e.Kind), safeField(e.Summary))
			// Snapshots are byte-exact in the 0600 history file and may hold
			// the user's own tokens (in parts of a tool file cairn does not
			// own): they are only ever printed redacted. The path is cairn's
			// own record (still passed through SafeText).
			for _, f := range e.Files {
				_, _ = fmt.Fprint(out, ui.SafeText(history.RedactedDiff(f, index.Redact)))
			}
			return nil
		},
	}
	show.Flags().BoolVar(&showJSON, "json", false, "print the event and its redacted diffs as JSON")
	cmd.AddCommand(show, &cobra.Command{
		Use:   "restore <id>",
		Short: "Put the files of an event back to the state it produced",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := openHistoryCtx(ctxOf(cmd))
			if err != nil {
				return err
			}
			restoring, _ := s.Get(args[0])
			// A restore event has no per-entry ops: on a structured tool file
			// it is final. Say so before writing.
			if strings.HasPrefix(s.OriginKind(restoring), "config.") {
				if dirs, err := xdg.Resolve(os.Getenv); err == nil {
					he, ds, _ := hubHistoryEnv(dirs)
					if confighub.RestoreIsFinal(he, ds, restoring) {
						_, _ = fmt.Fprintln(cmd.OutOrStdout(), "note: this restore writes structured tool files whole; restore events on structured targets cannot be undone; re-apply the hub or restore the earlier event to go back")
					}
				}
			}
			unlock, err := lockWriters(cmd)
			if err != nil {
				return err
			}
			e, err := s.Restore(args[0])
			unlock()
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "restored (event %s): %s\n%s\n", e.ID, ui.SafeLine(e.Summary), nextStep(s.OriginKind(restoring)))
			afterLiveUndo(cmd, e, s.OriginKind(restoring))
			return syncDriftMarks(cmd, s, e, s.OriginKind(restoring))
		},
	})
	return cmd
}

// reportPartialUndo tells what an undo that did not finish cleanly did: the
// undone files, the recorded undo event, a failed native step and the
// targets left alone.
func reportPartialUndo(cmd *cobra.Command, id string, e history.Event, partial *history.PartialError, native *history.NativeError) {
	if e.ID != "" {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", safeField(e.Summary))
	}
	w := cmd.ErrOrStderr()
	if e.ID == "" && native != nil && partial == nil {
		_, _ = fmt.Fprintf(w, "event %s is not undone: the tool's own undo step failed: %s\n", id, safeField(native.Err.Error()))
		_, _ = fmt.Fprintf(w, "nothing was recorded; run cairn undo %s again once the tool works\n", id)
		return
	}
	_, _ = fmt.Fprintf(w, "event %s is only partly undone\n", id)
	for _, f := range e.Files {
		_, _ = fmt.Fprintf(w, "  undone: %s\n", ui.SafeLine(f.Path))
	}
	if e.ID != "" {
		_, _ = fmt.Fprintf(w, "the undo is recorded as event %s\n", e.ID)
	}
	if native != nil {
		_, _ = fmt.Fprintf(w, "the tool's own undo step failed: %s\n", safeField(native.Err.Error()))
	}
	if partial != nil && len(partial.Refused) > 0 {
		_, _ = fmt.Fprintln(w, "not undone:")
		for _, c := range partial.Refused {
			_, _ = fmt.Fprintf(w, "  %s\n", ui.SafeLine(c))
		}
	}
	if partial != nil && len(partial.Conflicts) > 0 {
		_, _ = fmt.Fprintln(w, "left alone because they changed after the event:")
		for _, c := range partial.Conflicts {
			_, _ = fmt.Fprintf(w, "  %s\n", safeField(c))
		}
	}
	_, _ = fmt.Fprintf(w, "See: cairn history show %s; to put a target back, use: cairn history restore <id>\n", id)
}

func newUndoCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "undo [<id>]",
		Short: "Undo a config change (the latest one by default)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := openHistoryCtx(ctxOf(cmd))
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			id := optionalArg(args)
			if id == "" {
				if err := newestDamaged(s); err != nil {
					return err
				}
				all, err := s.List(0)
				if err != nil {
					return err
				}
				if d := view.DamagedStop(all); d != "" {
					return fmt.Errorf("the next event to undo is damaged event %s, so nothing was undone; fix: cairn history lists the events, undo an older one by id: cairn undo <id>", d)
				}
				if id = view.LatestUndoable(all); id == "" {
					_, _ = fmt.Fprintln(out, "nothing to undo")
					return nil
				}
			}
			undoing, _ := s.Get(id)
			// Undoing an untrust (or a rm that revoked an approval) approves
			// again: never silently, and never off a terminal (approval is a
			// human act, spec 12).
			regrant := confighub.RegrantedByUndo(undoing)
			if len(regrant) > 0 {
				list := strings.Join(view.SafeAll(regrant), ", ")
				if !hubStdinTTY(cmd) {
					return fmt.Errorf("undoing event %s gives approvals back (%s): that needs a terminal; nothing was undone", id, list)
				}
				ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, "Undoing event "+id+" gives these approvals back: "+list+". Undo it?")
				if err != nil {
					return err
				}
				if !ok {
					return fmt.Errorf("not undone: event %s", id)
				}
			}
			unlock, err := lockWriters(cmd)
			if err != nil {
				return err
			}
			e, err := s.Undo(id)
			unlock()
			var partial *history.PartialError
			var native *history.NativeError
			isPartial, isNative := errors.As(err, &partial), errors.As(err, &native)
			switch {
			case isPartial || isNative:
				reportPartialUndo(cmd, id, e, partial, native)
				return &ExitError{Code: 1}
			case errors.Is(err, history.ErrAlreadyApplied):
				if force && undoing.Kind == "task.new" {
					afterTaskUndo(cmd, undoing, true)
					return nil
				}
				_, _ = fmt.Fprintf(out, "event %s is already undone; nothing to do\n", id)
				return nil
			case errors.Is(err, history.ErrConflict):
				w := cmd.ErrOrStderr()
				_, _ = fmt.Fprintf(w, "cannot undo event %s: %s\n", id, ui.SafeLine(err.Error()))
				_, _ = fmt.Fprintf(w, "The files changed after that event; nothing was written. See: cairn history show %s\n", id)
				_, _ = fmt.Fprintln(w, "To put back the state a recorded event produced, use: cairn history restore <id>")
				return &ExitError{Code: 1}
			case err != nil:
				return err
			}
			_, _ = fmt.Fprintf(out, "%s\n%s\n", ui.SafeLine(e.Summary), nextStep(s.OriginKind(undoing)))
			for _, k := range regrant {
				_, _ = fmt.Fprintf(out, "approval given back: %s\n", view.Safe(k))
			}
			if undoing.Kind == "task.new" {
				afterTaskUndo(cmd, undoing, force)
			}
			if undoing.Kind == "task.finish" {
				_, _ = fmt.Fprintln(out, "only the task's status is back: its merge, push or pull request is not undoable, and a removed worktree or branch is not restored")
			}
			if err := syncDriftMarks(cmd, s, e, s.OriginKind(undoing)); err != nil {
				return err
			}
			afterLiveUndo(cmd, e, s.OriginKind(undoing))
			if undoing.Kind == "adopt" && len(undoing.Files) == 1 {
				project := strings.TrimSuffix(filepath.Base(undoing.Files[0].Path), ".toml")
				_, _ = fmt.Fprintf(out, "markers on the live session remain; run: cairn project import --release %s\n", project)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "for a task new: also remove ignored files in its worktree (listed)")
	return cmd
}

// nextStep is the command that follows an undo or restore: the config hub's
// events are re-applied with cairn config apply, every other kind with
// cairn apply.
func nextStep(kind string) string {
	switch kind {
	case kindProjectRename:
		return "The live tmux session was renamed to match (when it runs)."
	case kindWindowRename:
		return "The live tmux window was renamed to match (when it runs)."
	}
	if strings.HasPrefix(kind, "config.") {
		return "To apply the hub again: cairn config apply   (config only; tmux was not changed)"
	}
	if strings.HasPrefix(kind, "agents.hooks.") {
		return "The tool's settings file is written; see: cairn agent hooks status"
	}
	if strings.HasPrefix(kind, "trash.") {
		return "The transcript is back in cairn's trash: cairn system trash ls"
	}
	return "Run: cairn sync   (config only; tmux was not changed)"
}

// newestDamaged refuses a bare undo when the newest history line cannot be
// read: undoing the newest readable event instead would undo an older one
// than the user meant.
func newestDamaged(s history.Store) error {
	d, err := s.Damaged()
	if err != nil {
		return err
	}
	if !d.Newest {
		return nil
	}
	return fmt.Errorf("the newest history event is damaged, so nothing was undone; fix: cairn history lists the events that remain, undo one of them by id: cairn undo <id> (cairn doctor reports the damaged lines)")
}
