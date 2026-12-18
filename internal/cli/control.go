package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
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
	cmd.Example = "  cairn agent restart \"fix login\""
	open := cmd.RunE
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
	return cmd
}

// newProjectStopCmd is "project stop": close the project's tmux session
// (its windows and the tools in them). Only a session cairn manages (its
// marker names the project) is ever closed. Not undoable: cairn open
// starts the session again, with the conversations bound to it.
func newProjectStopCmd() *cobra.Command {
	var yes, plan bool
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
			snap, err := drv.Snapshot(ctxOf(cmd))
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
			if plan {
				_, _ = fmt.Fprintf(out, "would close the %s\nnot undoable; cairn open %s starts it again\n", what, id)
				return nil
			}
			if !yes {
				if !interactive(cmd.InOrStdin()) {
					return fmt.Errorf("closing the %s needs confirmation: re-run with --yes", what)
				}
				ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, "Close the "+what+"?")
				if err != nil {
					return err
				}
				if !ok {
					_, _ = fmt.Fprintln(out, "nothing stopped")
					return nil
				}
			}
			if err := drv.KillSession(ctxOf(cmd), s.ID); err != nil {
				return fmt.Errorf("tmux session %s was not closed: %w", s.Name, err)
			}
			_, _ = fmt.Fprintf(out, "stopped project %s: closed its tmux session %s (not undoable; cairn open %s starts it again)\n", id, s.Name, id)
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask (also while conversations run in it)")
	cmd.Flags().BoolVar(&plan, "plan", false, "only say what would be closed")
	return cmd
}
