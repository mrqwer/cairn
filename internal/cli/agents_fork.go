package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents"
	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/task"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
)

func newAgentsForkCmd() *cobra.Command {
	var name, profileName string
	var now bool
	cmd := &cobra.Command{
		Use:   "fork <id|name>",
		Short: "Fork a conversation with the tool's own fork, in a new pane of its project",
		Long: "Fork a conversation with the tool's own fork (claude --fork-session, codex fork): the new\n" +
			"conversation starts with the history of the old one and goes its own way. It is recorded\n" +
			"as forked from the old one, in the same project, task and directory, in a new agent pane.\n" +
			"A tool whose adapter declares no fork is refused; cairn never copies a conversation itself.\n\n" +
			"cairn undo of this removes the pane binding only; the record stays listed.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			parent, err := e.resolve(args[0])
			if err != nil {
				return err
			}
			a, ok := e.adapter(parent.Tool)
			if !ok {
				return fmt.Errorf("no adapter for tool %q (see: cairn agents doctor)", parent.Tool)
			}
			if !a.Capabilities.Fork {
				return fmt.Errorf("%s has no native fork (its adapter declares none); cairn does not copy conversations itself", a.Name)
			}
			title := ui.SafeLine(convTitle(parent))
			switch {
			case parent.NativeID == "":
				return fmt.Errorf("%s cannot be forked: the tool's id is not known yet (start it once)", title)
			case !agents.ValidNativeID(parent.NativeID):
				return fmt.Errorf("%s cannot be forked: the tool's id %q is not usable", title, parent.NativeID)
			case !agents.ShouldResume(wsRoot, e.dirs.Home, a, parent):
				return fmt.Errorf("%s cannot be forked: %s has not saved it yet (it has no transcript)", title, a.Name)
			case parent.Project == "":
				return fmt.Errorf("%s has no project; resume it in one first (cairn agents resume %s --cwd <dir>)", title, parent.ID)
			}
			if err := checkProfileFlag(profileName); err != nil {
				return err
			}
			ws, err := loadWorkspace()
			if err != nil {
				return err
			}
			p, err := ws.RequireProject(parent.Project)
			if err != nil {
				return err
			}
			var tk task.Task
			if parent.Task != "" {
				ts, err := view.LoadTasks(envFor(e.dirs), cmd.ErrOrStderr())
				if err != nil {
					return err
				}
				if tk, err = task.Find(ts, parent.Task); err != nil {
					return err
				}
			}
			if profileName == "" {
				profileName = parent.Profile
			}
			setup, err := e.launchProfile(a, p, profileName, tk.Profile)
			if err != nil {
				return err
			}
			t := time.Now().UTC()
			c := conv.Conversation{ID: conv.NewID(t, nil), Tool: a.Name, Account: parent.Account, Name: name, Purpose: parent.Purpose,
				Project: parent.Project, Task: parent.Task, Cwd: parent.Cwd, Worktree: parent.Worktree, Branch: parent.Branch,
				Profile: profileName, Risk: len(setup.risky) > 0, State: conv.StateStarting, CreatedAt: t, LastActivityAt: t,
				ForkedFrom: parent.ID, ForkedFromNative: parent.NativeID}
			if a.Capabilities.PreassignID {
				c.NativeID = agents.NewNativeID()
			}
			switch {
			case c.Name != "":
			case parent.Name != "":
				c.Name = parent.Name + "-fork-" + strings.ToLower(c.ID[len(c.ID)-4:])
			default: // as agents new names an unnamed conversation
				c.Name = a.Name + "-" + strings.ToLower(c.ID[len(c.ID)-6:])
			}
			if err := checkConvName(c.Name, false); err != nil {
				return err
			}
			if err := e.store.Put(c); err != nil {
				return err
			}
			if err := e.store.SeedCurated(c.ID); err != nil {
				return err
			}
			key, err := e.bind(cmd, c, nil, "agents.fork", fmt.Sprintf("fork agent %s into %s (%s) in %s", title, c.Name, a.Name, p.ID))
			if err != nil {
				return err
			}
			if now {
				if err := agents.RequestStart(e.store, c.ID); err != nil {
					return err
				}
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "forked %s into %s (%s, %s) in %s, pane %s\n", title, ui.SafeLine(c.Name), c.ID, a.Name, p.ID, key)
			setup.report(out, a.Name, p.ID)
			e.admitNew(out, cmd.ErrOrStderr(), c)
			running, err := applyProject(cmd, p.ID, false)
			if err != nil {
				return err
			}
			if !running {
				_, _ = fmt.Fprintf(out, "the session of %s is not running; start it with: cairn open %s\n", p.ID, p.ID)
			} else if !now {
				_, _ = fmt.Fprintln(out, "the fork starts when you attach to the session (or use --now)")
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "name of the fork (default: <name>-fork-<id suffix>, or <tool>-<id suffix> for an unnamed one)")
	f.StringVar(&profileName, "profile", "", "profile (default: the forked conversation's)")
	f.BoolVar(&now, "now", false, "start the fork at once instead of on first attach")
	return cmd
}
