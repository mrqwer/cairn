package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/ui/tui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
)

// tmuxBinding are the lines cairn ui --tmux-binding prints for the user's
// tmux.conf (cairn never edits it): prefix C opens home in a popup, M-p
// the picker (home in filter mode: M-p, type, Enter), M-q the plan usage
// of every account (r refreshes, q closes).
const tmuxBinding = `bind-key C display-popup -E -w 90% -h 85% -d "#{pane_current_path}" "cairn ui --popup"` + "\n" +
	`bind-key -n M-p display-popup -E -w 90% -h 85% -d "#{pane_current_path}" "cairn ui --pick --popup"` + "\n" +
	`bind-key -n M-q display-popup -E -w 84 -h 80% "cairn account usage --popup"`

var (
	// uiTerminal reports whether stdin and stdout are terminals: plain
	// cairn opens the TUI then, else it prints the help.
	uiTerminal = func() bool { return isTerminal(os.Stdin) && isTerminal(os.Stdout) }
	// uiRun opens the TUI on the process's terminal over e.
	uiRun = runTUI
)

func newUICmd() *cobra.Command {
	var (
		screen, project string
		binding         bool
		f               uiFlags
	)
	cmd := &cobra.Command{
		Use:   "ui [--screen S] [--project P] [--pick] [--popup] | --tmux-binding",
		Short: "Open the terminal UI; --tmux-binding prints the tmux popup key",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if binding {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), tmuxBinding)
				return err
			}
			var start view.ScreenID
			if screen != "" {
				id, err := view.ParseScreen(screen)
				if err != nil {
					return err
				}
				start = id
			}
			if f.pick && (start != "" && start != view.ScreenHome || project != "") {
				return fmt.Errorf("--pick opens the home view filtered; drop --screen and --project")
			}
			return runUI(cmd, start, project, f)
		},
	}
	cmd.Flags().StringVar(&screen, "screen", "", "screen to open on (home, workspaces, tasks, knowledge, config, host, history, doctor, settings)")
	cmd.Flags().StringVar(&project, "project", "", "open the Workspaces detail of this project")
	cmd.Flags().BoolVar(&binding, "tmux-binding", false, "print the tmux.conf lines that open cairn ui in a popup, and exit")
	cmd.Flags().BoolVar(&f.pick, "pick", false, "start in filter mode: type to pick a project or conversation, Enter goes there (Esc: letters are keys again)")
	cmd.Flags().BoolVar(&f.popup, "popup", false, "running in a tmux popup: resuming or starting a conversation closes the UI (default: inside tmux with no pane of its own)")
	return cmd
}

// uiFlags are cairn ui's mode flags: --pick starts home in filter mode,
// --popup says the UI runs in a tmux popup.
type uiFlags struct{ pick, popup bool }

// inPopup reports whether the UI runs in a tmux popup: --popup, or a tmux
// client (TMUX) with no pane of its own (a popup's job has no TMUX_PANE).
func inPopup(f uiFlags) bool {
	return f.popup || os.Getenv("TMUX") != "" && os.Getenv("TMUX_PANE") == ""
}

// runUI opens the TUI on start ("": the home view), or on the Workspaces
// detail of project. The project is
// checked first; then a terminal is required (not TERM=dumb).
func runUI(cmd *cobra.Command, start view.ScreenID, project string, f uiFlags) error {
	e, err := viewEnv(cmd)
	if err != nil {
		return err
	}
	if project != "" {
		if start != "" && start != view.ScreenWorkspaces {
			return fmt.Errorf("--project opens the Workspaces detail of a project; drop --screen %s or use --screen %s", start, view.ScreenWorkspaces)
		}
		if err := view.CheckID(project); err != nil {
			return err
		}
		ws, err := view.LoadWorkspace(e)
		if err != nil {
			return err
		}
		if _, err := ws.RequireProject(project); err != nil {
			return err
		}
		start = view.ScreenWorkspaces
	}
	if !uiTerminal() || os.Getenv("TERM") == "dumb" {
		return needsTerminal(cmd)
	}
	// Actions run this binary as a child: resolved once, here, and
	// checked before each run (an upgrade is refused with a restart
	// sentence).
	bin, err := run.ResolveBinary()
	if err != nil {
		return fmt.Errorf("cairn ui cannot find its own binary: %w", err)
	}
	o := tui.Options{Start: start, Project: project, Color: os.Getenv("NO_COLOR") == "", Server: e.Socket,
		Runner: run.NewRunner(bin, "ui", "tui", e.Socket, os.Environ()), Tools: uiTools(e), Pick: f.pick, Popup: inPopup(f),
		NoTmux:  os.Getenv("TMUX") == "",
		Modules: moduleSet(), Import: func(ctx context.Context, progress func(view.ImportProgress)) error {
			_, err := autoImport(ctx, progress)
			return err
		}}
	// The TUI ends on its own signals (term events: SIGTERM, SIGHUP, and
	// SIGINT only while it owns the terminal). The command context ends on
	// any SIGINT, and a handoff child's Ctrl-C reaches this process too
	// (they share the terminal's process group): it must not end the UI.
	err = uiRun(context.WithoutCancel(ctxOf(cmd)), e, o)
	if errors.Is(err, term.ErrNotTerminal) {
		return needsTerminal(cmd)
	}
	// A terminating signal ended it (the terminal is restored): exit
	// 128 + its number, as a shell reports it.
	var se *tui.SignalError
	if errors.As(err, &se) {
		if sig, ok := se.Signal.(syscall.Signal); ok {
			return &ExitError{Code: 128 + int(sig)}
		}
		return &ExitError{Code: 1}
	}
	return err
}

// uiTools are the agent tools a new task can start: the adapters' names
// (none when they cannot be read; the form then says so).
func uiTools(e view.Env) []string {
	as, _, err := adapter.Load(e.Root, e.Dirs)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(as))
	for _, a := range as {
		names = append(names, a.Name)
	}
	return names
}

// needsTerminal says cairn ui needs a terminal and exits 1.
func needsTerminal(cmd *cobra.Command) error {
	_, _ = fmt.Fprintln(cmd.ErrOrStderr(), term.ErrNotTerminal.Error())
	return &ExitError{Code: 1}
}

// runTUI runs the TUI on stdin/stdout until the user quits; the terminal
// is restored on every way out, a panic included.
func runTUI(ctx context.Context, e view.Env, o tui.Options) (err error) {
	t, err := term.Open(os.Stdin, os.Stdout, os.Getenv)
	if err != nil {
		return err
	}
	defer term.Guard(t)
	src := view.NewSource(e)
	return tui.Run(ctx, t, tui.New(src, o), src, view.NewWatcher(e, time.Now))
}
