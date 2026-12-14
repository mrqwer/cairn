package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/ui"
)

// findLockWait bounds how long find waits for a busy index (tests shorten it).
var findLockWait = index.DefaultLockWait

// agentIndex is the transcript index in <State>/agents/index.
func (e *agentsEnv) agentIndex() index.Index {
	return index.Index{Dir: filepath.Join(e.dirs.State, "agents", "index"), Root: wsRoot, Home: e.dirs.Home, LockWait: findLockWait}
}

func (e *agentsEnv) adapterList() []adapter.Adapter {
	out := make([]adapter.Adapter, 0, len(e.adapters))
	for _, a := range e.adapters {
		out = append(out, a)
	}
	return out
}

// printSkips lists what was not indexed or imported, with a count.
func printSkips(w io.Writer, skips []index.Skip) {
	if len(skips) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "%d skipped:\n", len(skips))
	for _, s := range skips {
		_, _ = fmt.Fprintf(w, "  %s: %s\n", ui.SafeLine(s.Path), ui.SafeLine(s.Reason))
	}
}

func newAgentsImportCmd() *cobra.Command {
	var tool, names string
	var dryRun, asJSON, reassign bool
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Adopt existing conversations of the configured tools; name them from the old registry",
		Long: "Records the conversations of the configured tools not recorded yet (unnamed, stopped),\n" +
			"names unnamed ones from the old session registry (--names, default\n" +
			"~/.local/share/ai-sessions.tsv, when it exists; one recorded event) and gives a project\n" +
			"to conversations without one from their cwd (the deepest project root, dir or pane cwd).\n" +
			"--reassign re-derives the project of every conversation that way. Conversations of a task,\n" +
			"bound to a pane, running, or whose project was chosen explicitly keep theirs. Names and\n" +
			"projects change as one recorded event: cairn undo restores them.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			if tool != "" {
				if _, ok := e.adapter(tool); !ok {
					return fmt.Errorf("unknown tool %q", tool)
				}
			}
			opt := index.ImportOptions{Home: e.dirs.Home, Tool: tool, DryRun: dryRun}
			ws, wsErr := loadWorkspace()
			if wsErr == nil {
				opt.ProjectOf = func(cwd string) string {
					if p, ok := projectOfDirIn(ws, cwd, convPaths); ok {
						return p.ID
					}
					return ""
				}
			}
			rep, err := index.Import(cmd.Context(), wsRoot, e.adapterList(), e.store, opt)
			if err != nil {
				return err
			}
			if names == "" {
				names = filepath.Join(e.dirs.Home, ".local/share/ai-sessions.tsv")
			}
			if wsErr != nil {
				ws = nil
			}
			if rep.Named, rep.Reassigned, err = e.importCurated(names, tool, ws, reassign, dryRun, rep.Created); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, rep)
			}
			verb := "imported"
			if dryRun {
				verb = "would import"
			}
			_, _ = fmt.Fprintf(out, "%s %d conversations (%d already recorded)\n", verb, len(rep.Created), rep.Existing)
			for _, c := range rep.Created {
				project := c.Project
				if project == "" {
					project = "-"
				}
				_, _ = fmt.Fprintf(out, "  %s %s %s %s\n", ui.Pad(c.ID, 26), ui.Pad(ui.SafeLine(c.Tool), 8),
					ui.Pad(ui.SafeLine(project), 14), ui.SafeLine(c.Cwd))
			}
			named, moved := "named", "reassigned"
			if dryRun {
				named, moved = "would name", "would reassign"
			}
			if _, err := os.Stat(names); err == nil {
				_, _ = fmt.Fprintf(out, "%s %d conversations from %s\n", named, len(rep.Named), ui.SafeLine(names))
			}
			if len(rep.Reassigned) > 0 || reassign {
				_, _ = fmt.Fprintf(out, "%s %d conversations to a project\n", moved, len(rep.Reassigned))
				ids := make([]string, 0, len(rep.Reassigned))
				for id := range rep.Reassigned {
					ids = append(ids, id)
				}
				sort.Strings(ids)
				for _, id := range ids {
					mv := rep.Reassigned[id]
					from := mv.From
					if from == "" {
						from = "-"
					}
					_, _ = fmt.Fprintf(out, "  %s %s -> %s\n", ui.Pad(id, 26), ui.SafeLine(from), ui.SafeLine(mv.To))
				}
			}
			printSkips(out, rep.Skipped)
			if len(rep.Created) > 0 && !dryRun {
				_, _ = fmt.Fprintln(out, "name them with: cairn agents name <id>; open with: cairn agents resume <id>")
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&tool, "tool", "", "only this tool")
	fl.BoolVar(&dryRun, "dry-run", false, "show what would be imported, record nothing")
	fl.StringVar(&names, "names", "", "old session registry to take names from (default ~/.local/share/ai-sessions.tsv)")
	fl.BoolVar(&reassign, "reassign", false, "re-derive the project of every conversation from its cwd")
	fl.BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

type findJSON struct {
	Hits     []index.Hit  `json:"hits"`
	Skipped  []index.Skip `json:"skipped"`
	Warnings []index.Skip `json:"warnings"`
}

func newAgentsFindCmd() *cobra.Command {
	var f conv.Filter
	var since string
	var limit int
	var asJSON, reindex bool
	cmd := &cobra.Command{
		Use:   "find <words...>",
		Short: "Search conversation transcripts (every word must match)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q := strings.Join(args, " ")
			if strings.TrimSpace(q) == "" {
				return errors.New("empty query")
			}
			if since != "" {
				t, err := parseSince(since, time.Now())
				if err != nil {
					return err
				}
				f.Since = t
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			ix := e.agentIndex()
			errOut := cmd.ErrOrStderr()
			ix.OnBusy = func() {
				_, _ = fmt.Fprintln(errOut, "the index is busy (another find or index command is updating it); waiting…")
			}
			if reindex {
				if err := ix.Reset(); err != nil {
					return err
				}
			}
			all, err := e.store.List(conv.Filter{Archived: true})
			if err != nil {
				return err
			}
			rep, err := ix.Update(cmd.Context(), all, index.Parsers(), e.adapterList())
			if errors.Is(err, index.ErrBusy) {
				// Writes are atomic: the index as it stands can be searched.
				_, _ = fmt.Fprintln(errOut, "index still busy: searching it as it is (not updated)")
			} else if err != nil {
				return err
			}
			hits, err := ix.Search(q, f, limit)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if hits == nil {
					hits = []index.Hit{}
				}
				warnings := rep.Warnings
				if warnings == nil {
					warnings = []index.Skip{}
				}
				return writeJSON(out, findJSON{Hits: hits, Skipped: rep.Skipped, Warnings: warnings})
			}
			st, styled := styleFor(out)
			if len(hits) == 0 {
				_, _ = fmt.Fprintln(out, "no matches")
			}
			for _, h := range hits {
				name := ui.SafeLine(h.Name)
				if name == "" {
					name = "(unnamed)"
				}
				project := ui.SafeLine(h.Project)
				if project == "" {
					project = "-"
				}
				_, _ = fmt.Fprintf(out, "%s %s %s %s %s\n", ui.Pad(h.ID, 26), ui.Pad(name, 28), ui.Pad(ui.SafeLine(h.Tool), 8),
					ui.Pad(project, 14), h.At.Local().Format("2006-01-02 15:04"))
				snip := "    " + ui.SafeLine(h.Snippet)
				if styled {
					snip = st.Dim(snip)
				}
				_, _ = fmt.Fprintln(out, snip)
			}
			if len(hits) > 0 {
				_, _ = fmt.Fprintln(out, "open with: cairn agents resume <id>")
			}
			printSkips(out, rep.Skipped)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.Project, "project", "", "only this project")
	fl.StringVar(&f.Task, "task", "", "only this task")
	fl.StringVar(&f.Tool, "tool", "", "only this tool")
	fl.StringVar(&f.Tag, "tag", "", "only conversations with this tag")
	fl.BoolVar(&f.Archived, "archived", false, "include archived conversations")
	fl.StringVar(&since, "since", "", "only active since: 7d, 36h, 90m or a date 2006-01-02")
	fl.IntVar(&limit, "limit", 20, "at most this many results")
	fl.BoolVar(&reindex, "reindex", false, "read every transcript again")
	fl.BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// parseSince reads a --since value: a positive age in days (7d) or a Go
// duration (36h, 90m), counted back from now, or a local date.
func parseSince(s string, now time.Time) (time.Time, error) {
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if d, err := strconv.Atoi(n); err == nil && d > 0 && n[0] != '+' {
			return now.Add(-time.Duration(d) * 24 * time.Hour), nil
		}
	} else if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("--since %q: want an age like 7d, 36h, 90m or a date like 2006-01-02", s)
}

func newAgentsIndexCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index",
		Short: "Manage the transcript search index",
	}
	edit := func(use, short string, purge bool) *cobra.Command {
		var project string
		c := &cobra.Command{
			Use:   use,
			Short: short,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				if project == "" {
					return errors.New("--project is required")
				}
				e, err := loadAgents()
				if err != nil {
					return err
				}
				ix := e.agentIndex()
				if purge {
					err = ix.Purge(project)
				} else {
					err = ix.Include(project)
				}
				if err != nil {
					return err
				}
				ex, err := ix.Excluded()
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				if purge {
					_, _ = fmt.Fprintf(out, "purged %s from the index; it stays out until: cairn agents index include --project %s\n",
						ui.SafeLine(project), ui.SafeLine(project))
				} else {
					_, _ = fmt.Fprintf(out, "%s is indexed again on the next find\n", ui.SafeLine(project))
				}
				if len(ex) > 0 {
					for i := range ex {
						ex[i] = ui.SafeLine(ex[i])
					}
					_, _ = fmt.Fprintf(out, "excluded projects: %s\n", strings.Join(ex, ", "))
				}
				return nil
			},
		}
		c.Flags().StringVar(&project, "project", "", "the project")
		return c
	}
	cmd.AddCommand(
		edit("purge", "Delete a project's indexed text and keep it out of the index", true),
		edit("include", "Index a purged project again", false),
	)
	return cmd
}
