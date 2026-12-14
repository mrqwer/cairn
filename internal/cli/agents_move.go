package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/conv"
)

func newAgentsMoveCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "move <id|name>... --project <p|none>",
		Short: "Put conversations in a project by hand (kept by later imports; undoable)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if project == "" {
				return fmt.Errorf("--project is required (a project id, or none)")
			}
			to := project
			if to == "none" {
				to = ""
			} else {
				ws, err := loadWorkspace()
				if err != nil {
					return err
				}
				found := false
				for _, p := range ws.Projects {
					found = found || p.ID == to
				}
				if !found {
					return fmt.Errorf("no project %q", to)
				}
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			var edits []fileEdit
			var moved []string
			seen := map[string]bool{}
			for _, ref := range args {
				c, err := e.resolve(ref)
				if err != nil {
					return err
				}
				if seen[c.ID] {
					continue
				}
				seen[c.ID] = true
				if c.Task != "" {
					return fmt.Errorf("%s belongs to task %s; its project follows the task", ref, c.Task)
				}
				if err := e.pinProject(c.ID, c.Project); err != nil {
					return err
				}
				ed, err := e.curatedEdit(c.ID, func(cu *conv.Curated) {
					cu.Project, cu.ProjectManual = &to, true
				})
				if err != nil {
					return err
				}
				edits = append(edits, ed)
				moved = append(moved, fmt.Sprintf("%s: %s → %s", c.ID, orDash(c.Project), orDash(to)))
			}
			summary := fmt.Sprintf("move %d conversations to %s", len(edits), orDash(to))
			if err := commitEdits(e.dirs, "agents.move", summary, edits); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), strings.Join(moved, "\n"))
			return err
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "project id, or none to clear")
	return cmd
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
