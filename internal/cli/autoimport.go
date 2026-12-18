package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/events"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// Auto-import (spec v3 §4.1, §9.2): opening cairn (the TUI, the web, a
// first agent ls) adopts the transcripts no record holds yet, so history
// is there without a separate import step. It reads the tools' files
// only, writes conversation records only, and reads only what is new.

// importProjectOf maps a transcript's cwd to the declared project holding
// it ("" for none); nil when the workspace cannot be loaded.
func importProjectOf(ws *wsState) func(cwd string) string {
	if ws == nil {
		return nil
	}
	return func(cwd string) string {
		if p, ok := projectOfDirIn(ws, cwd, convPaths); ok {
			return p.ID
		}
		return ""
	}
}

// autoImport is cairn agent import without the old registry's names:
// newest transcripts first, in batches, each batch announced on the bus
// at once so open views fill in; progress (when set) sees each batch
// before it is announced.
func autoImport(ctx context.Context, progress func(index.ImportProgress)) (index.ImportReport, error) {
	e, err := loadAgents()
	if err != nil {
		return index.ImportReport{}, err
	}
	opt := index.ImportOptions{Home: e.dirs.Home, SkipCache: filepath.Join(e.dirs.Cache, "agents", "import-skips.json"), Progress: func(p index.ImportProgress) {
		if progress != nil {
			progress(p)
		}
		events.FlushPending()
	}}
	if ws, err := loadWorkspace(); err == nil {
		opt.ProjectOf = importProjectOf(ws)
	}
	return index.Import(ctx, wsRoot, e.adapterList(), e.store, opt)
}

// autoImported prints what an auto-import recorded: "imported 214
// conversations (claude 180 · codex 34)"; nothing when it recorded none.
func autoImported(w io.Writer, rep index.ImportReport) {
	if len(rep.Created) == 0 {
		return
	}
	n := map[string]int{}
	for _, c := range rep.Created {
		n[c.Tool]++
	}
	tools := make([]string, 0, len(n))
	for t := range n {
		tools = append(tools, t)
	}
	slices.Sort(tools)
	by := make([]string, 0, len(tools))
	for _, t := range tools {
		by = append(by, fmt.Sprintf("%s %d", ui.SafeLine(t), n[t]))
	}
	_, _ = fmt.Fprintf(w, "imported %s (%s)\n", ui.Plural(len(rep.Created), "conversation", "conversations"), strings.Join(by, " · "))
}

// firstOpenImport auto-imports before agent ls lists when no conversation
// is recorded at all (a first run), saying what it recorded on stderr
// (unless quiet: --json).
func firstOpenImport(cmd *cobra.Command, e *agentsEnv, quiet bool) error {
	all, err := e.store.List(conv.Filter{Archived: true})
	if err != nil || len(all) > 0 {
		return err
	}
	rep, err := autoImport(ctxOf(cmd), nil)
	if err != nil {
		return err
	}
	if !quiet {
		autoImported(cmd.ErrOrStderr(), rep)
	}
	return nil
}

// implicitShown caps the repositories project ls lists with no project.
const implicitShown = 8

// printImplicitRepos lists, after project ls's "no projects", the
// repositories that have conversations (implicit projects, newest first)
// with the command that promotes each.
func printImplicitRepos(w io.Writer, e view.Env, ws *wsState) {
	ps, err := view.ImplicitRepos(e, ws)
	if err != nil || len(ps) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "%s with conversations (home lists them as %s rows):\n", ui.Plural(len(ps), "repository", "repositories"), view.ImplicitGlyph)
	for _, p := range ps[:min(len(ps), implicitShown)] {
		_, _ = fmt.Fprintf(w, "  %s %s  %s\n      %s\n", view.ImplicitGlyph, ui.SafeLine(p.ID), ui.Plural(len(p.Convs), "conversation", "conversations"),
			view.PromoteAction(p.Root).Command())
	}
	if len(ps) > implicitShown {
		_, _ = fmt.Fprintf(w, "  … %d more\n", len(ps)-implicitShown)
	}
}
