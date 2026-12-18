package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/agents"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// The control surface (spec v4 "Control surface"): the two verbs the
// existing commands lacked, a conversation's restart and a project's
// session stop.

// newAgentsRestartCmd is "agent restart": the tool of a running
// conversation is stopped and resumed at once in the same pane (the
// switch request, with the account it is on); one that does not run is
// opened in its pane, without moving the tmux client.
func newAgentsRestartCmd() *cobra.Command {
	cmd := renamed(newAgentsResumeCmd(), "restart")
	cmd.Use = "restart <id|name>"
	cmd.Short = "Restart a conversation's tool in its pane (the same conversation resumes); not running: open it"
	cmd.Example = "  cairn agent restart \"fix login\"\n" +
		"  cairn agent restart \"fix login\" --yes   # also while it works"
	open := cmd.RunE
	var yes bool
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		e, err := loadAgents()
		if err != nil {
			return err
		}
		c, err := e.resolve(args[0])
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		rel, err := agents.AcquireConvLocks(e.store, c)
		if err == nil {
			rel()
			_, _ = fmt.Fprintf(out, "%s does not run: opening it in its pane\n", convTitle(c))
			if err := cmd.Flags().Set("no-switch", "true"); err != nil {
				return err
			}
			return open(cmd, []string{c.ID})
		}
		var el conv.ErrLocked
		if !errors.As(err, &el) {
			return fmt.Errorf("%s: cannot take the conversation lock: %w", convTitle(c), err)
		}
		if c.NativeID == "" {
			return fmt.Errorf("%s runs, but its %s id is not known yet, so a restart would start a new conversation; "+
				"wait until it is found (or run cairn agent import), then restart again", convTitle(c), c.Tool)
		}
		if busy := restartCuts(c); busy != "" && !yes {
			if !interactive(cmd.InOrStdin()) {
				return fmt.Errorf("%s is %s: a restart cuts that off; re-run with --yes", convTitle(c), busy)
			}
			ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, fmt.Sprintf("Restart %s? It is %s: a restart cuts that off.", convTitle(c), busy))
			if err != nil {
				return err
			}
			if !ok {
				_, _ = fmt.Fprintln(out, "nothing restarted")
				return nil
			}
		}
		acct := c.Account
		if acct == "" {
			acct = "main"
		}
		if err := agents.RequestSwitch(e.store, c.ID, acct); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "stopping %s in its pane...\n", convTitle(c))
		for deadline := time.Now().Add(switchWait); agents.SwitchPending(e.store, c.ID); {
			if time.Now().After(deadline) {
				if agents.CancelSwitch(e.store, c.ID) {
					return fmt.Errorf("%s runs, but no cairn pane took the restart (started by hand?); exit the tool, then: cairn agent open %s", convTitle(c), c.ID)
				}
				break
			}
			select {
			case <-ctxOf(cmd).Done():
				if agents.CancelSwitch(e.store, c.ID) {
					return &ExitError{Code: exitInterrupted}
				}
			case <-time.After(100 * time.Millisecond):
			}
		}
		_, _ = fmt.Fprintf(out, "restarted %s: its pane resumes it; go to it with: cairn agent open %s\n", convTitle(c), c.ID)
		return nil
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask when it works or waits on a permission prompt")
	return cmd
}

// restartCuts names what a restart of running conversation c cuts off:
// its turn ("working") or a permission prompt; "" when it is idle.
func restartCuts(c conv.Conversation) string {
	switch {
	case c.State == conv.StateWorking:
		return c.State
	case c.State == conv.StateWaiting && c.WaitingFor == conv.WaitingPermission:
		return "waiting on a permission prompt"
	}
	return ""
}

// newProjectStopCmd is "project stop": close the project's tmux session
// (its windows and the tools in them). Only a session cairn manages (its
// marker names the project) is ever closed. A pane that runs a program
// (unsaved work there would be lost) or the session the command runs in
// (its own terminal would close) needs --force. Not undoable: cairn open
// starts the session again, with the conversations bound to it.
func newProjectStopCmd() *cobra.Command {
	var yes, plan, force bool
	cmd := &cobra.Command{
		Use:   "stop <id>",
		Short: "Stop a project's tmux session and the tools in it (cairn open starts it again)",
		Example: "  cairn project stop api --plan   # what would be closed\n" +
			"  cairn project stop api          # asks y/N",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			ws, err := loadWorkspace()
			if err != nil {
				return err
			}
			if _, err := ws.RequireProject(id); err != nil {
				return err
			}
			drv, err := newDriver(socketName(cmd))
			if err != nil {
				return err
			}
			ctx := ctxOf(cmd)
			snap, err := drv.Snapshot(ctx)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			s, ok := liveSession(snap, id)
			if !ok {
				_, _ = fmt.Fprintf(out, "project %s has no tmux session that cairn manages; nothing to stop\n", id)
				return nil
			}
			running, err := runningConvs(id)
			if err != nil {
				return err
			}
			what := fmt.Sprintf("tmux session %s of project %s (%d windows)", s.Name, id, len(s.Windows))
			if len(running) > 0 {
				what += "; it stops the running conversations " + strings.Join(running, ", ")
			}
			risks := busyPanes(s)
			for i, b := range risks {
				risks[i] = view.StopUnsaved + b
			}
			if callerSession(ctx, drv, snap) == s.ID {
				risks = append(risks, view.StopOwn+"the terminal this command runs in closes too")
			}
			if plan {
				_, _ = fmt.Fprintf(out, "would close the %s\n", what)
				for _, r := range risks {
					_, _ = fmt.Fprintf(out, "  %s\n", r)
				}
				if len(risks) > 0 {
					_, _ = fmt.Fprintln(out, "  (closing it anyway needs --force)")
				}
				_, _ = fmt.Fprintf(out, "not undoable; cairn open %s starts it again\n", id)
				return nil
			}
			if len(risks) > 0 && !force {
				return fmt.Errorf("not closing the %s: %s; re-run with --force to close it anyway", what, strings.Join(risks, "; "))
			}
			if !yes {
				if !interactive(cmd.InOrStdin()) {
					return fmt.Errorf("closing the %s needs confirmation: re-run with --yes", what)
				}
				q := "Close the " + what + "?"
				if len(risks) > 0 {
					q = "Close the " + what + "?\n  " + strings.Join(risks, "\n  ") + "\nClose it anyway?"
				}
				ok, err := ask(ctx, cmd.InOrStdin(), out, q)
				if err != nil {
					return err
				}
				if !ok {
					_, _ = fmt.Fprintln(out, "nothing stopped")
					return nil
				}
			}
			if err := drv.KillSession(ctx, s.ID); err != nil {
				return fmt.Errorf("tmux session %s was not closed: %w", s.Name, err)
			}
			_, _ = fmt.Fprintf(out, "stopped project %s: closed its tmux session %s (not undoable; cairn open %s starts it again)\n", id, s.Name, id)
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask (also while conversations run in it)")
	cmd.Flags().BoolVar(&plan, "plan", false, "only say what would be closed")
	cmd.Flags().BoolVar(&force, "force", false, "close it also when a pane runs a program (unsaved work) or it is the session this runs in")
	return cmd
}

// busyPanes names the live panes of s whose foreground command is a
// program: not a shell, not cairn itself and not a conversation's pane
// (cairn stops and resumes those). Closing them loses what they hold.
func busyPanes(s tmux.Session) []string {
	var out []string
	for _, w := range s.Windows {
		for _, p := range w.Panes {
			if p.Dead || p.Agent != "" || p.Cmd == "" || p.Cmd == "cairn" || tmux.IsShell(p.Cmd) {
				continue
			}
			out = append(out, fmt.Sprintf("window %s (pane %s) runs %s", w.Name, p.ID, p.Cmd))
		}
	}
	return out
}

// callerSession is the id of the session of snap the command runs in:
// TMUX names drv's server and TMUX_PANE a pane of it (else the session
// TMUX names). "" outside tmux or on another server.
func callerSession(ctx context.Context, drv wsDriver, snap tmux.Snapshot) string {
	sock := tmuxClientSocket()
	if sock == "" {
		return ""
	}
	if same, err := onServerOf(ctx, drv, sock); err != nil || !same {
		return ""
	}
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		for _, s := range snap.Sessions {
			for _, w := range s.Windows {
				for _, p := range w.Panes {
					if p.ID == pane {
						return s.ID
					}
				}
			}
		}
	}
	parts := strings.Split(os.Getenv("TMUX"), ",")
	if n := parts[len(parts)-1]; len(parts) == 3 && n != "" {
		return "$" + n
	}
	return ""
}
