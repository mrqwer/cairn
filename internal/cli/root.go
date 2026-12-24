// Package cli defines the cairn command tree.
package cli

import (
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/reconcile"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// Agent panes run this executable (read on every plan, so test seams on
// exePath apply).
func init() { reconcile.AgentCommand = agentSelf }

// Version is injected at build time with -ldflags -X; "dev" otherwise
// (cairn --version then reports what the build info knows).
var Version = "dev"

// readBuildInfo is the binary's build info (nil when there is none).
func readBuildInfo() *debug.BuildInfo {
	info, _ := debug.ReadBuildInfo()
	return info
}

// buildVersion is ld (the -ldflags version) unless it is "dev"; then the
// module version of a go install build, else dev-<commit>[-dirty] of a
// go build in a checkout, else "dev".
func buildVersion(ld string, info *debug.BuildInfo) string {
	if ld != "dev" || info == nil {
		return ld
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	rev, dirty := "", ""
	for _, s := range info.Settings {
		switch {
		case s.Key == "vcs.revision":
			rev = s.Value[:min(12, len(s.Value))]
		case s.Key == "vcs.modified" && s.Value == "true":
			dirty = "-dirty"
		}
	}
	if rev == "" {
		return ld
	}
	return ld + "-" + rev + dirty
}

// NewRootCmd builds the root cairn command.
func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "cairn",
		Short:         "cairn: every AI agent conversation and project, in a terminal UI and a browser",
		SilenceUsage:  true,
		SilenceErrors: true,
		// main cancels the context on SIGINT/SIGTERM; a command that has
		// not started yet does not start.
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Annotations[annGroup] != "" {
				return nil // a group's help or unknown subcommand: nothing runs
			}
			// Before anything is written: the one-time upgrade stamp.
			stampBaseline()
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
	root.Version = buildVersion(Version, readBuildInfo())
	root.SetVersionTemplate("cairn {{.Version}}\n")
	// Plain cairn runs (the TUI on a terminal), but its help shows the usage
	// "cairn [command]" and only the grouped daily commands; subcommands
	// render as by default. A footer annotation is printed under any help.
	root.SetUsageTemplate("{{if .HasParent}}" + root.UsageTemplate() + "{{else}}" + rootUsage + "{{end}}" +
		`{{with index .Annotations "` + annFooter + `"}}{{.}}
{{end}}`)
	root.PersistentFlags().String("socket", "", "tmux socket (-L); default $CAIRN_TMUX_SOCKET")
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
	// The project board: tasks per project (its notes are cairn note,
	// listed by cairn system --help).
	todo := newTodoCmd()
	todo.GroupID = "nouns"
	root.AddCommand(annotate(todo, annOrder, "2"))
	// The team hub (v4.1): hub and handoff.
	for i, c := range newHubCmds() {
		c.GroupID = "nouns"
		root.AddCommand(annotate(c, annOrder, strconv.Itoa(3+i)))
	}
	// Current, listed by cairn system --help.
	for _, c := range []*cobra.Command{renamed(newAgentsNewCmd(), "new"), newLsCmd(), newFindCmd(), newSyncCmd(), newHistoryCmd(),
		newProjectCmd(), newTaskCmd(), newNoteCmd(), newConfigCmd(), newSettingsCmd(), newMCPCmd()} {
		c.Hidden = true
		root.AddCommand(c)
	}
	// Old spellings: hidden, still working, each noting the new one.
	root.AddCommand(oldSpelling(newAgentsCmd(), "agents", "agent"), oldSpelling(newAccountsCmd(), "accounts", "account"),
		oldSpelling(newAdoptCmd(), "adopt", "project import"), annotate(oldSpelling(newCaptureCmd(), "capture", "project import --print"), annNow+" --write", "project import --keep"),
		silent(oldSpelling(newWsUpCmd(), "up", "sync")), oldSpelling(newWsPlanCmd(), "plan", "sync --plan"),
		oldSpelling(newWsApplyCmd(false), "apply", "sync"), oldSpelling(newVersionCmd(), "version", "--version"),
		silent(oldSpelling(newEventCmd(), "event", "system event")), oldSpelling(newTmuxCmd(), "tmux", "system tmux"))
	// cairn init: listed while this home is not set up (spec v3 §3.5).
	setup := annotate(newSetupCmd(), annOrder, "6")
	setup.GroupID = "daily"
	root.AddCommand(setup)
	rootHelp := root.HelpFunc()
	root.SetHelpFunc(func(c *cobra.Command, args []string) {
		if c == root {
			dirs, err := xdg.Resolve(os.Getenv)
			setup.Hidden = err != nil || setUpAlready(dirs) != ""
		}
		rootHelp(c, args)
	})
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
	annotate(root, annFooter, "\nMore: cairn system --help · change a setting: cairn settings <key> <value>")
	strictGroups(root)
	return root
}

// annGroup marks a group command strictGroups gave a run of its own.
const annGroup = "cairn.group"

// strictGroups makes every group command under root (it has subcommands
// and no run of its own) refuse an unknown subcommand: alone it shows its
// help, as before; with any argument it is an error naming it (exit 1),
// not the help with exit 0.
func strictGroups(c *cobra.Command) {
	for _, sub := range c.Commands() {
		strictGroups(sub)
	}
	if !c.HasParent() || !c.HasSubCommands() || c.Run != nil || c.RunE != nil {
		return
	}
	annotate(c, annGroup, "1")
	c.Args = cobra.ArbitraryArgs
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return cmd.Help()
		}
		return fmt.Errorf("unknown command %q for %q; see: %s --help", args[0], cmd.CommandPath(), cmd.CommandPath())
	}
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
			cmd.Printf("cairn %s\n", buildVersion(Version, readBuildInfo()))
		},
	}
}

// newSystemCmd is "cairn system": the plumbing (hooks, tmux integration,
// completion), and in its help every other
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
	cmd.AddCommand(silent(newEventCmd()), newPokeCmd(), newTmuxCmd(), newTrashCmd(), newDemoCmd(), completion)
	// The list is worked out when the help shows, never on an ordinary run.
	help := cmd.HelpFunc()
	cmd.SetHelpFunc(func(c *cobra.Command, args []string) {
		if c == cmd {
			annotate(cmd, annFooter, "\nMore commands (each has --help):\n"+moreList(root, "help", "completion", "system"))
		}
		help(c, args)
	})
	return cmd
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
