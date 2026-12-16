package cli

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
)

type trustJSON struct {
	Changed    []string `json:"changed"`
	Already    []string `json:"already"`
	Unrendered []string `json:"unrendered"`
	Event      string   `json:"event"`
	Unchanged  bool     `json:"unchanged"`
}

func newTrustJSON(res confighub.TrustResult, unchanged bool) trustJSON {
	out := trustJSON{Changed: view.SafeAll(res.Changed), Already: view.SafeAll(res.Already), Unrendered: view.SafeAll(res.Unrendered),
		Event: view.Safe(res.Event.ID), Unchanged: unchanged}
	for _, p := range []*[]string{&out.Changed, &out.Already, &out.Unrendered} {
		if *p == nil {
			*p = []string{}
		}
	}
	return out
}

func newConfigTrustCmd() *cobra.Command {
	var tools []string
	var asJSON, fromRepo, preview bool
	var project string
	cmd := &cobra.Command{
		Use:   "trust <item> [--from-repo [--project P]] [--preview]",
		Short: "Approve an executable item (MCP server command, hook, plugin, snippet, command setting)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := ctxOf(cmd)
			he, err := loadHub(cmd)
			if err != nil {
				return hubFail(err)
			}
			ref, err := parseItem(he, args[0])
			if err != nil {
				return err
			}
			for _, t := range tools {
				if he.Env.KnownTool != nil && !he.Env.KnownTool(t) {
					return fmt.Errorf("unknown tool %s", view.Safe(t))
				}
			}
			if project != "" && !fromRepo {
				return errors.New("--project needs --from-repo")
			}
			if err := he.RequireProject(project); err != nil {
				return err
			}
			if preview {
				return trustPreview(cmd, he, ref, tools, fromRepo, project, asJSON)
			}
			if !hubStdinTTY(cmd) {
				return errors.New("approving needs a terminal: standard input is not one (approval is never given by a script)")
			}
			// With --json, the questions go to stderr and stdout holds the JSON.
			qout := cmd.OutOrStdout()
			if asJSON {
				qout = cmd.ErrOrStderr()
			}
			asked := 0
			approve := func(_ confighub.Step, shown string) (bool, error) {
				asked++
				_, _ = io.WriteString(qout, "this runs code:\n"+ui.SafeText(shown))
				return ask(ctx, cmd.InOrStdin(), qout, "Trust it at exactly this content?")
			}
			var res confighub.TrustResult
			if fromRepo {
				approve = func(s confighub.Step, shown string) (bool, error) {
					asked++
					_, _ = io.WriteString(qout, "a repository proposes this:\n"+ui.SafeText(shown))
					q := "Trust it at exactly this content?"
					if !s.Rendering.Executable {
						q = "Trust this repository file at exactly this content?"
						if argv := confighub.RepoSetup(he.Hub, s); len(argv) > 0 {
							q = "Trust this repository file at exactly this content? This also approves running the repo's setup command: " +
								// Exactly as the block above shows it: each argument
								// Go-quoted (no newline or control character survives
								// quoting), spaces inside an argument kept.
								ui.SafeText(strings.Join(quoteAll(argv), " "))
						}
					}
					return ask(ctx, cmd.InOrStdin(), qout, q)
				}
				res, err = confighub.TrustFromRepo(ctx, he.Hub, ref, project, tools, historyStoreCtx(ctx, he.Dirs), approve)
			} else {
				res, err = confighub.TrustItem(ctx, he.Hub, ref, tools, historyStoreCtx(ctx, he.Dirs), approve)
			}
			unchanged := errors.Is(err, confighub.ErrUnchanged)
			if err != nil && !unchanged {
				return hubFail(err)
			}
			if asJSON {
				if err := writeJSON(cmd.OutOrStdout(), newTrustJSON(res, unchanged)); err != nil {
					return err
				}
				if unchanged && asked > 0 {
					return errors.New("not approved: nothing was recorded")
				}
				return nil
			}
			for _, k := range res.Already {
				cmd.Printf("already trusted: %s\n", view.Safe(k))
			}
			for _, t := range res.Unrendered {
				cmd.Printf("not rendered now, nothing to approve: %s\n", view.Safe(t))
			}
			switch {
			case res.Event.ID != "":
				for _, k := range res.Changed {
					cmd.Printf("trusted %s\n", view.Safe(k))
				}
				cmd.Printf("recorded as %s; to go back: cairn undo\n", view.Safe(res.Event.ID))
			case len(res.Changed) > 0:
				// The repo file itself, in the task trust store (no history).
				for _, k := range res.Changed {
					cmd.Printf("trusted %s\n", view.Safe(k))
				}
			case unchanged && asked > 0:
				return errors.New("not approved: nothing was recorded")
			case unchanged:
				cmd.Println("nothing to approve")
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&tools, "tool", nil, "only this tool's rendering (e.g. claude); repeatable")
	cmd.Flags().BoolVar(&fromRepo, "from-repo", false, "approve the item a repository's .cairn.toml proposes (the whole file is shown)")
	cmd.Flags().StringVar(&project, "project", "", "with --from-repo: the project whose repository proposes the item")
	cmd.Flags().BoolVar(&preview, "preview", false, "print what the prompt would show; approve nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output (the questions go to stderr)")
	cmd.AddCommand(newConfigTrustLsCmd())
	return cmd
}

// trustPreview is config trust --preview: what the prompt would show, with
// secret-looking values hidden; no terminal, no lock, nothing written.
func trustPreview(cmd *cobra.Command, he *hubEnv, ref confighub.Ref, tools []string, fromRepo bool, project string, asJSON bool) error {
	res, err := confighub.TrustPreview(ctxOf(cmd), he.Hub, ref, tools, fromRepo, project)
	if err != nil {
		return hubFail(err)
	}
	pj := view.TrustPreviewJSONOf(res)
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), pj)
	}
	out := cmd.OutOrStdout()
	head := "this runs code:"
	if fromRepo {
		head = "a repository proposes this:"
	}
	for _, r := range pj.Renderings {
		_, _ = io.WriteString(out, head+"\n"+ui.SafeText(r.Prompt))
		if r.Hidden {
			_, _ = fmt.Fprintln(out, view.TrustHiddenNote)
		}
		if r.Trusted {
			_, _ = fmt.Fprintln(out, "already trusted at exactly this content")
		}
	}
	for _, t := range pj.Unrendered {
		_, _ = fmt.Fprintf(out, "not rendered now, nothing to approve: %s\n", t)
	}
	_, _ = fmt.Fprintf(out, "approve on a terminal with: %s\n", pj.Command)
	return nil
}

func newConfigTrustLsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the approvals of executable items",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			he, err := loadHub(cmd)
			if err != nil {
				return hubFail(err)
			}
			p, err := confighub.BuildPlan(ctxOf(cmd), he.Hub, confighub.Filter{NoOrphans: true})
			if err != nil && !errors.Is(err, confighub.ErrInventoryCorrupt) {
				return hubFail(err)
			}
			rs, err := confighub.TrustList(p)
			if err != nil {
				return hubFail(err)
			}
			if asJSON {
				if rs == nil {
					rs = []confighub.TrustRecord{}
				}
				return writeJSON(cmd.OutOrStdout(), rs)
			}
			if len(rs) == 0 {
				cmd.Println("no approvals")
				return nil
			}
			for _, r := range rs {
				h := r.Hash
				if len(h) > 12 {
					h = h[:12]
				}
				cmd.Printf("%s  %s  %s\n", view.Safe(r.Key), view.Safe(h), view.Safe(r.State))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func newConfigUntrustCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "untrust <item>",
		Short: "Revoke every approval of an item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := ctxOf(cmd)
			he, err := loadHub(cmd)
			if err != nil {
				return hubFail(err)
			}
			ref, err := confighub.ParseRef(args[0])
			if err != nil {
				return errors.New(view.Safe(err.Error()))
			}
			res, err := confighub.UntrustItem(ctx, he.Env, ref, historyStoreCtx(ctx, he.Dirs))
			unchanged := errors.Is(err, confighub.ErrUnchanged)
			if err != nil && !unchanged {
				return hubFail(err)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), newTrustJSON(res, unchanged))
			}
			if unchanged {
				cmd.Println("nothing to revoke")
				return nil
			}
			for _, k := range res.Changed {
				cmd.Printf("revoked %s\n", view.Safe(k))
			}
			cmd.Printf("recorded as %s; to go back: cairn undo\n", view.Safe(res.Event.ID))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func quoteAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strconv.Quote(s)
	}
	return out
}
