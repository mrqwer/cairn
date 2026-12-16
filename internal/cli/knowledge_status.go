package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
)

func newKnowledgeStatusCmd() *cobra.Command {
	var project string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Notes whose anchored code changed, with why (exit 0: stale is information)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadKnowledge()
			if err != nil {
				return safeErr(err)
			}
			sums, rep, err := e.Store.StatusReport(cmd.Context(), knowledge.Filter{Project: project})
			if err != nil {
				return safeErr(err)
			}
			out := cmd.OutOrStdout()
			busyNotice(cmd.ErrOrStderr(), rep)
			if asJSON {
				return writeJSON(out, view.KnowledgeStatusJSONOf(sums, rep.Skipped))
			}
			c := view.CountStatus(sums)
			_, _ = fmt.Fprintf(out, "notes %d · stale %d · unknown %d · skipped %d\n", c.Notes, c.Stale, c.Unknown, len(rep.Skipped))
			for _, s := range view.StaleItems(sums) {
				for _, a := range s.Anchors {
					if !knowledge.IsStale(a.State) {
						continue
					}
					line := fmt.Sprintf("%s  %s  %s", ui.SafeLine(s.Ref), ui.SafeLine(a.Target), ui.SafeLine(a.State))
					if a.Why != "" {
						line += "  " + ui.SafeLine(a.Why)
					}
					_, _ = fmt.Fprintln(out, line)
				}
				_, _ = fmt.Fprintf(out, "  fix: %s\n", ui.SafeLine(view.FixCommand(s)))
			}
			printKnowledgeSkips(out, rep.Skipped)
			return nil
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "only this project")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}
