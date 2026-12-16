package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// hubLookPath finds a tool's binary for the hub doctor (a seam for tests).
var hubLookPath = exec.LookPath

// hubEnv is everything the read-side hub commands work on (view.Hub).
type hubEnv = view.Hub

// loadHub reads cairn.toml, the registered projects, the descriptors and
// the hub. It writes nothing and starts no process.
func loadHub(_ *cobra.Command) (*hubEnv, error) {
	cfg, _, err := loadConfig()
	if err != nil {
		return nil, err
	}
	e, err := baseEnv()
	if err != nil {
		return nil, err
	}
	return view.LoadHub(e, cfg)
}

const hubTemplate = `version = 1

# The cairn config hub: one source of truth for the configuration of your AI
# coding tools. Declare items here; "cairn config status" shows what would
# change in each tool. Nothing is written to a tool until you run
# "cairn config apply". Items of kind context, rule, skill, command, agent
# point at files below this directory (context/, rules/, skills/, ...).

# A shared context section, rendered into every chosen tool:
# [context.base]
# file = "context/base.md"
# tools = ["claude", "codex", "agy"]
# order = 10

# An MCP server. Never write a secret here: reference an environment variable.
# [mcp.github]
# command = "github-mcp-server"
# args = ["stdio"]
# env = { GITHUB_TOKEN = { env = "GITHUB_TOKEN" } }

# A skill (skills/review/SKILL.md) and a rule (rules/go-style.md):
# [skill.review]
# [rule.go-style]

# A setting in a tool's own settings file:
# [setting.codex]
# model_reasoning_effort = "high"
`

func newConfigInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Create a minimal config hub (never overwrites an existing one)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			hub := filepath.Join(dirs.Config, "hub")
			file := filepath.Join(hub, "hub.toml")
			// Directories first, hub.toml last: a failure never leaves a
			// hub.toml without its directories, and a re-run completes them.
			for _, d := range []string{"context", "rules", "skills", "commands", "agents", "snippets"} {
				// The hub is private (it holds the user's prompts): 0700 dirs,
				// 0600 files.
				if err := os.MkdirAll(filepath.Join(hub, d), 0o700); err != nil {
					return safeErr(err)
				}
			}
			err = fsx.Root{Dir: "/"}.CreateExclusive(file, []byte(hubTemplate), 0o600)
			if errors.Is(err, fs.ErrExist) {
				cmd.Printf("hub already exists: %s\n", view.Safe(file))
				return nil
			}
			if err != nil {
				return safeErr(err)
			}
			cmd.Printf("created %s\n", view.Safe(file))
			cmd.Println("next: edit hub.toml, then cairn config status")
			return nil
		},
	}
}

// showItem is one declaration in `config show --json`.
type showItem struct {
	ID          string            `json:"id"`
	Kind        string            `json:"kind"`
	Layer       string            `json:"layer"`
	Scope       string            `json:"scope"`
	Source      string            `json:"source"`
	ReplacedBy  string            `json:"replaced_by,omitempty"`
	Tools       []string          `json:"tools,omitempty"`
	Body        string            `json:"body,omitempty"`
	Paths       []string          `json:"paths,omitempty"`
	Command     string            `json:"command,omitempty"`
	Args        []string          `json:"args,omitempty"`
	URL         string            `json:"url,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Event       string            `json:"event,omitempty"`
	Matcher     string            `json:"matcher,omitempty"`
	Argv        []string          `json:"argv,omitempty"`
	Setting     string            `json:"setting,omitempty"`
	Plugin      string            `json:"plugin_source,omitempty"`
	Marketplace string            `json:"marketplace,omitempty"`
}

// refText shows a value: a reference as itself, a literal never.
func refText(v confighub.Value) string {
	switch {
	case v.Env != "":
		s := fmt.Sprintf("{ env = %q }", v.Env)
		if v.Prefix != "" {
			s = fmt.Sprintf("{ env = %q, prefix = %q }", v.Env, v.Prefix)
		}
		return s
	case len(v.SecretCmd) > 0:
		return fmt.Sprintf("{ secret_cmd = %q }", v.SecretCmd)
	}
	return "[literal]"
}

func refMap(m map[string]confighub.Value) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := map[string]string{}
	for k, v := range m {
		out[view.Safe(k)] = view.Safe(refText(v))
	}
	return out
}

func toShowItem(it confighub.Item, replacedBy string) showItem {
	s := showItem{
		ID: view.Safe(it.Ref.String()), Kind: view.Safe(it.Ref.Kind), Layer: view.Safe(it.LayerKey()), Scope: view.Safe(it.Scope),
		Source: view.Safe(it.Source()), ReplacedBy: view.Safe(replacedBy), Tools: view.SafeAll(it.Tools), Body: view.Safe(it.Body),
		Paths: view.SafeAll(it.Paths), Command: view.Safe(it.Command), Args: view.SafeArgv(it.Args), URL: view.Safe(it.URL),
		Env: refMap(it.Env), Headers: refMap(it.Headers), Event: view.Safe(it.Event), Matcher: view.Safe(it.Matcher),
		Argv: view.SafeArgv(it.Argv), Plugin: view.Safe(it.PluginSource), Marketplace: view.Safe(it.Marketplace),
	}
	if it.Setting != nil {
		s.Setting = view.Safe(fmt.Sprint(it.Setting))
	}
	return s
}

func printShowItem(cmd *cobra.Command, s showItem) {
	head := fmt.Sprintf("%s  %s  %s  %s", s.ID, s.Scope, s.Layer, s.Source)
	if s.ReplacedBy != "" {
		head += "  (replaced by " + s.ReplacedBy + ")"
	}
	cmd.Println(head)
	line := func(k, v string) {
		if v != "" {
			cmd.Printf("  %s: %s\n", k, v)
		}
	}
	line("tools", strings.Join(s.Tools, ", "))
	line("body", s.Body)
	line("paths", strings.Join(s.Paths, ", "))
	line("command", s.Command)
	line("args", strings.Join(s.Args, " "))
	line("url", s.URL)
	line("event", s.Event)
	line("matcher", s.Matcher)
	line("argv", strings.Join(s.Argv, " "))
	line("value", s.Setting)
	line("plugin", s.Plugin)
	line("marketplace", s.Marketplace)
	for _, m := range []struct {
		name string
		v    map[string]string
	}{{"env", s.Env}, {"headers", s.Headers}} {
		keys := make([]string, 0, len(m.v))
		for k := range m.v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			cmd.Printf("  %s.%s = %s\n", m.name, k, m.v[k])
		}
	}
}

func newConfigShowCmd() *cobra.Command {
	var effective, asJSON bool
	var project string
	cmd := &cobra.Command{
		Use:   "show [item]",
		Short: "Show the hub declarations of every layer (or the effective ones)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			he, err := loadHub(cmd)
			if err != nil {
				return err
			}
			if err := he.RequireProject(project); err != nil {
				return err
			}
			var want *confighub.Ref
			if len(args) == 1 {
				r, err := confighub.ParseRef(args[0])
				if err != nil {
					return errors.New(view.Safe(err.Error()))
				}
				want = &r
			}
			keep := func(it confighub.Item) bool {
				if want != nil && it.Ref != *want {
					return false
				}
				return project == "" || it.Scope == "" || it.Scope == "user" || it.Scope == "project:"+project
			}
			layerOrder := map[string]int{}
			for i, l := range he.Hub.Layers {
				layerOrder[l.Key()] = i
			}
			// Replacement is per scope: a project's items replace each
			// other, never the user's.
			current := map[string]string{}
			for _, it := range he.Hub.Items {
				k := it.Ref.String() + "\x00" + it.Scope
				if old, ok := current[k]; !ok || layerOrder[it.LayerKey()] > layerOrder[old] {
					current[k] = it.LayerKey()
				}
			}
			var out []showItem
			if !effective {
				for _, it := range he.Hub.Replaced {
					if !keep(it) {
						continue
					}
					// The layer that now holds the item, or, when a later
					// layer disabled it, the first layer after this one.
					by := current[it.Ref.String()+"\x00"+it.Scope]
					if by == "" {
						if i := layerOrder[it.LayerKey()] + 1; i < len(he.Hub.Layers) {
							by = he.Hub.Layers[i].Key()
						}
					}
					out = append(out, toShowItem(it, by))
				}
			}
			for _, it := range he.Hub.Items {
				if keep(it) {
					out = append(out, toShowItem(it, ""))
				}
			}
			sort.SliceStable(out, func(i, j int) bool {
				a, b := out[i], out[j]
				if a.ID != b.ID {
					return a.ID < b.ID
				}
				return layerOrder[a.Layer] < layerOrder[b.Layer]
			})
			if asJSON {
				if out == nil {
					out = []showItem{}
				}
				return writeJSON(cmd.OutOrStdout(), showJSON{Items: out, Problems: view.ProblemsJSON(he.Problems)})
			}
			for _, p := range he.Problems {
				cmd.PrintErrln(problemText(p))
			}
			if len(out) == 0 {
				cmd.Println("no hub items (cairn config init creates a hub)")
			}
			for _, s := range out {
				printShowItem(cmd, s)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&effective, "effective", false, "show only the effective items, not every layer")
	cmd.Flags().StringVar(&project, "project", "", "show user items and those of this project")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func problemText(p confighub.Problem) string {
	s := view.Safe(p.String())
	if p.Warn {
		return "warning: " + s
	}
	return s
}

type showJSON struct {
	Items    []showItem         `json:"items"`
	Problems []view.ProblemJSON `json:"problems"`
}

func newConfigStatusCmd() *cobra.Command {
	var asJSON, exitCode bool
	var project string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show, per item and tool, whether the tool files match the hub",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			he, err := loadHub(cmd)
			if err != nil {
				return err
			}
			if err := he.RequireProject(project); err != nil {
				return err
			}
			st, err := view.HubStatusOf(ctxOf(cmd), he, project, false)
			if err != nil {
				return safeErr(err)
			}
			rep := st.Report
			if asJSON {
				if err := writeJSON(cmd.OutOrStdout(), st.JSON); err != nil {
					return err
				}
			} else {
				for _, pr := range st.Problems {
					cmd.PrintErrln(problemText(pr))
				}
				for _, it := range rep.Items {
					for _, r := range it.Renderings {
						path := r.Path
						if r.Key != "" {
							path += "#" + r.Key
						}
						cmd.Println(strings.TrimRight(fmt.Sprintf("%s  %s  %s  %s  %s", it.ID, r.Tool, r.Scope, r.State, path), " "))
						if r.Fix != "" {
							cmd.Printf("  fix: %s\n", r.Fix)
						}
					}
				}
				for _, sk := range rep.Skipped {
					cmd.Printf("skipped  %s  %s\n", sk.Path, sk.Reason)
					if sk.Fix != "" {
						cmd.Printf("  fix: %s\n", sk.Fix)
					}
				}
				cmd.Println(confighub.CountsLine(st.Counts))
			}
			if st.HasErr {
				return errors.New("the hub has problems")
			}
			if exitCode && st.Differs {
				return &ExitError{Code: 3}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "include this project's items")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	cmd.Flags().BoolVar(&exitCode, "exit-code", false, "exit 3 when any target differs")
	return cmd
}

// explainHub answers `config explain hub.<kind>.<id>`: the layer and file
// that set the item and why each of its renderings is in its state.
func explainHub(cmd *cobra.Command, key string) error {
	he, err := loadHub(cmd)
	if err != nil {
		return err
	}
	line, err := confighub.Explain(he.Hub, key)
	if err != nil {
		return err
	}
	cmd.Println(line)
	ref, _ := confighub.ParseRef(strings.TrimPrefix(key, "hub."))
	p, err := confighub.BuildPlan(ctxOf(cmd), he.Hub, confighub.Filter{Items: []confighub.Ref{ref}})
	if err != nil && !errors.Is(err, confighub.ErrInventoryCorrupt) {
		return safeErr(err)
	}
	for _, it := range p.Report(false).Items {
		for _, r := range it.Renderings {
			path := r.Path
			if r.Key != "" {
				path += "#" + r.Key
			}
			cmd.Printf("  %s %s: %s  %s\n", r.Tool, r.Scope, r.State, path)
			if r.Fix != "" {
				cmd.Printf("    fix: %s\n", r.Fix)
			}
		}
	}
	return nil
}

// validateHub prints the hub problems; it fails when one is an error.
func validateHub(cmd *cobra.Command) (bool, error) {
	he, err := loadHub(cmd)
	if err != nil {
		return false, err
	}
	bad := false
	for _, p := range he.Problems {
		cmd.PrintErrln(problemText(p))
		bad = bad || !p.Warn
	}
	return !bad, nil
}

// hubChecks builds the confighub doctor checks. Without full and without a
// hub it is one skipped check: plain `cairn doctor` stays fast and writes
// nothing for a user who has no hub.
func hubChecks(ctx context.Context, full bool, tool string) ([]doctor.Check, error) {
	he, err := loadHub(nil)
	if err != nil {
		return nil, err
	}
	if !full {
		if _, err := os.Stat(filepath.Join(he.Dirs.Config, "hub", "hub.toml")); err != nil {
			return []doctor.Check{hubCheck{"confighub.hub", "Config hub", func(context.Context) doctor.Result {
				return doctor.Result{Status: doctor.Skip, Evidence: "no hub yet (cairn config init creates one)"}
			}}}, nil
		}
	}
	checks := confighub.Checks(ctx, he.Env, he.Hub, he.Problems, he.Descs)
	if tool == "" {
		return checks, nil
	}
	if !slices.ContainsFunc(he.Descs, func(d confighub.Descriptor) bool { return d.Tool == tool }) {
		return nil, fmt.Errorf("unknown tool %s", view.Safe(tool))
	}
	var kept []doctor.Check
	for _, c := range checks {
		id := c.ID()
		if strings.HasPrefix(id, "confighub."+tool+".") || id == "confighub.hub" || id == "confighub.states" {
			kept = append(kept, c)
		}
	}
	return kept, nil
}

type hubCheck struct {
	id, title string
	run       func(context.Context) doctor.Result
}

func (c hubCheck) ID() string    { return c.id }
func (c hubCheck) Title() string { return c.title }
func (c hubCheck) Run(ctx context.Context) doctor.Result {
	r := c.run(ctx)
	r.ID, r.Title = c.id, c.title
	return r
}

// confighubChecks is the confighub section of `cairn doctor`.
var confighubChecks = func(ctx context.Context) ([]doctor.Check, error) { return hubChecks(ctx, false, "") }

func newConfigDoctorCmd() *cobra.Command {
	var tool string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the hub and the installed tools (version and help queries only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			checks, err := hubChecks(ctxOf(cmd), true, tool)
			if err != nil {
				return err
			}
			return renderDoctor(cmd, doctor.Run(ctxOf(cmd), checks), asJSON, "cairn config doctor")
		},
	}
	cmd.Flags().StringVar(&tool, "tool", "", "check only this tool")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func renderDoctor(cmd *cobra.Command, rs []doctor.Result, asJSON bool, title string) error {
	if asJSON {
		if err := writeJSON(cmd.OutOrStdout(), view.DoctorJSON(rs)); err != nil {
			return err
		}
	} else if len(rs) == 0 {
		cmd.Println("no checks registered")
	} else if st, ok := styleFor(cmd.OutOrStdout()); ok {
		doctor.RenderStyled(cmd.OutOrStdout(), rs, st, title)
	} else {
		doctor.Render(cmd.OutOrStdout(), rs)
	}
	if code := doctor.ExitCode(rs); code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}
