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
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/confighub"
	"github.com/mrqwer/cairn/internal/doctor"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/xdg"
)

// hubLookPath finds a tool's binary for the hub doctor (a seam for tests).
var hubLookPath = exec.LookPath

// hubEnv is everything the read-side hub commands work on.
type hubEnv struct {
	dirs     xdg.Dirs
	env      confighub.Env
	hub      confighub.Hub
	problems []confighub.Problem
	descs    []confighub.Descriptor
}

// loadHub reads cairn.toml, the registered projects, the descriptors and
// the hub. It writes nothing and starts no process.
func loadHub(_ *cobra.Command) (*hubEnv, error) {
	cfg, _, err := loadConfig()
	if err != nil {
		return nil, err
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil, err
	}
	e := confighub.Env{
		XDG: dirs, Getenv: os.Getenv, LookPath: hubLookPath,
		Profile: cfg.Profile, Tools: cfg.Confighub.Tools, Now: time.Now,
	}
	e.FollowRoots = hubFollowRoots(cfg, dirs)
	// A broken project registry does not stop the user-scope commands.
	if ws, err := loadWorkspace(); err == nil {
		for _, p := range ws.projects {
			e.Projects = append(e.Projects, confighub.Project{ID: p.ID, Root: p.Root})
		}
	}
	e = e.WithMemo()
	ds, dps := confighub.LoadDescriptors(e)
	e.KnownTool = confighub.KnownTools(ds)
	h, ps := confighub.Load(e)
	return &hubEnv{dirs: dirs, env: e, hub: h, problems: append(dps, ps...), descs: ds}, nil
}

// hubFollowRoots is confighub.follow_roots with "~/" expanded.
func hubFollowRoots(cfg *config.Config, dirs xdg.Dirs) []string {
	var out []string
	for _, r := range cfg.Confighub.FollowRoots {
		if rest, ok := strings.CutPrefix(r, "~/"); ok {
			r = filepath.Join(dirs.Home, rest)
		}
		out = append(out, r)
	}
	return out
}

func (he *hubEnv) requireProject(id string) error {
	if id == "" {
		return nil
	}
	for _, p := range he.env.Projects {
		if p.ID == id {
			return nil
		}
	}
	return fmt.Errorf("no registered project %s", ui.SafeLine(id))
}

// safe is a one-line string fit for the terminal and free of secrets.
func safe(s string) string { return ui.SafeLine(index.Redact(ui.SafeLine(s))) }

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
				cmd.Printf("hub already exists: %s\n", safe(file))
				return nil
			}
			if err != nil {
				return safeErr(err)
			}
			cmd.Printf("created %s\n", safe(file))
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

func safeAll(ss []string) []string {
	var out []string
	for _, s := range ss {
		out = append(out, safe(s))
	}
	return out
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
		out[safe(k)] = safe(refText(v))
	}
	return out
}

func toShowItem(it confighub.Item, replacedBy string) showItem {
	s := showItem{
		ID: safe(it.Ref.String()), Kind: safe(it.Ref.Kind), Layer: safe(it.LayerKey()), Scope: safe(it.Scope),
		Source: safe(it.Source()), ReplacedBy: safe(replacedBy), Tools: safeAll(it.Tools), Body: safe(it.Body),
		Paths: safeAll(it.Paths), Command: safe(it.Command), Args: safeAll(it.Args), URL: safe(it.URL),
		Env: refMap(it.Env), Headers: refMap(it.Headers), Event: safe(it.Event), Matcher: safe(it.Matcher),
		Argv: safeAll(it.Argv), Plugin: safe(it.PluginSource), Marketplace: safe(it.Marketplace),
	}
	if it.Setting != nil {
		s.Setting = safe(fmt.Sprint(it.Setting))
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
			if err := he.requireProject(project); err != nil {
				return err
			}
			var want *confighub.Ref
			if len(args) == 1 {
				r, err := confighub.ParseRef(args[0])
				if err != nil {
					return errors.New(safe(err.Error()))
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
			for i, l := range he.hub.Layers {
				layerOrder[l.Key()] = i
			}
			// Replacement is per scope: a project's items replace each
			// other, never the user's.
			current := map[string]string{}
			for _, it := range he.hub.Items {
				k := it.Ref.String() + "\x00" + it.Scope
				if old, ok := current[k]; !ok || layerOrder[it.LayerKey()] > layerOrder[old] {
					current[k] = it.LayerKey()
				}
			}
			var out []showItem
			if !effective {
				for _, it := range he.hub.Replaced {
					if !keep(it) {
						continue
					}
					// The layer that now holds the item, or, when a later
					// layer disabled it, the first layer after this one.
					by := current[it.Ref.String()+"\x00"+it.Scope]
					if by == "" {
						if i := layerOrder[it.LayerKey()] + 1; i < len(he.hub.Layers) {
							by = he.hub.Layers[i].Key()
						}
					}
					out = append(out, toShowItem(it, by))
				}
			}
			for _, it := range he.hub.Items {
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
				return writeJSON(cmd.OutOrStdout(), showJSON{Items: out, Problems: problemsJSON(he.problems)})
			}
			for _, p := range he.problems {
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
	s := safe(p.String())
	if p.Warn {
		return "warning: " + s
	}
	return s
}

type showJSON struct {
	Items    []showItem    `json:"items"`
	Problems []problemJSON `json:"problems"`
}

func problemsJSON(ps []confighub.Problem) []problemJSON {
	out := []problemJSON{}
	for _, pr := range ps {
		out = append(out, problemJSON{File: safe(pr.File), Line: pr.Line, Msg: safe(pr.Msg), Warn: pr.Warn})
	}
	return out
}

type hubStatusJSON struct {
	confighub.Report
	Problems []problemJSON `json:"problems"`
}

type problemJSON struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Msg  string `json:"msg"`
	Warn bool   `json:"warn"`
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
			if err := he.requireProject(project); err != nil {
				return err
			}
			p, err := confighub.BuildPlan(ctxOf(cmd), he.hub, confighub.Filter{Project: project})
			if err != nil && !errors.Is(err, confighub.ErrInventoryCorrupt) {
				return safeErr(err)
			}
			probs := append(slices.Clone(he.problems), p.Problems...)
			sort.SliceStable(probs, func(i, j int) bool { return probs[i].String() < probs[j].String() })
			probs = slices.Compact(probs)
			rep := p.Report(false)
			hasErr := false
			pj := []problemJSON{}
			for _, pr := range probs {
				hasErr = hasErr || !pr.Warn
				pj = append(pj, problemJSON{File: safe(pr.File), Line: pr.Line, Msg: safe(pr.Msg), Warn: pr.Warn})
			}
			diff := false
			counts := map[string]int{}
			for _, it := range rep.Items {
				for _, r := range it.Renderings {
					counts[r.State]++
					diff = diff || !hubSame(r.State)
				}
			}
			if asJSON {
				if err := writeJSON(cmd.OutOrStdout(), hubStatusJSON{Report: rep, Problems: pj}); err != nil {
					return err
				}
			} else {
				for _, pr := range probs {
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
				cmd.Println(confighub.CountsLine(counts))
			}
			if hasErr {
				return errors.New("the hub has problems")
			}
			if exitCode && diff {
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
	line, err := confighub.Explain(he.hub, key)
	if err != nil {
		return err
	}
	cmd.Println(line)
	ref, _ := confighub.ParseRef(strings.TrimPrefix(key, "hub."))
	p, err := confighub.BuildPlan(ctxOf(cmd), he.hub, confighub.Filter{Items: []confighub.Ref{ref}})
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
	for _, p := range he.problems {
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
		if _, err := os.Stat(filepath.Join(he.dirs.Config, "hub", "hub.toml")); err != nil {
			return []doctor.Check{hubCheck{"confighub.hub", "Config hub", func(context.Context) doctor.Result {
				return doctor.Result{Status: doctor.Skip, Evidence: "no hub yet (cairn config init creates one)"}
			}}}, nil
		}
	}
	checks := confighub.Checks(ctx, he.env, he.hub, he.problems, he.descs)
	if tool == "" {
		return checks, nil
	}
	if !slices.ContainsFunc(he.descs, func(d confighub.Descriptor) bool { return d.Tool == tool }) {
		return nil, fmt.Errorf("unknown tool %s", safe(tool))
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
		out := make([]jsonResult, 0, len(rs))
		for _, r := range rs {
			out = append(out, jsonResult{r.ID, r.Title, r.Status.String(), r.Evidence, r.Fix})
		}
		if err := writeJSON(cmd.OutOrStdout(), out); err != nil {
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
