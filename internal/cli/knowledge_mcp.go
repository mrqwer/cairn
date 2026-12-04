package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/knowledge/mcp"
	"github.com/mrqwer/cairn/internal/ui"
)

// newKnowledgeMCPCmd is `cairn knowledge mcp`: the read-only MCP server
// over stdio (knowledge spec §10). stdout carries only protocol messages.
func newKnowledgeMCPCmd() *cobra.Command {
	var project string
	var all bool
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Serve notes to an agent over MCP (stdio, read-only)",
		Long: "Serve notes to an agent as an MCP server over stdio: tools knowledge_search, knowledge_get,\n" +
			"knowledge_list_stale and knowledge_notes_for_path. Read-only and redacted. By default an agent\n" +
			"sees the notes of the project it was started in (its root or task worktree) plus notes without\n" +
			"a project; --project P or --all widen or set that explicitly.\n\n" +
			"Register it, e.g.: claude mcp add cairn-knowledge -- cairn knowledge mcp",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if all && project != "" {
				return errors.New("--project and --all are mutually exclusive")
			}
			e, err := loadKnowledge()
			if err != nil {
				return err
			}
			var sc mcp.Scope
			switch {
			case all:
				sc = mcp.Scope{All: true}
			case project != "":
				found := false
				for _, p := range e.store.Projects {
					found = found || p.ID == project
				}
				if !found {
					return fmt.Errorf("unknown project %q (see cairn project ls)", ui.SafeLine(project))
				}
				sc = mcp.Scope{Project: project}
			default:
				wd, err := os.Getwd()
				if err != nil {
					return err
				}
				if real, err := filepath.EvalSymlinks(wd); err == nil {
					sc = mcp.ScopeForDir(e.store.Projects, real)
				}
				if sc == (mcp.Scope{}) {
					sc = mcp.ScopeForDir(e.store.Projects, wd)
				}
			}
			log := cmd.ErrOrStderr()
			_, _ = fmt.Fprintf(log, "cairn knowledge mcp: serving %s from %s (read-only)\n", ui.SafeLine(sc.String()), ui.SafeLine(e.store.Root.Resolved))
			srv := &mcp.Server{Store: e.store, Scope: sc, Version: Version, MinRefresh: 2 * time.Second, Log: log}
			err = srv.Serve(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout())
			if err != nil && cmd.Context().Err() != nil {
				return nil // interrupted: a clean exit
			}
			return err
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "serve the notes of this project (plus notes without a project)")
	cmd.Flags().BoolVar(&all, "all", false, "serve the notes of every project")
	cmd.MarkFlagsMutuallyExclusive("project", "all")
	return cmd
}
