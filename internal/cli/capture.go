package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/capture"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// newCaptureCmd is "cairn capture": it only reads tmux (a snapshot and the
// idle check); it never changes anything on the server.
func newCaptureCmd() *cobra.Command {
	var id, root string
	var write, list, force, asJSON, yes bool
	cmd := &cobra.Command{
		Use:   "capture <tmux-session | project>",
		Short: "Turn a live, unmanaged tmux session into a project config",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCapture(cmd, args, id, root, write, list, force, asJSON, yes)
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "project id (default: the session name as a slug)")
	cmd.Flags().StringVar(&root, "root", "", "project root (default: the directory most panes are in)")
	cmd.Flags().BoolVar(&write, "write", false, "save the project config instead of only printing it")
	cmd.Flags().BoolVar(&force, "force", false, "with --write: save even though tmux listed lines cairn could not parse")
	cmd.Flags().BoolVar(&yes, "yes", false, "with --write on a managed project: do not ask on a terminal")
	cmd.Flags().BoolVar(&list, "list", false, "list the live sessions cairn does not manage")
	cmd.Flags().BoolVar(&asJSON, "json", false, "with --list: print the sessions as JSON")
	cmd.Flags().BoolVar(&list, "all-unmanaged", false, "same as --list")
	_ = cmd.Flags().MarkHidden("all-unmanaged")
	return cmd
}

// runCapture is cairn capture (and cairn project import --print).
func runCapture(cmd *cobra.Command, args []string, id, root string, write, list, force, asJSON, yes bool) error {
	if list {
		if len(args) > 0 || write || force || id != "" || root != "" {
			return errors.New("--list takes no session name and no --write, --id or --root")
		}
		return captureList(cmd, asJSON)
	}
	if asJSON {
		return errors.New("--json only applies with --list")
	}
	if len(args) != 1 {
		return errors.New("capture needs a tmux session name (list them with: cairn project import --list)")
	}
	if id != "" {
		if err := checkID(id); err != nil {
			return err
		}
	}
	if force && !write {
		return errors.New("--force only applies with --write")
	}
	if yes && !write {
		return errors.New("--yes only applies with --write")
	}
	return captureSession(cmd, args[0], id, root, write, force, yes)
}

// viaImport reports whether cmd is cairn project import, not the old
// spelling cairn capture: hints name the flags of the command that ran.
func viaImport(cmd *cobra.Command) bool { return cmd.Name() == "import" }

// printHint is the command that only prints the proposal for name.
func printHint(cmd *cobra.Command, name string) string {
	if viaImport(cmd) {
		return "cairn project import " + name + " --print"
	}
	return "cairn capture " + name
}

// forceHint is the flags that save despite unparsable tmux lines.
func forceHint(cmd *cobra.Command) string {
	if viaImport(cmd) {
		return "--force"
	}
	return "--write --force"
}

// idHint says how to pick another project id.
func idHint(cmd *cobra.Command) string {
	if viaImport(cmd) {
		return "import it with another --id"
	}
	return "--write needs another --id"
}

// newProjectImportCmd is "cairn project import" (spec ux-v2 §6): adopt a
// session cairn does not manage, or on a managed project keep the windows
// and panes made by hand; --print only prints (what capture did).
func newProjectImportCmd() *cobra.Command {
	var id, root, release string
	var printOnly, keep, dryRun, force, yes, list, asJSON bool
	cmd := &cobra.Command{
		Use:   "import <tmux-session | project> | --release <project> | --list",
		Short: "Manage a live tmux session as a project without restarting it (on a project: keep what was made by hand)",
		Example: "  cairn project import --list\n" +
			"  cairn project import work --print\n" +
			"  cairn project import work --id api --root ~/src/api",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case list || printOnly:
				if release != "" || dryRun || keep {
					return errors.New("--list and --print take no --release, --dry-run or --keep")
				}
				// --force with --print: print despite unparsable lines (as always).
				return runCapture(cmd, args, id, root, false, list, false, asJSON, false)
			case asJSON:
				return errors.New("--json only applies with --list")
			case release != "" || len(args) != 1:
				if keep {
					return errors.New("--keep needs the project")
				}
				return runSessionAdopt(cmd, args, id, root, release, dryRun, force)
			}
			managed, err := importsManaged(cmd, args[0], id, root)
			if err != nil {
				return err
			}
			if managed {
				return runCapture(cmd, args, id, root, !dryRun, false, force, false, yes)
			}
			if keep || yes {
				return fmt.Errorf("--keep and --yes apply to a managed project; %s is not one (import it without them)", args[0])
			}
			return runSessionAdopt(cmd, args, id, root, "", dryRun, force)
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "project id (default: the session name as a slug)")
	cmd.Flags().StringVar(&root, "root", "", "project root (default: the directory most panes are in)")
	cmd.Flags().BoolVar(&printOnly, "print", false, "only print the project config (or what was made by hand); change nothing")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the project and the markers; change nothing")
	cmd.Flags().BoolVar(&force, "force", false, "import (or --keep) even though tmux listed lines cairn could not parse")
	cmd.Flags().BoolVar(&keep, "keep", false, "the argument must be a managed project: keep what was made by hand in its session")
	cmd.Flags().BoolVar(&yes, "yes", false, "on a managed project: do not ask on a terminal")
	cmd.Flags().StringVar(&release, "release", "", "remove the markers of this project from its live session (the config stays)")
	cmd.Flags().BoolVar(&list, "list", false, "list the live sessions cairn does not manage")
	cmd.Flags().BoolVar(&asJSON, "json", false, "with --list: print the sessions as JSON")
	addExpectRev(cmd, new([]string)) // with --keep: the project file's (read by captureDrift)
	return cmd
}

// importsManaged reports whether name is a project cairn manages (its id
// or its live session), as capture decides it.
func importsManaged(cmd *cobra.Command, name, id, root string) (bool, error) {
	configured := false
	if id == "" && root == "" {
		if ws, err := loadWorkspace(); err == nil {
			_, configured = ws.Project(name)
		}
	}
	_, snap, err := captureSnapshot(cmd)
	if err != nil {
		return false, err
	}
	_, ok, err := managedTarget(snap, name, configured)
	return ok, err
}

func captureSnapshot(cmd *cobra.Command) (wsDriver, tmux.Snapshot, error) {
	drv, err := newDriver(socketName(cmd))
	if err != nil {
		return nil, tmux.Snapshot{}, err
	}
	snap, err := drv.Snapshot(ctxOf(cmd))
	return drv, snap, err
}

func captureList(cmd *cobra.Command, asJSON bool) error {
	_, snap, err := captureSnapshot(cmd)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	sessions := view.Unmanaged(snap)
	if asJSON {
		return writeJSON(out, sessions)
	}
	if len(sessions) == 0 {
		_, _ = fmt.Fprintln(out, "no unmanaged tmux sessions")
		return nil
	}
	st, styled := styleFor(out)
	head := fmt.Sprintf("%s %s %s", ui.Pad("SESSION", 24), ui.Pad("WINDOWS", 8), "PANES")
	if styled {
		head = st.Bold(head)
	}
	_, _ = fmt.Fprintln(out, head)
	for _, s := range sessions {
		_, _ = fmt.Fprintf(out, "%s %s %d\n", ui.Pad(s.Session, 24), ui.Pad(fmt.Sprint(s.Windows), 8), s.Panes)
	}
	hint := "capture one: cairn project import <session> --print"
	if styled {
		hint = st.Dim(hint)
	}
	_, _ = fmt.Fprintln(out, hint)
	return nil
}

// findSession looks a session up by its exact tmux name. tmux replaces '.'
// and ':' in session names with '_', so a miss suggests that spelling.
func findSession(snap tmux.Snapshot, name string) (tmux.Session, error) {
	s, err := capture.Find(snap, name)
	if err == nil {
		return s, nil
	}
	msg := fmt.Sprintf("no tmux session named %q", name)
	if alt := strings.NewReplacer(".", "_", ":", "_").Replace(name); alt != name {
		if _, err := capture.Find(snap, alt); err == nil {
			return s, fmt.Errorf("%s; tmux names it %q (it replaces '.' and ':' with '_'): cairn project import %s --print", msg, alt, alt)
		}
	}
	return s, fmt.Errorf("%s; list them with: cairn project import --list", msg)
}

// resolveRoot makes a --root value absolute ("~/" expands to the home).
func resolveRoot(root, home string) (string, error) {
	switch {
	case root == "":
		return "", nil
	case root == "~":
		return home, nil
	case strings.HasPrefix(root, "~/"):
		return filepath.Join(home, root[2:]), nil
	}
	return filepath.Abs(root)
}

// skippedNote describes the snapshot lines tmux listed that could not be
// parsed (the first three, shortened).
func skippedNote(skipped []string) string {
	shown := make([]string, 0, 3)
	for _, l := range skipped[:min(3, len(skipped))] {
		shown = append(shown, fmt.Sprintf("%q", ui.Truncate(oneLine(l), 40)))
	}
	return fmt.Sprintf("%s could not be parsed (%s) — the capture may be incomplete",
		ui.Plural(len(skipped), "tmux line", "tmux lines"), strings.Join(shown, ", "))
}

func captureSession(cmd *cobra.Command, name, id, root string, write, force, yes bool) error {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	if root, err = resolveRoot(root, dirs.Home); err != nil {
		return err
	}
	drv, snap, err := captureSnapshot(cmd)
	if err != nil {
		return err
	}
	configured := false
	if id == "" && root == "" {
		if ws, err := loadWorkspace(); err == nil {
			_, configured = ws.Project(name)
		}
	}
	s, ok, err := managedTarget(snap, name, configured)
	if err != nil {
		return err
	}
	if ok {
		if id != "" || root != "" {
			return fmt.Errorf("--id and --root are for a new project; %s is managed as project %s, capture adds what was made by hand to it", name, s.Key)
		}
		return captureDrift(cmd, drv, snap, s, write, force, yes)
	}
	s, err = findSession(snap, name)
	if err != nil {
		return err
	}
	isIdle := func(pid int) bool {
		ok, err := drv.PaneIdle(pid)
		return err == nil && ok
	}
	res, err := capture.Session(s, capture.Options{ID: id, Root: root, IsIdle: isIdle})
	if err != nil {
		return err
	}
	p, notes := res.Project, res.Notes
	if len(snap.Skipped) > 0 {
		note := skippedNote(snap.Skipped)
		warn := "warning: " + note
		if st, styled := styleFor(cmd.ErrOrStderr()); styled {
			warn = st.Red(warn)
		}
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
		if write && !force {
			return fmt.Errorf("refusing to write: tmux listed lines cairn could not parse, so windows or panes may be missing from the capture; "+
				"check the proposal (%s) and re-run with %s to save it anyway", printHint(cmd, shellWord(name)), forceHint(cmd))
		}
		notes = append([]string{note}, notes...)
	}
	// capture.Session validated the id; it is safe in a path now.
	path := projectFile(dirs, p.ID)
	if wsRoot.Exists(path) {
		if write {
			return fmt.Errorf("project %s already exists (%s); pick another --id or edit it with: cairn project edit %s", p.ID, path, p.ID)
		}
		notes = append(notes, fmt.Sprintf("project %s already exists (%s); %s", p.ID, path, idHint(cmd)))
	}
	sessName := p.Session
	if sessName == "" {
		sessName = p.ID
	}
	for _, other := range snap.Sessions {
		if other.Name == sessName {
			notes = append(notes, fmt.Sprintf("a live tmux session named %q exists and is not managed by cairn; cairn will not touch it. "+
				"Rename it (tmux rename-session -t %s <new>) before running cairn sync, or adopt it (cairn project import %s). "+
				"Closing it would kill its running programs.", sessName, shellWord("="+sessName), shellWord(sessName)))
			break
		}
	}
	if fi, err := wsRoot.Stat(p.Root); err != nil || !fi.IsDir() {
		notes = append(notes, fmt.Sprintf("root %s does not exist; apply skips the project until it does", p.Root))
	}
	data, err := workspace.Marshal(p)
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	printProposal(out, "capture", s, p, data, notes)
	if !write {
		if viaImport(cmd) {
			_, _ = fmt.Fprintf(out, "\n# import it with: cairn project import %s --id %s\n", shellWord(s.Name), p.ID)
		} else {
			_, _ = fmt.Fprintf(out, "\n# save it with: cairn capture %s --id %s --write\n", shellWord(s.Name), p.ID)
		}
		return nil
	}
	if err := wsRoot.MkdirAll(projectsDir(dirs), 0o755); err != nil {
		return err
	}
	if err := wsRoot.CreateExclusive(path, data, 0o644); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("project %s already exists (%s); pick another --id or edit it with: cairn project edit %s", p.ID, path, p.ID)
		}
		return err
	}
	if _, err := historyStore(dirs).Append("capture", fmt.Sprintf("capture session %s as project %s", s.Name, p.ID),
		[]history.FileChange{{Path: path, After: data, AfterExists: true}}); err != nil {
		return fmt.Errorf("project written to %s but not recorded in history: %w", path, err)
	}
	_, _ = fmt.Fprintf(out, "\nwrote %s\nRun: cairn sync --plan %s\n", path, p.ID)
	return nil
}

// printProposal writes a header (naming the command verb), the TOML body (never styled) and the
// notes. Header and notes are TOML comments, so plain output can be saved
// as a project file as it is.
func printProposal(w io.Writer, verb string, s tmux.Session, p workspace.Project, data []byte, notes []string) {
	st, styled := styleFor(w)
	panes := 0
	for _, win := range s.Windows {
		panes += len(win.Panes)
	}
	head := fmt.Sprintf("# cairn %s: tmux session %q -> project %s (%s, %s)", verb, s.Name, p.ID,
		ui.Plural(len(s.Windows), "window", "windows"), ui.Plural(panes, "pane", "panes"))
	if styled {
		head = st.Bold(head)
	}
	_, _ = fmt.Fprintln(w, head)
	_, _ = fmt.Fprintln(w)
	_, _ = w.Write(data)
	if len(notes) > 0 {
		_, _ = fmt.Fprintln(w)
		for _, n := range notes {
			line := "# note: " + oneLine(n)
			if styled {
				line = st.Yellow(line)
			}
			_, _ = fmt.Fprintln(w, line)
		}
	}
}

// shellWord quotes s for a POSIX shell when it is not a plain word.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-.,/+=@%") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// oneLine keeps a note on one comment line.
func oneLine(s string) string {
	return strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
}
