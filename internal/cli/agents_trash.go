package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/trash"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Deleting conversations (spec §3.4, §10): agent rm touches only cairn's
// record (a tombstone: hidden, kept, so a later import skips it); only
// --purge, after a typed confirmation, touches the transcript, and moves
// it to cairn's trash, which nothing empties but cairn system trash empty.

// trashDir is cairn's trash: <state>/trash.
func trashDir(d xdg.Dirs) string { return filepath.Join(d.State, "trash") }

// trashNow is the clock of trash entries (a seam for tests).
var trashNow = time.Now

// trashedFile is one transcript an event moved, as its ops record it.
type trashedFile struct {
	Entry  string `json:"entry"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	// What the manifest said it belonged to: a file put back in the trash
	// keeps it.
	Conv  string `json:"conv,omitempty"`
	Tool  string `json:"tool,omitempty"`
	Title string `json:"title,omitempty"`
	Event string `json:"event,omitempty"`
}

// trashOps are the ops of agents.purge, trash.restore and trash.empty.
type trashOps struct {
	Trash []trashedFile `json:"trash"`
}

func trashOpsOf(its ...trash.Item) json.RawMessage {
	var o trashOps
	for _, it := range its {
		o.Trash = append(o.Trash, trashedFile{Entry: it.ID, Path: it.Path, SHA256: it.SHA256,
			Conv: it.Conv, Tool: it.Tool, Title: it.Title, Event: it.Event})
	}
	b, _ := json.Marshal(o) // strings only
	return b
}

func decodeTrashOps(e history.Event) (trashOps, error) {
	var o trashOps
	if err := json.Unmarshal(e.Ops, &o); err != nil || len(o.Trash) == 0 {
		return o, fmt.Errorf("event %s records no trashed transcript", e.ID)
	}
	return o, nil
}

// addTrashHooks makes the purge events undoable: undo puts the overlay
// and binding files back and moves the transcript back from the trash. A
// purge (or an undo of one) is never done again from history, and an
// emptied trash cannot be undone.
func addTrashHooks(h *history.Store, d xdg.Dirs) {
	h.UndoHooks["agents.purge"] = func(e history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		var plan history.UndoPlan
		o, err := decodeTrashOps(e)
		if err != nil {
			return plan, err
		}
		// Every transcript must be able to come back before anything is
		// written: a record back without its transcript would count as
		// undone and its transcript step would never run again.
		var errs []error
		for _, t := range o.Trash {
			if err := trash.Check(trashDir(d), t.Entry, t.Path, t.SHA256); err != nil {
				errs = append(errs, fmt.Errorf("%w (trash entry %s)", err, t.Entry))
			}
		}
		if len(errs) > 0 {
			return plan, fmt.Errorf("not undone: the transcript cannot come back, so the conversation stays removed: %w; "+
				"see cairn system trash ls", errors.Join(errs...))
		}
		for _, f := range e.Files {
			now, ok, err := cur(f.Path)
			if err != nil {
				return plan, err
			}
			switch {
			case ok == f.AfterExists && (!ok || string(now) == string(f.After)):
				plan.Files = append(plan.Files, history.FileChange{Path: f.Path, Before: now, BeforeExists: ok,
					After: f.Before, AfterExists: f.BeforeExists})
			case ok == f.BeforeExists && (!ok || string(now) == string(f.Before)):
			default:
				plan.Conflicts = append(plan.Conflicts, f.Path)
			}
		}
		plan.Ops = e.Ops
		plan.Native = func() error { return untrash(d, o) }
		return plan, nil
	}
	h.UndoHooks["trash.restore"] = func(e history.Event, _ func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		o, err := decodeTrashOps(e)
		if err != nil {
			return history.UndoPlan{}, err
		}
		// A conversation that is back (its purge undone) keeps its
		// transcript: moving it to the trash would leave it without one.
		var refused []string
		for _, t := range o.Trash {
			if t.Conv == "" {
				continue
			}
			if c, ok, err := agentStore(d).Get(t.Conv); err == nil && ok {
				refused = append(refused, fmt.Sprintf("the conversation %s is not removed, so its transcript %s stays (cairn agent rm %s --purge moves both)",
					convTitle(c), t.Path, c.ID))
			}
		}
		if len(refused) > 0 {
			return history.UndoPlan{Refused: refused}, nil
		}
		return history.UndoPlan{Ops: e.Ops, Native: func() error {
			var errs []error
			for _, t := range o.Trash {
				it := trash.Item{ID: t.Entry, Conv: t.Conv, Tool: t.Tool, Title: t.Title, Event: t.Event}
				if _, err := trash.Put(trashDir(d), t.Path, it, trashNow()); err != nil {
					errs = append(errs, fmt.Errorf("move %s back to the trash: %w", t.Path, err))
				}
			}
			return errors.Join(errs...)
		}}, nil
	}
	h.UndoHooks["trash.empty"] = func(history.Event, func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		return history.UndoPlan{Refused: []string{"emptying cairn's trash deleted those transcripts for good; it cannot be undone " +
			"(to undo an older event: cairn history, then cairn undo <id>)"}}, nil
	}
	refuse := func(history.Event) error {
		return errors.New("moving a transcript to the trash is not done again from history: run cairn agent rm <id> --purge")
	}
	h.RestoreChecks["agents.purge"] = refuse
	h.RestoreChecks["trash."] = func(history.Event) error {
		return errors.New("trash changes are not done again from history: use cairn system trash")
	}
}

// untrash moves the transcripts of a purge back. One whose entry is gone
// but whose content is back in place (cairn system trash restore) is done.
func untrash(d xdg.Dirs, o trashOps) error {
	var errs []error
	for _, t := range o.Trash {
		_, err := trash.Restore(trashDir(d), t.Entry)
		if errors.Is(err, trash.ErrNotFound) {
			if trash.Holds(t.Path, t.SHA256) {
				continue
			}
			err = fmt.Errorf("%s is no longer in cairn's trash (was it emptied?)", t.Path)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("transcript %s: %w (cairn system trash ls)", t.Path, err))
		}
	}
	return errors.Join(errs...)
}

// confirmWord is what a typed confirmation of c asks for: the end of its
// id, as agent ls labels an untitled conversation.
func confirmWord(c conv.Conversation) string {
	return strings.ToLower(c.ID[max(0, len(c.ID)-6):])
}

// typedConfirm asks for c's confirm word (or its whole id) on a terminal.
func typedConfirm(cmd *cobra.Command, c conv.Conversation) (bool, error) {
	word := confirmWord(c)
	line, err := askLine(ctxOf(cmd), cmd.InOrStdin(), cmd.OutOrStdout(), fmt.Sprintf("Type %s (the end of its id) to confirm: ", word))
	if err != nil {
		return false, err
	}
	got := strings.TrimSpace(line)
	return strings.EqualFold(got, word) || got == c.ID, nil
}

// purgeFiles are the files --purge moves for c: its transcript and the
// files its parser reads beside it (agy's transcript_full.jsonl).
func (e *agentsEnv) purgeFiles(c conv.Conversation) ([]string, error) {
	tpath, err := e.locateTranscript(c)
	if err != nil {
		return nil, err
	}
	files := []string{tpath}
	if a, ok := e.adapter(c.Tool); ok {
		if p, err := index.ParserFor(index.Parsers(), a.History.Parser); err == nil {
			if sp, ok := p.(index.SiblingParser); ok {
				for _, s := range sp.Siblings(tpath) {
					if fi, err := os.Lstat(s); err == nil && fi.Mode().IsRegular() {
						files = append(files, s)
					}
				}
			}
		}
	}
	return files, nil
}

// Seams of the in-use check of a purge.
var (
	transcriptOpenBy = procOpenBy
	purgeQuiet       = 10 * time.Second
)

// transcriptBusy says why a transcript looks in use by a tool cairn does
// not see (one started by hand): a process holds it open, or it was
// written in the last purgeQuiet. "" when neither.
func transcriptBusy(p string) string {
	if pid := transcriptOpenBy(p); pid > 0 {
		return fmt.Sprintf("process %d has %s open", pid, p)
	}
	if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) < purgeQuiet {
		return fmt.Sprintf("%s was written %s ago", p, time.Since(fi.ModTime()).Round(time.Second))
	}
	return ""
}

// Where there is no /proc (macOS) the in-use check asks lsof; tests
// replace both.
var (
	openByProcFS              = runtime.GOOS == "linux"
	lsofRunner   execx.Runner = execx.OSRunner{}
)

// procOpenBy is the pid of a process holding the file at p open (Linux
// /proc, lsof elsewhere; 0 when none is seen or neither can be read).
func procOpenBy(p string) int {
	want, err := filepath.EvalSymlinks(p)
	if err != nil {
		return 0
	}
	if !openByProcFS {
		return lsofOpenBy(want)
	}
	fds, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	for _, fd := range fds {
		if l, err := os.Readlink(fd); err == nil && l == want {
			parts := strings.Split(fd, "/")
			var pid int
			_, _ = fmt.Sscanf(parts[2], "%d", &pid)
			if pid != os.Getpid() {
				return pid
			}
		}
	}
	return 0
}

// lsofOpenBy is procOpenBy through `lsof -t`, which prints the pids
// holding path open (exit 1 and nothing when none).
func lsofOpenBy(path string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := lsofRunner.Run(ctx, "lsof", "-t", "--", path)
	for _, l := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(l); err == nil && pid > 0 && pid != os.Getpid() {
			return pid
		}
	}
	return 0
}

func newAgentsRmCmd() *cobra.Command {
	var purge, native, yes, force bool
	var revs []string
	cmd := &cobra.Command{
		Use:   "rm <id> [--purge]",
		Short: "Remove a conversation (undoable; --purge also trashes its transcript)",
		Example: "  cairn agent rm 01J9            # record only; the transcript stays as it is\n" +
			"  cairn agent rm 01J9 --purge    # also moves the transcript to cairn's trash\n" +
			"  cairn system trash ls          # what is in the trash; cairn undo puts it back",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if native && !purge {
				return errors.New("--native needs --purge: the transcript goes to cairn's trash first")
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			shown, err := e.resolve(args[0])
			if err != nil && revs == nil {
				return err
			}
			out := cmd.OutOrStdout()
			var files []string
			var deleteArgv []string
			if purge && err == nil {
				c := shown
				if native {
					a, ok := e.adapter(c.Tool)
					if !ok {
						return fmt.Errorf("no adapter for tool %q: native delete unavailable", c.Tool)
					}
					if deleteArgv, err = agents.BuildDelete(a, c); err != nil {
						return fmt.Errorf("native delete: %w", err)
					}
				}
				// Refused before the prompt: a running tool, then one
				// started by hand still writing the transcript.
				if rel, err := e.notRunning(c); err != nil {
					if c.State != conv.StateQueued {
						return err
					}
				} else {
					rel()
				}
				if files, err = e.purgeFiles(c); err != nil {
					return fmt.Errorf("%w; nothing removed (cairn agent rm %s without --purge removes only the record)", err, c.ID)
				}
				for _, f := range files {
					if why := transcriptBusy(f); why != "" && !force {
						return fmt.Errorf("a tool may still be writing it (%s); exit the tool first, or pass --force; nothing removed", ui.SafeLine(why))
					}
				}
				for _, f := range files {
					size := ""
					if fi, err := os.Stat(f); err == nil {
						size = " (" + byteSize(fi.Size()) + ")"
					}
					_, _ = fmt.Fprintf(out, "%s: %s%s moves to cairn's trash; cairn undo puts it back\n",
						convTitle(c), ui.SafeLine(f), size)
				}
				if native {
					_, _ = fmt.Fprintf(out, "not undoable: then the %s conversation %s is deleted in the tool (%s)\n",
						c.Tool, c.NativeID, ui.SafeLine(strings.Join(deleteArgv, " ")))
				}
				if native || !yes {
					if !interactive(cmd.InOrStdin()) {
						if native {
							return errors.New("--native needs the typed confirmation on a terminal; nothing removed")
						}
						return errors.New("moving a transcript to the trash needs confirmation: re-run on a terminal or with --yes; nothing removed")
					}
					ok, err := typedConfirm(cmd, c)
					if err != nil {
						return err
					}
					if !ok {
						_, _ = fmt.Fprintln(out, "nothing removed")
						return nil
					}
				}
			}
			cs, release, err := e.lockResolve(args, revs)
			if err != nil {
				return err
			}
			defer release()
			c := cs[0]
			if purge && (len(files) == 0 || c.ID != shown.ID) {
				return &ChangedError{What: "conversation " + args[0] + " now names another conversation"}
			}
			rel, err := e.notRunningOrQueued(c)
			if err != nil {
				return err
			}
			defer rel()
			kind, summary := "agents.rm", "remove agent "+convTitle(c)
			var its []trash.Item
			untrashAll := func() error {
				var errs []error
				for _, it := range its {
					if _, err := trash.Restore(trashDir(e.dirs), it.ID); err != nil {
						errs = append(errs, fmt.Errorf("%w; cairn system trash restore %s", err, it.ID))
					}
				}
				return errors.Join(errs...)
			}
			if purge {
				for _, f := range files {
					it, err := trash.Put(trashDir(e.dirs), f, trash.Item{Conv: c.ID, Tool: c.Tool, Title: convTitle(c)}, trashNow())
					if err != nil {
						return errors.Join(fmt.Errorf("move %s to the trash: %w; nothing removed", ui.SafeLine(f), err), untrashAll())
					}
					its = append(its, it)
				}
				e.eventOps = trashOpsOf(its...)
				kind, summary = "agents.purge", "remove agent "+convTitle(c)+" and move its transcript to the trash"
			}
			lastEvent = ""
			if err := e.unbind(cmd, c, func(cu *conv.Curated) { cu.Removed = true }, kind, summary,
				func() (wsDriver, error) { return newDriver(socketName(cmd)) }); err != nil {
				if purge && lastEvent == "" {
					return errors.Join(err, untrashAll())
				}
				return err
			}
			if !purge {
				_, _ = fmt.Fprintf(out, "removed %s (its transcript is untouched; cairn undo brings the record back)\n", convTitle(c))
				return nil
			}
			ids := make([]string, len(its))
			for i, it := range its {
				ids[i] = it.ID
				if lastEvent != "" {
					_ = trash.SetEvent(trashDir(e.dirs), it.ID, lastEvent)
				}
			}
			_, _ = fmt.Fprintf(out, "removed %s; its transcript is in cairn's trash as %s (cairn undo puts both back)\n",
				convTitle(c), strings.Join(ids, ", "))
			if deleteArgv != nil {
				if b, err := agentRunner.Run(ctxOf(cmd), deleteArgv[0], deleteArgv[1:]...); err != nil {
					return fmt.Errorf("native delete failed: %w: %s", err, strings.TrimSpace(string(b)))
				}
				_, _ = fmt.Fprintf(out, "deleted the %s conversation %s in the tool (not undoable)\n", c.Tool, c.NativeID)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "also move the transcript to cairn's trash (asks; undoable)")
	cmd.Flags().BoolVar(&purge, "transcript", false, "old spelling of --purge")
	_ = cmd.Flags().MarkHidden("transcript")
	cmd.Flags().BoolVar(&native, "native", false, "with --purge: delete it in the tool too (not undoable)")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask before trashing (--native still asks)")
	cmd.Flags().BoolVar(&force, "force", false, "purge although the transcript looks in use")
	addExpectRev(cmd, &revs)
	return cmd
}

// trashChecks is the trash line of cairn doctor: only while the trash
// holds something (an empty one adds no check).
func trashChecks() []doctor.Check {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil
	}
	its, err := trash.List(trashDir(dirs))
	if err != nil || len(its) == 0 {
		return nil
	}
	var size int64
	var damaged []string
	for _, it := range its {
		size += it.Size
		if it.Damaged != "" {
			damaged = append(damaged, it.ID)
		}
	}
	return []doctor.Check{check{"agents.trash", "Transcript trash", func(context.Context) doctor.Result {
		r := doctor.Result{Status: doctor.OK, Evidence: fmt.Sprintf("%d transcript(s), %s in %s; never emptied on its own", len(its), byteSize(size), trashDir(dirs)),
			Fix: "cairn system trash ls; delete for good: cairn system trash empty"}
		if len(damaged) > 0 {
			r.Status = doctor.Warn
			r.Evidence += fmt.Sprintf("; %d with an unreadable manifest: %s", len(damaged), strings.Join(damaged, ", "))
			r.Fix = "the files are still in those entry directories; look at them before anything else (cairn system trash ls)"
		}
		return r
	}}}
}

// byteSize is n bytes for people.
func byteSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func newTrashCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "trash",
		Short: "Transcripts that agent rm --purge moved (ls, restore, empty)",
	}
	cmd.AddCommand(newTrashLsCmd(), newTrashRestoreCmd(), newTrashEmptyCmd())
	return cmd
}

// trashJSON is the --json of the trash commands.
type trashJSON struct {
	Items []trash.Item `json:"items"`
	Event string       `json:"event,omitempty"`
}

func itemsJSON(its []trash.Item) []trash.Item {
	if its == nil {
		return []trash.Item{}
	}
	return its
}

func newTrashLsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the trash (newest first)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			its, err := trash.List(trashDir(dirs))
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, trashJSON{Items: itemsJSON(its)})
			}
			if len(its) == 0 {
				_, _ = fmt.Fprintln(out, "the trash is empty")
				return nil
			}
			var total int64
			for _, it := range its {
				total += it.Size
				if it.Damaged != "" {
					_, _ = fmt.Fprintf(out, "%s  damaged  %8s  %s (its files are still in %s)\n", it.ID, byteSize(it.Size),
						ui.SafeLine(it.Damaged), filepath.Join(trashDir(dirs), it.ID))
					continue
				}
				_, _ = fmt.Fprintf(out, "%s  %s  %8s  %s %s  %s\n", it.ID, it.TrashedAt.Local().Format("2006-01-02 15:04"),
					byteSize(it.Size), ui.SafeLine(it.Tool), ui.SafeLine(it.Title), ui.SafeLine(it.Path))
			}
			_, _ = fmt.Fprintf(out, "%d in the trash, %s; put one back: cairn system trash restore <id>; delete for good: cairn system trash empty\n",
				len(its), byteSize(total))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func newTrashRestoreCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "restore <id>...",
		Short: "Move transcripts back to where they were (never over a file)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var done []trash.Item
			var errs []error
			for _, id := range args {
				it, err := trash.Restore(trashDir(dirs), id)
				if err != nil {
					errs = append(errs, err)
					continue
				}
				done = append(done, it)
				if asJSON {
					continue
				}
				_, _ = fmt.Fprintf(out, "restored %s\n", ui.SafeLine(it.Path))
				if it.Event != "" {
					_, _ = fmt.Fprintf(out, "  the conversation %s stays removed; cairn undo %s brings its record back\n", ui.SafeLine(it.Title), it.Event)
				}
			}
			res := trashJSON{Items: itemsJSON(done)}
			if len(done) > 0 {
				ev, err := historyStore(dirs).AppendOps("trash.restore", fmt.Sprintf("restore %d transcript(s) from the trash", len(done)), nil, trashOpsOf(done...))
				if err != nil {
					errs = append(errs, fmt.Errorf("restored but not recorded in history: %w", err))
				}
				res.Event = ev.ID
			}
			if asJSON {
				if err := writeJSON(out, res); err != nil {
					return err
				}
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	_ = cmd.Flags().MarkHidden("json")
	return cmd
}

func newTrashEmptyCmd() *cobra.Command {
	var yes, asJSON bool
	cmd := &cobra.Command{
		Use:   "empty [<id>...]",
		Short: "Delete transcripts in the trash for good (asks first)",
		RunE: func(cmd *cobra.Command, args []string) error {
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			dir := trashDir(dirs)
			var its []trash.Item
			if len(args) == 0 {
				if its, err = trash.List(dir); err != nil {
					return err
				}
			}
			for _, id := range args {
				it, err := trash.Get(dir, id)
				if err != nil {
					return err
				}
				its = append(its, it)
			}
			out := cmd.OutOrStdout()
			msg := out
			if asJSON {
				msg = cmd.ErrOrStderr()
			}
			var todo []trash.Item
			for _, it := range its {
				if it.Damaged != "" {
					_, _ = fmt.Fprintf(msg, "left alone: %s (%s); look at %s yourself\n", it.ID, ui.SafeLine(it.Damaged), filepath.Join(dir, it.ID))
					continue
				}
				todo = append(todo, it)
			}
			if len(todo) == 0 {
				if asJSON {
					return writeJSON(out, trashJSON{Items: []trash.Item{}})
				}
				_, _ = fmt.Fprintln(out, "the trash is empty")
				return nil
			}
			var total int64
			for _, it := range todo {
				total += it.Size
				_, _ = fmt.Fprintf(msg, "  %s  %s %s  %s\n", it.ID, ui.SafeLine(it.Tool), ui.SafeLine(it.Title), ui.SafeLine(it.Path))
			}
			_, _ = fmt.Fprintf(msg, "not undoable: deletes %d transcript(s), %s, for good\n", len(todo), byteSize(total))
			if !yes {
				if !interactive(cmd.InOrStdin()) {
					return errors.New("emptying the trash needs confirmation: re-run with --yes; nothing deleted")
				}
				ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), msg, "Delete them for good?")
				if err != nil {
					return err
				}
				if !ok {
					_, _ = fmt.Fprintln(msg, "nothing deleted")
					return nil
				}
			}
			var done []trash.Item
			var paths []string
			var errs []error
			for _, it := range todo {
				if err := trash.Remove(dir, it.ID); err != nil {
					errs = append(errs, err)
					continue
				}
				done = append(done, it)
				paths = append(paths, it.Path)
			}
			res := trashJSON{Items: itemsJSON(done)}
			if len(done) > 0 {
				// Deleted text is not kept searchable.
				if e, err := loadAgents(); err == nil {
					if err := e.agentIndex().Forget(paths); err != nil {
						errs = append(errs, fmt.Errorf("deleted, but the search index keeps their text: %w (cairn agent find --reindex)", err))
					}
				}
				ev, err := historyStore(dirs).AppendOps("trash.empty", fmt.Sprintf("delete %d transcript(s) from the trash for good", len(done)), nil, trashOpsOf(done...))
				if err != nil {
					errs = append(errs, fmt.Errorf("deleted but not recorded in history: %w", err))
				}
				res.Event = ev.ID
				_, _ = fmt.Fprintf(msg, "deleted %d transcript(s) for good\n", len(done))
			}
			if asJSON {
				if err := writeJSON(out, res); err != nil {
					return err
				}
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	_ = cmd.Flags().MarkHidden("json")
	return cmd
}
