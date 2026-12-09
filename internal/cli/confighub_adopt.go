package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/confighub"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
)

type adoptOpts struct {
	tools, items  []string
	project, show string
	from          string
	yes, asJSON   bool
}

// foundJSON is one found item in `config adopt --json`: never its value.
type foundJSON struct {
	Name       string `json:"name"`
	Tool       string `json:"tool"`
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Ref        string `json:"ref"`
	Path       string `json:"path"`
	Key        string `json:"key"`
	Verdict    string `json:"verdict"`
	Detail     string `json:"detail"`
	Executable bool   `json:"executable"`
}

type adoptListJSON struct {
	Found   []foundJSON         `json:"found"`
	Skipped []confighub.Skipped `json:"skipped"`
}

type adoptResultJSON struct {
	Adopted  []confighub.Rendering `json:"adopted"`
	Warnings []string              `json:"warnings"`
	Event    string                `json:"event"`
}

func newConfigAdoptCmd() *cobra.Command {
	var o adoptOpts
	cmd := &cobra.Command{
		Use:   "adopt [--tool T] [--project P] [--item tool:kind.id]... [--show tool:kind.id] [--yes] | --from <path>",
		Short: "Bring the AI tools' existing configuration under the hub, changing no tool file",
		Long: "Scan the AI tools' own files, read only, and list what the hub could adopt: per item its kind,\n" +
			"id, location and one verdict (can adopt, already managed, literal secret, executable, conflict,\n" +
			"unsupported, malformed). A literal secret is named by the environment variable to export, never\n" +
			"shown. --show tool:kind.id prints one item, redacted. Scanning starts no program and writes nothing.\n\n" +
			"Accepting (asked per item on a terminal, or --item tool:kind.id ... --yes) creates the item's\n" +
			"source in the hub (hub.toml and the files below it, never overwriting one), records the bytes\n" +
			"found as cairn's (managed.json) and one `config.adopt` history event; no tool file is opened for\n" +
			"writing, and `cairn config diff` is empty for every adopted item afterwards. An executable item is\n" +
			"shown in full and accepting it on a terminal also approves it; --yes never approves, so it is\n" +
			"adopted untrusted (`cairn config trust <item>`). Same id with different content in two tools:\n" +
			"choose one with --item tool:kind.id.\n" +
			"An MCP server that passes secrets as env references (${VAR}, Codex env_vars or bearer_token_env_var)\n" +
			"is not adopted: native expansion of references is not verified yet, so cairn renders it through the\n" +
			"cairn config exec wrapper, which would change the tool's file. Declare it in hub.toml by hand\n" +
			"([mcp.<id>] with env = { NAME = { env = \"NAME\" } }) and run cairn config apply instead.\n" +
			"--project also scans a project's files (its CLAUDE.md, AGENTS.md, rules, skills ...); what is\n" +
			"accepted there becomes that project's override: declared in hub/projects/<project>.toml, its files\n" +
			"below hub/projects/<project>/, rendered into the project only.\n\n" +
			"--from <path> makes the present content of an edited (or conflicting) target the hub's source:\n" +
			"a block's sections, a file, a skill directory or an entry; refused where the mapping is not\n" +
			"one-to-one (rules folded into Codex's AGENTS.md, a block shared by two tools).\n" +
			"`cairn undo` takes either back. Exit codes: 0 done or nothing chosen, 1 error, 130 interrupted.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runAdopt(cmd, &o) },
	}
	cmd.Flags().StringArrayVar(&o.tools, "tool", nil, "only this tool (e.g. claude); repeatable")
	cmd.Flags().StringVar(&o.project, "project", "", "also scan this project's files; accepted items become its project override")
	cmd.Flags().StringArrayVar(&o.items, "item", nil, "adopt this item: tool:kind.id (or kind.id for every tool that agrees); repeatable")
	cmd.Flags().StringVar(&o.show, "show", "", "print one found item (tool:kind.id), redacted")
	cmd.Flags().StringVar(&o.from, "from", "", "make the present content of this edited target the hub's source")
	cmd.Flags().BoolVar(&o.yes, "yes", false, "accept the --item items without asking (never approves an executable item)")
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "machine-readable output")
	return cmd
}

func runAdopt(cmd *cobra.Command, o *adoptOpts) error {
	ctx := ctxOf(cmd)
	he, err := loadHub(cmd)
	if err != nil {
		return hubFail(err)
	}
	if err := he.RequireProject(o.project); err != nil {
		return err
	}
	if he.Hub.Broken {
		planProblems(cmd, he, confighub.Plan{}, false)
		return hubFail(confighub.ErrHubInvalid)
	}
	if o.from != "" {
		return runCaptureBack(cmd, he, o)
	}
	found, skipped, err := confighub.Scan(ctx, he.Hub, confighub.Filter{Tools: o.tools, Project: o.project})
	if err != nil {
		if ctx.Err() != nil {
			return hubInterrupted(cmd)
		}
		return hubFail(err)
	}
	if o.show != "" {
		for _, f := range found {
			if f.Name() == o.show {
				cmd.Print(ui.SafeText(confighub.ShowFound(f)))
				return nil
			}
		}
		return fmt.Errorf("nothing found as %s (names are tool:kind.id; see: cairn config adopt)", view.Safe(o.show))
	}
	tty := hubStdinTTY(cmd) && !o.asJSON
	if len(o.items) == 0 {
		if o.asJSON {
			return writeJSON(cmd.OutOrStdout(), adoptList(found, skipped))
		}
		printFound(cmd, found, skipped)
		if o.yes {
			return errors.New("--yes accepts only the items named with --item tool:kind.id")
		}
		if !tty || !slices.ContainsFunc(found, func(f confighub.Found) bool { return f.Adoptable() }) {
			return nil
		}
	} else if !o.yes && !tty {
		return errors.New("refusing to adopt without confirmation: standard input is not a terminal (or --json); pass --yes")
	}
	choices, err := adoptChoices(cmd, o, found, tty)
	if err != nil {
		return err
	}
	if len(choices) == 0 {
		if !o.asJSON {
			cmd.Println("nothing adopted")
		}
		return nil
	}
	res, err := confighub.Adopt(ctx, he.Hub, found, choices, historyStoreCtx(ctx, he.Dirs))
	if err != nil {
		if res.Interrupted || ctx.Err() != nil {
			return hubInterrupted(cmd)
		}
		return hubFail(err)
	}
	return finishAdopt(cmd, o, res)
}

// adoptChoices turns --item (or, without it, the answers on a terminal)
// into choices. An executable item is approved only by a terminal answer
// given after it was shown in full; --yes never approves.
func adoptChoices(cmd *cobra.Command, o *adoptOpts, found []confighub.Found, tty bool) ([]confighub.Choice, error) {
	var want []confighub.Choice
	if len(o.items) > 0 {
		for _, s := range o.items {
			tool, ref, ok := strings.Cut(s, ":")
			if !ok {
				tool, ref = "", s
			}
			if _, err := confighub.ParseRef(ref); err != nil {
				return nil, errors.New(view.Safe(err.Error()))
			}
			want = append(want, confighub.Choice{Tool: tool, Ref: ref})
		}
		if o.yes {
			return want, nil
		}
	}
	in := bufio.NewReader(cmd.InOrStdin())
	var out []confighub.Choice
	taken := map[string]bool{}
	for _, f := range found {
		if !f.Adoptable() || taken[f.Ref()] && f.Verdict == confighub.VerdictConflict {
			continue
		}
		if len(want) > 0 && !slices.ContainsFunc(want, func(c confighub.Choice) bool {
			return c.Ref == f.Ref() && (c.Tool == "" || c.Tool == f.Tool)
		}) {
			continue
		}
		ok, err := askAdopt(cmd, in, f)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		taken[f.Ref()] = true
		out = append(out, confighub.Choice{Tool: f.Tool, Ref: f.Ref(), Approve: f.Executable})
	}
	if len(want) > 0 && len(out) == 0 {
		// Nothing adoptable matched: let the engine say why.
		for _, c := range want {
			if !slices.ContainsFunc(found, func(f confighub.Found) bool {
				return f.Ref() == c.Ref && (c.Tool == "" || c.Tool == f.Tool) && f.Adoptable()
			}) {
				return want, nil
			}
		}
	}
	return out, nil
}

// askAdopt asks about one item; an executable one is shown in full first,
// and yes then approves it.
func askAdopt(cmd *cobra.Command, in io.Reader, f confighub.Found) (bool, error) {
	if f.Executable {
		cmd.Print("this runs code:\n" + ui.SafeText(confighub.AdoptPrompt(f)))
		return ask(ctxOf(cmd), in, cmd.OutOrStdout(), "Adopt "+view.Safe(f.Name())+" and trust it at exactly this content?")
	}
	return ask(ctxOf(cmd), in, cmd.OutOrStdout(), "Adopt "+view.Safe(f.Name())+" ("+ui.SafeLine(f.Path)+")?")
}

func adoptList(found []confighub.Found, skipped []confighub.Skipped) adoptListJSON {
	out := adoptListJSON{Found: []foundJSON{}, Skipped: []confighub.Skipped{}}
	for _, f := range found {
		out.Found = append(out.Found, foundJSON{Name: view.Safe(f.Name()), Tool: view.Safe(f.Tool), Kind: view.Safe(f.Kind), ID: view.Safe(f.ID),
			Ref: view.Safe(f.Ref()), Path: ui.SafeLine(f.Path), Key: view.Safe(f.Key), Verdict: view.Safe(f.Verdict), Detail: view.Safe(f.Detail),
			Executable: f.Executable})
	}
	for _, s := range skipped {
		out.Skipped = append(out.Skipped, confighub.Skipped{Path: ui.SafeLine(s.Path), Reason: view.Safe(s.Reason), Fix: ui.SafeLine(s.Fix)})
	}
	return out
}

func printFound(cmd *cobra.Command, found []confighub.Found, skipped []confighub.Skipped) {
	n := 0
	for _, f := range found {
		cmd.Println(strings.TrimRight(fmt.Sprintf("%s  %s  %s", view.Safe(f.Verdict), view.Safe(f.Name()), ui.SafeLine(targetText(f.Path, f.Key))), " "))
		if f.Detail != "" {
			cmd.Printf("  %s\n", view.Safe(f.Detail))
		}
		if f.Adoptable() {
			n++
		}
	}
	for _, s := range skipped {
		cmd.Printf("skipped  %s  %s\n", ui.SafeLine(s.Path), view.Safe(s.Reason))
	}
	wrapped := 0
	for _, f := range found {
		if f.NeedsWrapper() {
			wrapped++
		}
	}
	if wrapped > 0 {
		cmd.Printf("%d MCP server(s) pass env references that only the cairn config exec wrapper can carry here; adopting would change the tool's file, "+
			"so declare them in hub.toml with env references and run cairn config apply (details: --show <tool:kind.id>)\n", wrapped)
	}
	switch {
	case len(found) == 0:
		cmd.Println("nothing found to adopt")
	case n > 0:
		cmd.Printf("%d can be adopted: cairn config adopt --item <tool:kind.id> [--yes], or run it on a terminal to be asked\n", n)
	}
}

func finishAdopt(cmd *cobra.Command, o *adoptOpts, res confighub.Result) error {
	for _, w := range res.Warnings {
		cmd.PrintErrln("warning: " + view.Safe(w))
	}
	if o.asJSON {
		out := adoptResultJSON{Adopted: view.CleanRenderings(res.Written), Warnings: []string{}, Event: view.Safe(res.Event.ID)}
		for _, w := range res.Warnings {
			out.Warnings = append(out.Warnings, view.Safe(w))
		}
		return writeJSON(cmd.OutOrStdout(), out)
	}
	for _, r := range res.Written {
		cmd.Printf("adopted %s\n", ui.SafeLine(targetText(r.Path, r.Key)))
		if r.State == confighub.StateUntrusted {
			cmd.Printf("  untrusted: it runs code and was not approved; approve it with: %s\n", ui.SafeLine(r.Fix))
		}
	}
	if res.Event.ID != "" {
		cmd.Printf("recorded as %s; to go back: cairn undo\n", view.Safe(res.Event.ID))
	}
	return nil
}

// runCaptureBack is `config adopt --from <path>`.
func runCaptureBack(cmd *cobra.Command, he *hubEnv, o *adoptOpts) error {
	ctx := ctxOf(cmd)
	path := absTarget(he, o.from)
	if len(o.items) > 0 || o.show != "" {
		return errors.New("--from takes no --item or --show")
	}
	if o.asJSON && !o.yes {
		return errors.New("--json needs --yes")
	}
	if !o.asJSON {
		ok, err := confirmItem(cmd, o.yes, []string{
			"will make the present content of " + ui.SafeLine(path) + " the hub's source (the tool file is not changed);",
			"undo with: cairn undo"})
		if err != nil {
			return err
		}
		if !ok {
			cmd.Println("nothing changed")
			return nil
		}
	}
	res, err := confighub.CaptureBack(ctx, he.Hub, path, historyStoreCtx(ctx, he.Dirs))
	if errors.Is(err, confighub.ErrUnchanged) {
		if o.asJSON {
			return writeJSON(cmd.OutOrStdout(), adoptResultJSON{Adopted: []confighub.Rendering{}, Warnings: []string{}})
		}
		cmd.Println("nothing to change: the hub already holds that content")
		return nil
	}
	if err != nil {
		if res.Interrupted || ctx.Err() != nil {
			return hubInterrupted(cmd)
		}
		return hubFail(err)
	}
	if o.asJSON {
		return writeJSON(cmd.OutOrStdout(), adoptResultJSON{Adopted: view.CleanRenderings(res.Written), Warnings: []string{}, Event: view.Safe(res.Event.ID)})
	}
	for _, r := range res.Written {
		cmd.Printf("captured %s into the hub (%s)\n", ui.SafeLine(targetText(r.Path, r.Key)), view.Safe(r.State))
	}
	cmd.Printf("recorded as %s; to go back: cairn undo\n", view.Safe(res.Event.ID))
	return nil
}

func newConfigDriftCmd() *cobra.Command {
	var asJSON, exitCode bool
	cmd := &cobra.Command{
		Use:   "drift",
		Short: "Show where the AI tools' context differs between tools (information only)",
		Long: "Compare, read only, (a) the copies of each shared context section in the tools' files, and\n" +
			"(b) per registered project, the tools' own context files (CLAUDE.md, AGENTS.md); a file that only\n" +
			"imports the other (@AGENTS.md) is linked, not drift. Claude @path imports are followed when\n" +
			"reading (5 levels, inside the project or the home; past that a warning). Diffs are redacted.\n" +
			"It writes nothing and starts no program. With --exit-code it exits 3 when anything differs.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			he, err := loadHub(cmd)
			if err != nil {
				return hubFail(err)
			}
			rep, err := confighub.Drift(ctxOf(cmd), he.Hub)
			if err != nil {
				if ctxOf(cmd).Err() != nil {
					return hubInterrupted(cmd)
				}
				return hubFail(err)
			}
			if asJSON {
				if err := writeJSON(cmd.OutOrStdout(), rep); err != nil {
					return err
				}
			} else {
				printDrift(cmd, rep)
			}
			if exitCode && rep.Differs() {
				return &ExitError{Code: 3}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	cmd.Flags().BoolVar(&exitCode, "exit-code", false, "exit 3 when anything differs")
	return cmd
}

func printDrift(cmd *cobra.Command, rep confighub.DriftReport) {
	for _, w := range rep.Warnings {
		cmd.PrintErrln("warning: " + view.Safe(w))
	}
	for _, s := range rep.Sections {
		cmd.Printf("section %s differs between %s\n", s.ID, strings.Join(s.Tools, " and "))
		cmd.Print(strings.TrimRight(s.Diff, "\n") + "\n")
	}
	for _, p := range rep.Projects {
		if p.Linked {
			cmd.Printf("project %s: linked (one imports the other): %s\n", p.Project, strings.Join(p.Files, " "))
			continue
		}
		cmd.Printf("project %s: context files differ: %s\n", p.Project, strings.Join(p.Files, " "))
		cmd.Print(strings.TrimRight(p.Diff, "\n") + "\n")
	}
	if !rep.Differs() {
		cmd.Println("no drift")
	}
}
