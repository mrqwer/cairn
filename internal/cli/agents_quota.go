package cli

import (
	"fmt"
	"sort"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/profile"
	"github.com/mrqwer/cairn/internal/ui"
)

func newAgentsQuotaCmd() *cobra.Command {
	var asJSON bool
	var tool string
	cmd := &cobra.Command{
		Use:   "quota",
		Short: "Plan limits and how much of them is used, where a tool writes them locally",
		Long: "Shows each tool's plan limits as the tool itself last wrote them on this machine (no network):\n" +
			"codex writes its rate limits (5-hour and weekly windows) into its session files; the newest one\n" +
			"is read. A tool that keeps nothing cairn can read (claude, agy) is shown as unknown. The figures\n" +
			"are as of the time shown; a window whose reset time has passed has started again since.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			names := make([]string, 0, len(e.adapters))
			for n := range e.adapters {
				if tool == "" || n == tool {
					names = append(names, n)
				}
			}
			if len(names) == 0 {
				return fmt.Errorf("unknown tool %q", tool)
			}
			sort.Strings(names)
			now := time.Now()
			qs := make([]profile.Quota, 0, len(names))
			for _, n := range names {
				qs = append(qs, profile.ReadQuota(wsRoot, e.dirs.Home, e.adapters[n], now))
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, qs)
			}
			for _, q := range qs {
				if q.Status != profile.QuotaKnown {
					_, _ = fmt.Fprintf(out, "%s: unknown (%s)\n", ui.SafeLine(q.Tool), ui.SafeLine(q.Reason))
					continue
				}
				head := ui.SafeLine(q.Tool) + ":"
				if q.Plan != "" {
					head += " plan " + ui.SafeLine(q.Plan) + ","
				}
				_, _ = fmt.Fprintf(out, "%s as of %s (%s)\n", head, q.AsOf.Local().Format("2006-01-02 15:04"), ui.SafeLine(q.File))
				for _, l := range q.Limits {
					resets := ""
					switch {
					case l.ResetsAt.IsZero():
					case l.Reset:
						resets = ", reset at " + l.ResetsAt.Local().Format("2006-01-02 15:04") + " (used since: unknown)"
					default:
						resets = ", resets " + l.ResetsAt.Local().Format("2006-01-02 15:04")
					}
					_, _ = fmt.Fprintf(out, "  %s %s: %g%% used, %s window%s\n", ui.SafeLine(l.ID), l.Window,
						l.UsedPercent, windowSpan(l.WindowMinutes), resets)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	cmd.Flags().StringVar(&tool, "tool", "", "only this tool")
	return cmd
}

// windowSpan is a window length: "5h", "7d", "90min".
func windowSpan(min int) string {
	switch {
	case min <= 0:
		return "?"
	case min%(24*60) == 0:
		return fmt.Sprintf("%dd", min/(24*60))
	case min%60 == 0:
		return fmt.Sprintf("%dh", min/60)
	}
	return fmt.Sprintf("%dmin", min)
}
