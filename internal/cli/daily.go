package cli

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// The daily verbs of spec ux-v2 §6 that combine older commands.

// newSyncCmd is "cairn sync": cairn apply (start what is missing, make tmux
// match the configs); --plan shows the plan only.
func newSyncCmd() *cobra.Command {
	var plan, prune, yes, asJSON bool
	cmd := &cobra.Command{
		Use:   "sync [<project>]",
		Short: "Start the projects and make tmux match their configs; --plan only shows what would change",
		Example: "  cairn sync\n" +
			"  cairn sync api --plan\n" +
			"  cairn sync --prune --yes",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if plan {
				if yes {
					return errors.New("--yes only applies without --plan")
				}
				return delegate(cmd, newWsPlanCmd(), append(boolFlag("prune", prune), boolFlag("json", asJSON)...), args)
			}
			if asJSON {
				return errors.New("--json only applies with --plan")
			}
			flags := append(boolFlag("prune", prune), boolFlag("yes", yes)...)
			if revs := expectedRevs(cmd); revs != nil {
				flags = append(flags, "--expect-rev="+strings.Join(revs, ","))
			}
			return delegate(cmd, newWsApplyCmd(true), flags, args)
		},
	}
	cmd.Flags().BoolVar(&plan, "plan", false, "only show what would change")
	cmd.Flags().BoolVar(&prune, "prune", false, "also remove managed windows and panes no longer configured (idle shells only; asks first)")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask before destructive changes")
	cmd.Flags().BoolVar(&asJSON, "json", false, "with --plan: machine-readable output")
	addExpectRev(cmd, new([]string)) // the project's, passed on to apply
	return cmd
}

// recentPerProject is how many conversations cairn ls shows per project.
const recentPerProject = 3

// newLsCmd is "cairn ls": the projects, then each one's latest
// conversations; --agents lists conversations only (cairn agent ls).
func newLsCmd() *cobra.Command {
	var agentsOnly, all bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List projects and their latest conversations; --agents: conversations only",
		Example: "  cairn ls\n" +
			"  cairn ls --agents --all",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if agentsOnly {
				return delegate(cmd, newAgentsLsCmd(), boolFlag("all", all), nil)
			}
			if err := delegate(cmd, newProjectLsCmd(), boolFlag("all", all), nil); err != nil {
				return err
			}
			return printRecent(cmd)
		},
	}
	cmd.Flags().BoolVar(&agentsOnly, "agents", false, "list conversations only")
	cmd.Flags().BoolVar(&all, "all", false, "include archived projects (with --agents: archived and empty conversations)")
	return cmd
}

// printRecent prints the latest conversations of each project (config
// order, then those without a project), newest first.
func printRecent(cmd *cobra.Command) error {
	e, err := loadAgents()
	if err != nil {
		return err
	}
	cs, err := e.store.List(conv.Filter{})
	if err != nil {
		return err
	}
	titles := view.ConvTitles(envFor(e.dirs), cs)
	at := func(c conv.Conversation) time.Time {
		if ti, ok := titles[c.ID]; ok {
			return ti.LastActive
		}
		return c.LastActivityAt
	}
	sort.SliceStable(cs, func(i, j int) bool { return at(cs[i]).After(at(cs[j])) })
	byProject := map[string][]conv.Conversation{}
	for _, c := range cs {
		if (!titles[c.ID].NoPrompt || liveState(c.State)) && len(byProject[c.Project]) < recentPerProject {
			byProject[c.Project] = append(byProject[c.Project], c)
		}
	}
	var order []string
	if ws, err := loadWorkspace(); err == nil {
		for _, p := range ws.Projects {
			order = append(order, p.ID)
		}
	}
	order = append(order, "")
	out := cmd.OutOrStdout()
	st, styled := styleFor(out)
	head := fmt.Sprintf("\n%s %s %s %s %s", ui.Pad("PROJECT", 16), ui.Pad("CONVERSATION", 40), ui.Pad("TOOL", 8), ui.Pad("STATE", 9), "AGE")
	if styled {
		head = st.Dim(head)
	}
	printed, now := false, time.Now()
	for _, p := range order {
		for i, c := range byProject[p] {
			if !printed {
				_, _ = fmt.Fprintln(out, head)
				printed = true
			}
			name := ""
			if i == 0 {
				name = p
				if p == "" {
					name = "—"
				}
			}
			age := "-"
			if t := at(c); !t.IsZero() {
				age = view.Age(now.Sub(t))
			}
			_, _ = fmt.Fprintf(out, "%s %s %s %s %s\n", ui.Pad(ui.SafeLine(name), 16), ui.Pad(ui.Truncate(view.ConvLabel(c, titles[c.ID].Title), 40), 40),
				ui.Pad(ui.SafeLine(c.Tool), 8), ui.Pad(c.State, 9), age)
		}
	}
	return nil
}

// newFindCmd is "cairn find": conversations, then notes, grouped.
func newFindCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "find <words...>",
		Short: "Search conversations and notes (every word must match)",
		Example: "  cairn find login cookie\n" +
			"  cairn agent find login --json   # conversations only\n" +
			"  cairn note find login           # notes only",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(strings.Join(args, " ")) == "" {
				return errors.New("empty query")
			}
			out := cmd.OutOrStdout()
			st, styled := styleFor(out)
			header := func(s string) {
				if styled {
					s = st.Bold(s)
				}
				_, _ = fmt.Fprintln(out, s)
			}
			header("Conversations")
			convErr := delegate(cmd, newAgentsFindCmd(), nil, args)
			if convErr != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "conversations: %v\n", convErr)
			}
			_, _ = fmt.Fprintln(out)
			header("Notes")
			var fk knowledgeFlags
			notes := &cobra.Command{Use: "notes", RunE: func(c *cobra.Command, args []string) error {
				return runKnowledgeFind(c, strings.Join(args, " "), &fk)
			}}
			fk.add(notes)
			noteErr := delegate(cmd, notes, nil, args)
			if noteErr != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "notes: %v\n", noteErr)
			}
			if convErr != nil && noteErr != nil {
				return &ExitError{Code: 1}
			}
			return nil
		},
	}
	return cmd
}
