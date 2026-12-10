package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/doctor"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/xdg"
)

// knowledgeEnv is what the knowledge commands run on: the view's
// knowledge (dirs, workspace, store) and the history store.
type knowledgeEnv struct {
	*view.Knowledge
	hist history.Store
}

func loadKnowledge() (*knowledgeEnv, error) {
	e, err := baseEnv()
	if err != nil {
		return nil, err
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return nil, err
	}
	k, err := view.LoadKnowledge(e, cfg)
	if err != nil {
		return nil, err
	}
	return &knowledgeEnv{Knowledge: k, hist: historyStore(k.Dirs)}, nil
}

type knowledgeFlags struct {
	f      knowledge.Filter
	asJSON bool
}

func (k *knowledgeFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&k.f.Project, "project", "", "only this project")
	fl.StringArrayVar(&k.f.Tags, "tag", nil, "only notes with this tag (repeatable, all must match)")
	fl.StringVar(&k.f.Type, "type", "", "only this type")
	fl.StringVar(&k.f.Task, "task", "", "only notes of this task")
	fl.StringVar(&k.f.Anchor, "anchor", "", "only notes anchored on this path, a directory containing it or beneath it: project-relative, project:path, repo-relative or absolute path")
	fl.BoolVar(&k.f.Stale, "stale", false, "only notes with a stale anchor")
	fl.BoolVar(&k.f.Archived, "archived", false, "include archived notes")
	fl.IntVar(&k.f.Limit, "limit", 20, "at most this many results (max 200)")
	fl.BoolVar(&k.asJSON, "json", false, "machine-readable output")
}

func busyNotice(w io.Writer, rep knowledge.Report) {
	if rep.Busy {
		_, _ = fmt.Fprintln(w, "index busy: results may be out of date")
	}
}

func printKnowledgeSkips(w io.Writer, skips []knowledge.Skip) {
	if len(skips) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "%d skipped:\n", len(skips))
	for i, s := range skips {
		if i == 10 {
			_, _ = fmt.Fprintf(w, "  ... %d more\n", len(skips)-i)
			break
		}
		_, _ = fmt.Fprintf(w, "  %s: %s\n", ui.SafeLine(s.Ref), ui.SafeLine(s.Reason))
	}
}

func runKnowledgeFind(cmd *cobra.Command, words string, k *knowledgeFlags) error {
	e, err := loadKnowledge()
	if err != nil {
		return err
	}
	hits, rep, err := e.Store.Search(cmd.Context(), knowledge.Query{Words: words, Filter: k.f})
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	busyNotice(cmd.ErrOrStderr(), rep)
	if k.asJSON {
		return writeJSON(out, view.KnowledgeJSONOf(hits, rep.Skipped))
	}
	if len(hits) == 0 {
		_, _ = fmt.Fprintln(out, "no matches")
	}
	st, styled := styleFor(out)
	for _, h := range hits {
		project := ui.SafeLine(h.Project)
		if project == "" {
			project = "-"
		}
		_, _ = fmt.Fprintf(out, "%s  %s  %s  %s\n", ui.SafeLine(h.Ref), ui.SafeLine(h.Type), project, ui.SafeLine(h.Title))
		if h.Snippet != "" {
			snip := "    " + ui.SafeLine(h.Snippet)
			if styled {
				snip = st.Dim(snip)
			}
			_, _ = fmt.Fprintln(out, snip)
		}
	}
	printKnowledgeSkips(out, rep.Skipped)
	return nil
}

func newKnowledgeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "knowledge",
		Aliases: []string{"kb"},
		Short:   "Search and read notes (knowledge base)",
	}

	var fk knowledgeFlags
	find := &cobra.Command{
		Use:   "find <words...>",
		Short: "Search notes (every word must match)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q := strings.Join(args, " ")
			if strings.TrimSpace(q) == "" {
				return errors.New("empty query")
			}
			return runKnowledgeFind(cmd, q, &fk)
		},
	}
	fk.add(find)

	var lk knowledgeFlags
	ls := &cobra.Command{
		Use:   "ls",
		Short: "List notes, newest first",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runKnowledgeFind(cmd, "", &lk) },
	}
	lk.add(ls)

	var showJSON, showPath bool
	show := &cobra.Command{
		Use:   "show <note>",
		Short: "Print a note (id or path) and the state of its anchors",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadKnowledge()
			if err != nil {
				return err
			}
			raw, n, err := e.Store.Raw(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if showPath {
				_, err := fmt.Fprintln(out, filepath.Join(e.Store.Root.Resolved, filepath.FromSlash(n.Ref)))
				return err
			}
			if showJSON {
				return writeJSON(out, n)
			}
			text := ui.SafeText(string(raw))
			_, _ = fmt.Fprint(out, text)
			if !strings.HasSuffix(text, "\n") {
				_, _ = fmt.Fprintln(out)
			}
			if len(n.Anchors) > 0 {
				_, _ = fmt.Fprintln(out, "\nanchors:")
				for _, a := range n.Anchors {
					state := a.State
					if state == "" {
						state = "not checked"
					}
					line := fmt.Sprintf("  %s  %s", ui.SafeLine(a.Target), ui.SafeLine(state))
					if a.Why != "" {
						line += "  " + ui.SafeLine(a.Why)
					}
					_, _ = fmt.Fprintln(out, line)
				}
			}
			return nil
		},
	}
	show.Flags().BoolVar(&showJSON, "json", false, "print the note as JSON (body redacted)")
	show.Flags().BoolVar(&showPath, "path", false, "print only the absolute path of the note file")
	show.MarkFlagsMutuallyExclusive("json", "path")

	reindex := &cobra.Command{
		Use:   "reindex",
		Short: "Delete the search index and build it again",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadKnowledge()
			if err != nil {
				return err
			}
			rep, err := e.Store.Reindex(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			busyNotice(cmd.ErrOrStderr(), rep)
			_, _ = fmt.Fprintf(out, "indexed %d notes (%d skipped)\n", rep.Notes, len(rep.Skipped))
			printKnowledgeSkips(out, rep.Skipped)
			return nil
		},
	}

	cmd.AddCommand(find, ls, show, reindex, newKnowledgeStatusCmd(), newKnowledgeMCPCmd())
	addKnowledgeWriteCmds(cmd)
	return cmd
}

// knowledgeStaleTimeout bounds the staleness evaluation of the doctor check
// (after a HEAD move it diffs every changed anchor of the vault).
var knowledgeStaleTimeout = 20 * time.Second

// IDs of the doctor checks of the knowledge section.
const (
	IDKnowledgeRoot  = "knowledge.root"
	IDKnowledgeIndex = "knowledge.index"
	IDKnowledgeStale = "knowledge.stale"
)

// knowledgeChecks: the root (resolvable, confined, old-default notice) and
// the index (note and skip counts).
var knowledgeChecks = func(ctx context.Context) ([]doctor.Check, error) {
	cfg, _, err := loadConfig()
	if err != nil {
		return nil, err
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil, err
	}
	root, rerr := knowledge.ResolveRoot(dirs, cfg.Knowledge.Root, isDirectory)
	rootCheck := check{IDKnowledgeRoot, "Knowledge root", func(context.Context) doctor.Result {
		switch {
		case rerr != nil:
			return doctor.Result{Status: doctor.Crit, Evidence: ui.SafeLine(rerr.Error()),
				Fix: "set knowledge.root to a directory of its own"}
		case root.Legacy:
			head, rest, _ := strings.Cut(root.Notice, "\n")
			return doctor.Result{Status: doctor.Warn, Evidence: ui.SafeLine(head),
				Fix: strings.TrimSpace(rest)}
		}
		return doctor.Result{Status: doctor.OK, Evidence: ui.SafeLine(root.Resolved)}
	}}
	if rerr != nil {
		return []doctor.Check{rootCheck}, nil
	}
	indexCheck := check{IDKnowledgeIndex, "Knowledge index", func(ctx context.Context) doctor.Result {
		if !isDirectory(root.Resolved) {
			return doctor.Result{Status: doctor.OK, Evidence: "0 notes"}
		}
		ws, err := loadWorkspace()
		if err != nil {
			return doctor.Result{Status: doctor.Unknown, Evidence: ui.SafeLine(err.Error())}
		}
		st, err := knowledge.NewStore(dirs, cfg.Knowledge, view.KnowledgeProjects(ws, wsRoot))
		if err != nil {
			return doctor.Result{Status: doctor.Unknown, Evidence: ui.SafeLine(err.Error())}
		}
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		rep, err := st.Refresh(rctx)
		if errors.Is(err, context.DeadlineExceeded) {
			return doctor.Result{Status: doctor.Warn, Evidence: "index build incomplete (over 20 s)", Fix: "cairn knowledge reindex"}
		}
		if err != nil {
			return doctor.Result{Status: doctor.Crit, Evidence: ui.SafeLine(err.Error()), Fix: "cairn knowledge reindex"}
		}
		if rep.Busy {
			return doctor.Result{Status: doctor.Warn, Evidence: fmt.Sprintf("index busy, results may be out of date (%d notes)", rep.Notes),
				Fix: "run again when the other cairn command has finished"}
		}
		if n := len(rep.Skipped); n > 0 {
			var first []string
			for i, s := range rep.Skipped {
				if i == 3 {
					break
				}
				first = append(first, ui.SafeLine(s.Ref)+": "+ui.SafeLine(s.Reason))
			}
			return doctor.Result{Status: doctor.Warn, Evidence: fmt.Sprintf("%d skipped: %s", n, strings.Join(first, "; ")),
				Fix: "see the skipped notes with: cairn knowledge ls"}
		}
		return doctor.Result{Status: doctor.OK, Evidence: fmt.Sprintf("%d notes", rep.Notes)}
	}}
	staleCheck := check{IDKnowledgeStale, "Knowledge staleness", func(ctx context.Context) doctor.Result {
		if !isDirectory(root.Resolved) {
			return doctor.Result{Status: doctor.OK, Evidence: "no knowledge root"}
		}
		ws, err := loadWorkspace()
		if err != nil {
			return doctor.Result{Status: doctor.Unknown, Evidence: ui.SafeLine(err.Error())}
		}
		st, err := knowledge.NewStore(dirs, cfg.Knowledge, view.KnowledgeProjects(ws, wsRoot))
		if err != nil {
			return doctor.Result{Status: doctor.Unknown, Evidence: ui.SafeLine(err.Error())}
		}
		sctx, cancel := context.WithTimeout(ctx, knowledgeStaleTimeout)
		defer cancel()
		sums, err := st.Status(sctx, knowledge.Filter{})
		if err != nil {
			if sctx.Err() != nil && ctx.Err() == nil {
				return doctor.Result{Status: doctor.Unknown, Evidence: "evaluation incomplete", Fix: "cairn knowledge status"}
			}
			return doctor.Result{Status: doctor.Unknown, Evidence: ui.SafeLine(err.Error())}
		}
		c := view.CountStatus(sums)
		if c.Stale+c.Unknown == 0 {
			return doctor.Result{Status: doctor.OK, Evidence: "0 stale"}
		}
		return doctor.Result{Status: doctor.Warn, Evidence: fmt.Sprintf("%d stale, %d unknown", c.Stale, c.Unknown),
			Fix: "cairn knowledge status"}
	}}
	return []doctor.Check{rootCheck, indexCheck, staleCheck}, nil
}
