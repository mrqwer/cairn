package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/history"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// The project board (docs/guide/board.md): cairn todo (tasks) and cairn
// note (the notes file), per project.

// boardNow is the clock of board changes (a seam for tests).
var boardNow = time.Now

// boardStore is the boards of d, every change recorded in the config
// history (cairn undo reverts it), a big one as its changed lines only
// (board.Compact: the history keeps whole files and never rotates).
func boardStore(d xdg.Dirs) board.Store {
	return board.Store{Root: wsRoot, Dir: board.Dir(d.State), Record: func(kind, summary string, c history.FileChange) error {
		cc, ops := board.Compact(c)
		_, err := historyStore(d).AppendOps(kind, summary, []history.FileChange{cc}, ops)
		return err
	}}
}

// exitNotesChanged is cairn note's exit code when --base no longer names
// the notes (the web keeps the draft and says so).
const exitNotesChanged = 3

// boardUndoWait bounds how long undo and restore wait for a board writer.
const boardUndoWait = 30 * time.Second

// boardHistory lets undo and restore write the boards (owner-only files)
// and makes them take the board lock after the others.
func boardHistory(h *history.Store, d xdg.Dirs) {
	dir := board.Dir(d.State)
	h.AllowedRoots = append(h.AllowedRoots, dir)
	h.Private = append(h.Private, dir)
	prev := h.Lock
	h.Lock = func() (func(), error) {
		release := func() {}
		if prev != nil {
			r, err := prev()
			if err != nil {
				return nil, err
			}
			release = r
		}
		s := boardStore(d)
		s.Wait = boardUndoWait
		unlock, err := s.Lock()
		if err != nil {
			release()
			return nil, err
		}
		return func() { unlock(); release() }, nil
	}
	// A compacted board change is undone by rebuilding its whole file from
	// the file as it is; restore has no whole file to write.
	h.UndoHooks["board."] = boardUndo
	h.RestoreChecks["board."] = func(e history.Event) error {
		if board.IsCompact(e.Ops) {
			return fmt.Errorf("event %s recorded only the changed lines of the board file; cairn undo %s reverts it, restore cannot", e.ID, e.ID)
		}
		return nil
	}
}

// boardUndo plans the undo of a board event: each file back to its
// before side when it is at its after side (a compacted change rebuilt
// by board.Expand), left alone when it is at its before side already,
// a conflict otherwise.
func boardUndo(e history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
	var plan history.UndoPlan
	for _, c := range e.Files {
		now, exists, err := cur(c.Path)
		if err != nil {
			return plan, err
		}
		before, after := c.Before, c.After
		if board.IsCompact(e.Ops) {
			if !exists {
				plan.Conflicts = append(plan.Conflicts, c.Path)
				continue
			}
			if before, after, err = board.Expand(c, e.Ops, now); err != nil {
				plan.Conflicts = append(plan.Conflicts, c.Path)
				continue
			}
		}
		switch {
		case exists == c.AfterExists && bytes.Equal(now, after):
			plan.Files = append(plan.Files, history.FileChange{Path: c.Path, Before: now, BeforeExists: exists, After: before, AfterExists: c.BeforeExists})
		case exists == c.BeforeExists && bytes.Equal(now, before):
		default:
			plan.Conflicts = append(plan.Conflicts, c.Path)
		}
	}
	return plan, nil
}

// boardRef is one project's board: its key, the name printed (the
// project id, or the root of an implicit project) and that root.
type boardRef struct {
	Key, Name, Root string
}

// errNoBoardProject: no project given and none contains the directory.
func errNoBoardProject(wd string) error {
	return fmt.Errorf("no project contains %s: give a project id (cairn project ls lists them)", ui.SafeLine(wd))
}

// boardOf is the board of project arg: a declared project's id, an
// existing board's key, or ("") the project containing the current
// directory: a declared one (cairn project which), else the git
// repository it is in (an implicit project).
func boardOf(arg string) (boardRef, error) {
	ws, err := loadWorkspace()
	if err != nil {
		return boardRef{}, err
	}
	if arg != "" {
		if _, ok := ws.Project(arg); ok {
			return boardRef{Key: arg, Name: arg}, nil
		}
		if board.ValidKey(arg) && strings.HasPrefix(arg, "~") {
			f, err := boardStore(ws.Dirs).Load(arg)
			if err == nil && f.Root != "" {
				return boardRef{Key: arg, Name: f.Root, Root: f.Root}, nil
			}
		}
		return boardRef{}, fmt.Errorf("no project %q (cairn project ls lists them)", ui.SafeLine(arg))
	}
	wd, err := os.Getwd()
	if err != nil {
		return boardRef{}, err
	}
	w, err := whichOf(wd)
	if err != nil {
		return boardRef{}, err
	}
	if w.Project != "" {
		return boardRef{Key: w.Project, Name: w.Project}, nil
	}
	root := view.ImplicitRoot(wsRoot, ws.Dirs.Home, resolvePath(wd))
	if root == "" || !wsRoot.Exists(filepath.Join(root, ".git")) {
		return boardRef{}, errNoBoardProject(wd)
	}
	return boardRef{Key: board.KeyOf("", root), Name: root, Root: root}, nil
}

// label is ref's task id as printed: "api#3".
func (r boardRef) label(id string) string { return ui.SafeLine(r.Name) + "#" + id }

// update changes ref's tasks, keeping the file's project and root.
func (r boardRef) update(d xdg.Dirs, fn func(f *board.File) (string, error)) (board.File, error) {
	return boardStore(d).Update(r.Key, func(f *board.File) (string, error) {
		f.Project, f.Root = r.Name, r.Root
		return fn(f)
	})
}

// boardKeys are the keys of every board with a tasks file.
func boardKeys(d xdg.Dirs) ([]string, error) {
	es, err := os.ReadDir(wsRoot.Path(board.Dir(d.State)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, e := range es {
		if k, ok := strings.CutSuffix(e.Name(), ".json"); ok && board.ValidKey(k) && e.Type().IsRegular() {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

// refOfKey is the board of an existing key (its name from the file).
func refOfKey(s board.Store, key string) (boardRef, board.File, error) {
	f, err := s.Load(key)
	if err != nil {
		return boardRef{}, f, err
	}
	name := f.Project
	if name == "" {
		name = key
	}
	return boardRef{Key: key, Name: name, Root: f.Root}, f, nil
}

// taskOf resolves a task argument: "<project>/<id>", or "<id>" on the
// current project's board, else on the one board that has it.
func taskOf(arg string) (boardRef, string, error) {
	if p, id, ok := strings.Cut(arg, "/"); ok {
		ref, err := boardOf(p)
		return ref, board.NormID(id), err
	}
	id := board.NormID(arg)
	if id == "" {
		return boardRef{}, "", errors.New("empty task id")
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return boardRef{}, "", err
	}
	s := boardStore(dirs)
	if ref, err := boardOf(""); err == nil {
		if f, err := s.Load(ref.Key); err == nil && f.Has(id) {
			return ref, id, nil
		}
	}
	keys, err := boardKeys(dirs)
	if err != nil {
		return boardRef{}, "", err
	}
	var hits []boardRef
	for _, k := range keys {
		ref, f, err := refOfKey(s, k)
		if err != nil {
			continue
		}
		if f.Has(id) {
			hits = append(hits, ref)
		}
	}
	switch len(hits) {
	case 0:
		return boardRef{}, "", fmt.Errorf("no task %s (cairn todo ls --all lists them)", ui.SafeLine(id))
	case 1:
		return hits[0], id, nil
	}
	names := make([]string, len(hits))
	for i, h := range hits {
		names[i] = h.Key + "/" + id
	}
	return boardRef{}, "", fmt.Errorf("task %s is on more than one board: give one of %s", ui.SafeLine(id), strings.Join(names, ", "))
}

var convIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

func newTodoCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "todo",
		Short: "Project board: tasks (add, ls, start, done…); notes: cairn note",
	}
	cmd.AddCommand(newTodoAddCmd(), newTodoLsCmd(), newTodoMoveCmd("start", "Start a task (doing)", board.Doing),
		newTodoMoveCmd("done", "Mark a task done", board.Done), newTodoMoveCmd("reopen", "Reopen a task (todo)", board.Todo),
		newTodoRmCmd(), newTodoEditCmd())
	return cmd
}

// todoAddArgs splits cairn todo add's arguments (dash: the index of "--"
// in them, -1 without one) into the project and the title: the project
// is -p, or the one word before "--"; every other word is the title.
func todoAddArgs(args []string, dash int, project string) (string, string, error) {
	words := args
	if dash >= 0 {
		switch {
		case dash > 1 || (dash == 1 && project != ""):
			return "", "", errors.New(`before "--" give at most the project (or use -p); the title goes after it`)
		case dash == 1:
			project = args[0]
		}
		words = args[dash:]
	}
	if len(words) == 0 {
		return "", "", errors.New("give the task's title")
	}
	return project, strings.Join(words, " "), nil
}

func newTodoAddCmd() *cobra.Command {
	var conv, projectFlag string
	cmd := &cobra.Command{
		Use:   "add [-p project] <title…>  |  add <project> -- <title…>",
		Short: "Add a task (to the project of the current directory, or -p)",
		Example: `  cairn todo add write the docs        # the project of this directory
  cairn todo add -p api fix login      # another project
  cairn todo add api -- -v is ignored  # a title starting with "-"`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if conv != "" && !convIDRE.MatchString(conv) {
				return fmt.Errorf("--conv %q is not a conversation id", ui.SafeLine(conv))
			}
			project, title, err := todoAddArgs(args, cmd.ArgsLenAtDash(), projectFlag)
			if err != nil {
				return err
			}
			ref, err := boardOf(project)
			if err != nil {
				return err
			}
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			var t board.Task
			_, err = ref.update(dirs, func(f *board.File) (string, error) {
				var err error
				t, err = f.Add(title, conv, boardNow())
				return "todo add " + ref.label(t.ID), err
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "added %s: %s\n", ref.label(t.ID), ui.SafeLine(t.Title))
			return err
		},
	}
	cmd.Flags().StringVar(&conv, "conv", "", "the conversation the task belongs to")
	cmd.Flags().StringVarP(&projectFlag, "project", "p", "", "the project (default: the one of the current directory)")
	return cmd
}

func newTodoMoveCmd(verb, short, status string) *cobra.Command {
	return &cobra.Command{
		Use:   verb + " <id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, id, err := taskOf(args[0])
			if err != nil {
				return err
			}
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			var was string
			var t board.Task
			_, err = ref.update(dirs, func(f *board.File) (string, error) {
				if cur, err := f.Find(id); err == nil {
					was = cur.Status
				}
				var err error
				t, err = f.SetStatus(id, status, boardNow())
				return "todo " + verb + " " + ref.label(id), err
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s → %s  %s\n", ref.label(t.ID), was, t.Status, ui.SafeLine(t.Title))
			return err
		},
	}
}

func newTodoRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <id>",
		Short: "Remove a task (cairn undo brings it back)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, id, err := taskOf(args[0])
			if err != nil {
				return err
			}
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			var t board.Task
			_, err = ref.update(dirs, func(f *board.File) (string, error) {
				var err error
				t, err = f.Remove(id)
				return "todo rm " + ref.label(id), err
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "removed %s: %s (cairn undo brings it back)\n", ref.label(t.ID), ui.SafeLine(t.Title))
			return err
		},
	}
}

func newTodoEditCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "edit <id> <title>",
		Short: "Change a task's title",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, id, err := taskOf(args[0])
			if err != nil {
				return err
			}
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			var t board.Task
			_, err = ref.update(dirs, func(f *board.File) (string, error) {
				var err error
				t, err = f.Edit(id, strings.Join(args[1:], " "), boardNow())
				return "todo edit " + ref.label(id), err
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", ref.label(t.ID), ui.SafeLine(t.Title))
			return err
		},
	}
}

// todoJSON is one board as todo ls --json prints it.
type todoJSON struct {
	Project string       `json:"project"`
	Key     string       `json:"key"`
	Root    string       `json:"root,omitempty"`
	Open    int          `json:"open"`
	Tasks   []board.Task `json:"tasks"`
}

func newTodoLsCmd() *cobra.Command {
	var all, asJSON bool
	cmd := &cobra.Command{
		Use:   "ls [project]",
		Short: "List a project's tasks (outside a project: every board's)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			s := boardStore(dirs)
			var refs []boardRef
			ref, err := boardOf(optionalArg(args))
			switch {
			case err == nil:
				refs = []boardRef{ref}
			case len(args) > 0:
				return err
			default:
				keys, err := boardKeys(dirs)
				if err != nil {
					return err
				}
				for _, k := range keys {
					if r, _, err := refOfKey(s, k); err == nil {
						refs = append(refs, r)
					}
				}
			}
			var out []todoJSON
			for _, r := range refs {
				f, err := s.Load(r.Key)
				if err != nil {
					return err
				}
				ts := slices.Clone(f.Tasks)
				if !all {
					ts = slices.DeleteFunc(ts, func(t board.Task) bool { return t.Status == board.Done })
				}
				if len(refs) > 1 && len(ts) == 0 {
					continue
				}
				out = append(out, todoJSON{Project: r.Name, Key: r.Key, Root: r.Root, Open: f.Open(), Tasks: ts})
			}
			w := cmd.OutOrStdout()
			if asJSON {
				if out == nil {
					out = []todoJSON{}
				}
				return writeJSON(w, out)
			}
			if len(out) == 0 {
				_, err := fmt.Fprintln(w, "no open tasks (cairn todo add <title> adds one)")
				return err
			}
			for _, b := range out {
				printBoard(w, b, all, boardNow())
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "the done tasks too")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// printBoard prints one board: doing, then todo, then (with all) done.
func printBoard(w io.Writer, b todoJSON, all bool, now time.Time) {
	_, _ = fmt.Fprintf(w, "%s  (%d open)\n", ui.SafeLine(b.Project), b.Open)
	order := map[string]int{board.Doing: 0, board.Todo: 1, board.Done: 2}
	ts := slices.Clone(b.Tasks)
	slices.SortStableFunc(ts, func(a, c board.Task) int { return order[a.Status] - order[c.Status] })
	for _, t := range ts {
		when := t.Updated
		if t.DoneAt != nil {
			when = *t.DoneAt
		}
		_, _ = fmt.Fprintf(w, "  %s %s %s  %s\n", ui.Pad("#"+t.ID, 5), ui.Pad(t.Status, 6), ui.SafeLine(t.Title), view.ShortAge(now.Sub(when))+" ago")
	}
	if len(ts) == 0 {
		_, _ = fmt.Fprintln(w, "  no open tasks")
	}
	if done := len(b.Tasks) - len(ts); !all && done > 0 {
		_, _ = fmt.Fprintf(w, "  (%d done: --all shows them)\n", done)
	}
}

// noteEditor edits path's text in the editor and returns the result (a
// seam for tests is runEditor).
func editNotes(path string, old []byte) ([]byte, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".edit-*-"+filepath.Base(path))
	if err != nil {
		return nil, err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	_, werr := f.Write(old)
	if cerr := f.Close(); werr != nil || cerr != nil {
		return nil, errors.Join(werr, cerr)
	}
	argv := append(editorArgv(), tmp)
	if err := runEditor(argv); err != nil {
		return nil, fmt.Errorf("editor %s: %w; the notes were not changed", argv[0], err)
	}
	b, err := os.ReadFile(tmp)
	if err != nil {
		return nil, err
	}
	if err := board.CheckNotes(b); err != nil {
		return nil, fmt.Errorf("%w; the notes were not changed", err)
	}
	return b, nil
}

func newNoteCmd() *cobra.Command {
	var print, stdin bool
	var appendText, base string
	cmd := &cobra.Command{
		Use:   "note [project]",
		Short: "A project's notes (Markdown): edit in $EDITOR, --print, --append, --stdin",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			n := 0
			for _, on := range []bool{print, stdin, cmd.Flags().Changed("append")} {
				if on {
					n++
				}
			}
			if n > 1 {
				return errors.New("--print, --append and --stdin exclude each other")
			}
			if cmd.Flags().Changed("base") && (!stdin || !board.ValidRev(base)) {
				return errors.New("--base goes with --stdin and is a notes revision (16 hex digits, as the web page has it)")
			}
			ref, err := boardOf(optionalArg(args))
			if err != nil {
				return err
			}
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			s := boardStore(dirs)
			out := cmd.OutOrStdout()
			name := ui.SafeLine(ref.Name)
			switch {
			case print:
				b, _, err := s.Notes(ref.Key, 0)
				if err != nil {
					return err
				}
				if len(b) == 0 {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "no notes for %s yet: cairn note %s\n", name, ref.Key)
					return nil
				}
				text := ui.SafeText(string(b))
				if !strings.HasSuffix(text, "\n") {
					text += "\n"
				}
				_, err = io.WriteString(out, text)
				return err
			case cmd.Flags().Changed("append"):
				if strings.TrimSpace(appendText) == "" {
					return errors.New("--append: empty text")
				}
				return saveNotes(cmd, s, ref, "note append "+ref.Key, func(old []byte) ([]byte, error) {
					if len(old) > 0 && !bytes.HasSuffix(old, []byte("\n")) {
						old = append(old, '\n')
					}
					return append(append(old, appendText...), '\n'), nil
				})
			case stdin:
				b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), board.MaxNotes+1))
				if err != nil {
					return err
				}
				b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
				stale := false
				err = saveNotes(cmd, s, ref, "note "+ref.Key, func(cur []byte) ([]byte, error) {
					if base != "" && board.Rev(cur) != base {
						stale = true
						return nil, errNotesStale
					}
					return b, nil
				})
				if stale {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "the notes of %s changed since revision %s (another cairn wrote them); nothing was saved: reload them and edit again\n", name, base)
					return &ExitError{Code: exitNotesChanged}
				}
				return err
			}
			if noTerminal() {
				// A cairn web job: the editor runs in a new window of the
				// owner's tmux, as this same command with a terminal.
				self, err := selfPath()
				if err != nil {
					return err
				}
				ok, err := handoffWindow(cmd, socketName(cmd), "note "+ref.Key, "", nil, []string{self, "note", ref.Key})
				if err != nil || ok {
					return err
				}
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "editing needs a terminal and no tmux client is attached; run: cairn note %s\n", ref.Key)
				return &ExitError{Code: 1}
			}
			old, _, err := s.Notes(ref.Key, 0)
			if err != nil {
				return err
			}
			edited, err := editNotes(wsRoot.Path(s.NotesPath(ref.Key)), old)
			if err != nil {
				return err
			}
			return saveNotes(cmd, s, ref, "note "+ref.Key, func(cur []byte) ([]byte, error) {
				if !bytes.Equal(cur, old) {
					return nil, errors.New("the notes changed while you edited them (another cairn wrote them); edit again")
				}
				return edited, nil
			})
		},
	}
	f := cmd.Flags()
	f.BoolVar(&print, "print", false, "print the notes")
	f.StringVar(&appendText, "append", "", "add a line of text at the end")
	f.BoolVar(&stdin, "stdin", false, "replace the notes with standard input")
	f.StringVar(&base, "base", "", "with --stdin: save only if the notes are still at this revision (exit 3 if not)")
	return cmd
}

// errNotesStale: --base no longer names the notes.
var errNotesStale = errors.New("the notes changed")

// saveNotes writes ref's notes and says what changed.
func saveNotes(cmd *cobra.Command, s board.Store, ref boardRef, summary string, fn func([]byte) ([]byte, error)) error {
	var n int
	changed, err := s.SetNotes(ref.Key, summary, func(old []byte) ([]byte, error) {
		b, err := fn(old)
		n = len(b)
		return b, err
	})
	if err != nil {
		return err
	}
	if !changed {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "notes of %s unchanged\n", ui.SafeLine(ref.Name))
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "saved the notes of %s (%s)\n", ui.SafeLine(ref.Name), ui.Plural(n, "byte", "bytes"))
	return err
}
