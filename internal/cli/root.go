// Package cli defines the cairn command tree.
package cli

import (
	"os"
	"slices"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/reconcile"
)

// Agent panes run this executable (read on every plan, so test seams on
// exePath apply).
func init() { reconcile.AgentCommand = agentSelf }

// Version is injected at build time with -ldflags -X.
var Version = "dev"

// NewRootCmd builds the root cairn command.
func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "cairn",
		Short:         "cairn: declarative host and tooling management",
		SilenceUsage:  true,
		SilenceErrors: true,
		// main cancels the context on SIGINT/SIGTERM; a command that has
		// not started yet does not start.
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			running.Store(cmd)
			noteDeprecated(cmd)
			return ctxOf(cmd).Err()
		},
		// On a terminal plain cairn is the TUI; otherwise the help.
		RunE: func(cmd *cobra.Command, _ []string) error {
			if uiTerminal() && os.Getenv("TERM") != "dumb" {
				return runUI(cmd, "", "", uiFlags{})
			}
			return cmd.Help()
		},
	}
	root.Version = Version
	root.SetVersionTemplate("cairn {{.Version}}\n")
	// Plain cairn runs (the TUI on a terminal), but its help shows the usage
	// "cairn [command]" and only the grouped daily commands; subcommands
	// render as by default. A footer annotation is printed under any help.
	root.SetUsageTemplate("{{if .HasParent}}" + root.UsageTemplate() + "{{else}}" + rootUsage + "{{end}}" +
		`{{with index .Annotations "` + annFooter + `"}}{{.}}
{{end}}`)
	root.PersistentFlags().String("socket", "", "tmux server socket name (tmux -L); default $CAIRN_TMUX_SOCKET, else tmux's default server")
	root.AddGroup(&cobra.Group{ID: "daily", Title: "Daily:"}, &cobra.Group{ID: "nouns", Title: "Nouns:"})
	// The daily set (spec ux-v2 §6, owner's addendum): all the main help
	// shows, in this order.
	for i, c := range []*cobra.Command{newWsOpenCmd(), newUICmd(), newWebCmd(), newWsStatusCmd(), newUndoCmd(), newDoctorCmd()} {
		c.GroupID = "daily"
		root.AddCommand(annotate(c, annOrder, strconv.Itoa(i)))
	}
	agent, account := newAgentsCmd(), renamed(newAccountsCmd(), "account")
	agent.GroupID, account.GroupID = "nouns", "nouns"
	root.AddCommand(annotate(agent, annOrder, "0"), annotate(account, annOrder, "1"))
	// Current, listed by cairn system --help.
	for _, c := range []*cobra.Command{renamed(newAgentsNewCmd(), "new"), newLsCmd(), newFindCmd(), newSyncCmd(), newHistoryCmd(),
		newProjectCmd(), newTaskCmd(), newConfigCmd(), newHostCmd(),
		renamed(newKnowledgeCmd(), "note"), newWipCmd()} {
		c.Hidden = true
		root.AddCommand(c)
	}
	// Old spellings: hidden, still working, each noting the new one.
	knowledge := oldSpelling(newKnowledgeCmd(), "knowledge", "note")
	knowledge.Aliases = []string{"kb"}
	root.AddCommand(oldSpelling(newAgentsCmd(), "agents", "agent"), oldSpelling(newAccountsCmd(), "accounts", "account"), knowledge,
		oldSpelling(newAdoptCmd(), "adopt", "project import"), annotate(oldSpelling(newCaptureCmd(), "capture", "project import --print"), annNow+" --write", "project import --keep"),
		silent(oldSpelling(newWsUpCmd(), "up", "sync")), oldSpelling(newWsPlanCmd(), "plan", "sync --plan"),
		oldSpelling(newWsApplyCmd(false), "apply", "sync"), oldSpelling(newVersionCmd(), "version", "--version"),
		silent(oldSpelling(newEventCmd(), "event", "system event")), oldSpelling(newNvimCmd(), "nvim", "system nvim"),
		oldSpelling(newTmuxCmd(), "tmux", "system tmux"), oldSpelling(newInitCmd(), "init", "system init"))
	root.CompletionOptions.HiddenDefaultCmd = true
	root.InitDefaultHelpCmd()
	for _, c := range root.Commands() {
		if c.Name() == "help" {
			c.Hidden = true
		}
	}
	system := newSystemCmd(root)
	system.Hidden = true
	root.AddCommand(system)
	annotate(root, annFooter, "\nMore: cairn system --help")
	return root
}

// annOrder places a command in the main help (lower first; unset last).
const annOrder = "cairn.order"

func init() {
	cobra.AddTemplateFunc("listed", func(cs []*cobra.Command) []*cobra.Command {
		rank := func(c *cobra.Command) int {
			if n, err := strconv.Atoi(c.Annotations[annOrder]); err == nil {
				return n
			}
			return len(cs)
		}
		out := slices.Clone(cs)
		slices.SortStableFunc(out, func(a, b *cobra.Command) int { return rank(a) - rank(b) })
		return out
	})
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the cairn version (now: cairn --version)",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			cmd.Printf("cairn %s\n", Version)
		},
	}
}

// newSystemCmd is "cairn system": the plumbing (hooks, editor and tmux
// integration, first set-up, completion), and in its help every other
// command the main help leaves out.
func newSystemCmd(root *cobra.Command) *cobra.Command {
	cmd := &cobra.Command{Use: "system", Short: "Plumbing and every command the main help leaves out"}
	completion := &cobra.Command{
		Use:       "completion bash|zsh|fish|powershell",
		Short:     "Print the shell completion script",
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		RunE: func(c *cobra.Command, args []string) error {
			out := c.OutOrStdout()
			switch args[0] {
			case "bash":
				return root.GenBashCompletionV2(out, true)
			case "zsh":
				return root.GenZshCompletion(out)
			case "fish":
				return root.GenFishCompletion(out, true)
			}
			return root.GenPowerShellCompletionWithDesc(out)
		},
	}
	cmd.AddCommand(silent(newEventCmd()), newPokeCmd(), newNvimCmd(), newTmuxCmd(), newInitCmd(), completion)
	return annotate(cmd, annFooter, "\nMore commands (each has --help):\n"+moreList(root, "help", "completion"))
}

// rootUsage is the main help's body: the command groups, then the flags.
const rootUsage = `Usage:
  {{.CommandPath}} [command]
{{range $group := .Groups}}
{{.Title}}{{range listed $.Commands}}{{if (and (eq .GroupID $group.ID) .IsAvailableCommand)}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}
{{end}}
Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}
`
