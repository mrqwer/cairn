package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/ui"
)

type statusCounts struct{ notes, stale, unknown int }

// countStatus: notes is every evaluated note; stale counts notes with a
// changed, moved or deleted anchor, unknown notes with an anchor that cannot
// be checked (a note can be in both).
func countStatus(sums []knowledge.Summary) statusCounts {
	c := statusCounts{notes: len(sums)}
	for _, s := range sums {
		hard, unk := false, false
		for _, a := range s.Anchors {
			switch a.State {
			case knowledge.StateChanged, knowledge.StateMoved, knowledge.StateDeleted:
				hard = true
			case knowledge.StateUnknown:
				unk = true
			}
		}
		if hard {
			c.stale++
		}
		if unk {
			c.unknown++
		}
	}
	return c
}

type knowledgeStatusJSON struct {
	Notes   int                 `json:"notes"`
	Stale   int                 `json:"stale"`
	Unknown int                 `json:"unknown"`
	Count   int                 `json:"skipped_count"`
	Skipped []knowledge.Skip    `json:"skipped"`
	Items   []knowledge.Summary `json:"items"`
}

// fixCommand is what repairs a stale note: confirm re-bases it, but an
// anchor cairn cannot read or place needs the note edited.
func fixCommand(s knowledge.Summary) string {
	verb := "confirm"
	for _, a := range s.Anchors {
		if knowledge.IsStale(a.State) && (a.Why == "unreadable anchor" || strings.HasPrefix(a.Why, "unknown project") || a.Why == "no project") {
			verb = "edit"
		}
	}
	return "cairn knowledge " + verb + " " + quoteArgv([]string{s.Ref})
}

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
			sums, rep, err := e.store.StatusReport(cmd.Context(), knowledge.Filter{Project: project})
			if err != nil {
				return safeErr(err)
			}
			out := cmd.OutOrStdout()
			busyNotice(cmd.ErrOrStderr(), rep)
			c := countStatus(sums)
			var items []knowledge.Summary
			for _, s := range sums {
				for _, a := range s.Anchors {
					if knowledge.IsStale(a.State) {
						items = append(items, s)
						break
					}
				}
			}
			if asJSON {
				if items == nil {
					items = []knowledge.Summary{}
				}
				return writeJSON(out, knowledgeStatusJSON{c.notes, c.stale, c.unknown, len(rep.Skipped),
					append([]knowledge.Skip{}, knowledge.RedactedSkips(rep.Skipped)...), items})
			}
			_, _ = fmt.Fprintf(out, "notes %d · stale %d · unknown %d · skipped %d\n", c.notes, c.stale, c.unknown, len(rep.Skipped))
			for _, s := range items {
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
				_, _ = fmt.Fprintf(out, "  fix: %s\n", ui.SafeLine(fixCommand(s)))
			}
			printKnowledgeSkips(out, rep.Skipped)
			return nil
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "only this project")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}
