package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	agentsdoctor "github.com/mrqwer/cairn/v4/internal/agents/doctor"
	"github.com/mrqwer/cairn/v4/internal/agents/profile"
	"github.com/mrqwer/cairn/v4/internal/agents/task"
	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// Seams for tests: how ccusage is found and run.
var (
	usageLookPath              = exec.LookPath
	usageRunner   execx.Runner = stdoutRunner{}
)

// stdoutRunner runs a command without a shell and returns its standard
// output only (a tool's notes on stderr stay out of its JSON), at most
// one byte more than profile.MaxUsageOutput; the rest is discarded.
type stdoutRunner struct{}

func (stdoutRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, name, args...)
	c.WaitDelay = 5 * time.Second
	var w capWriter
	w.max = profile.MaxUsageOutput + 1
	c.Stdout = &w
	err := c.Run()
	return w.buf.Bytes(), err
}

// capWriter keeps the first max bytes written and discards the rest, so
// the child never blocks on a full pipe.
type capWriter struct {
	buf bytes.Buffer
	max int
}

func (w *capWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// loadProfiles reads the agent profiles file.
func (e *agentsEnv) loadProfiles() (map[string]profile.Profile, []profile.LoadError, error) {
	return profile.Load(wsRoot, e.dirs)
}

// launchSetup is the profile a launch uses and what it passes.
type launchSetup struct {
	name, src   string
	args        []string
	unsupported []string
	risky       []string
}

// launchProfile resolves the profile of a launch in project p (the
// conversation's own, else the task's, else the project's default),
// refuses an unknown one and risky flags the project has not acknowledged,
// and maps it to the tool's arguments.
func (e *agentsEnv) launchProfile(a adapter.Adapter, p workspace.Project, convProfile, taskProfile, model string) (launchSetup, error) {
	var ls launchSetup
	ls.name, ls.src = profile.Resolve(convProfile, taskProfile, p.Agents.DefaultProfile)
	var pr profile.Profile
	if ls.name != "" {
		ps, lerrs, err := e.loadProfiles()
		if err != nil {
			return ls, err
		}
		var ok bool
		if pr, ok = ps[ls.name]; !ok {
			for _, le := range lerrs {
				if le.Profile == ls.name || le.Profile == "" {
					return ls, fmt.Errorf("profile %s (from the %s) cannot be used: %v", ls.name, ls.src, le)
				}
			}
			names := make([]string, 0, len(ps))
			for n := range ps {
				names = append(names, n)
			}
			sort.Strings(names)
			return ls, fmt.Errorf("unknown profile %q (from the %s; defined: %s in %s)", ls.name, ls.src,
				orNone(strings.Join(names, ", ")), profile.Path(e.dirs))
		}
	}
	if model != "" {
		pr = withModel(pr, a.Name, model)
	}
	if err := profile.Check(a, pr); err != nil {
		return ls, err
	}
	if err := profile.Authorize(pr, a, p); err != nil {
		return ls, err
	}
	ls.args, ls.unsupported = profile.Args(a, pr)
	ls.risky = profile.RiskyFlags(a, pr)
	return ls, nil
}

// withModel is p with model as its model for tool (over a per-tool one
// too): the conversation's own model (agent set --model).
func withModel(p profile.Profile, tool, model string) profile.Profile {
	q := profile.Profile{Name: p.Name, Settings: map[string]string{}, Tools: map[string]map[string]string{}}
	if q.Name == "" {
		q.Name = "(conversation)"
	}
	for k, v := range p.Settings {
		q.Settings[k] = v
	}
	q.Settings["model"] = model
	for t, m := range p.Tools {
		q.Tools[t] = map[string]string{}
		for k, v := range m {
			q.Tools[t][k] = v
		}
	}
	if q.Tools[tool] != nil {
		q.Tools[tool]["model"] = model
	}
	return q
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// report prints what the profile of a new conversation does.
func (ls launchSetup) report(w io.Writer, tool, project string) {
	if ls.name != "" {
		_, _ = fmt.Fprintf(w, "profile %s (from the %s): %s\n", ls.name, ls.src, ui.SafeLine(orNone(strings.Join(ls.args, " "))))
	}
	if len(ls.unsupported) > 0 {
		_, _ = fmt.Fprintf(w, "note: %s cannot express %s; left out\n", tool, strings.Join(ls.unsupported, ", "))
	}
	if len(ls.risky) > 0 {
		_, _ = fmt.Fprintf(w, "! %s is launched with %s, which skips its permission checks or sandbox (allowed by i_understand_the_risk in project %s)\n",
			tool, strings.Join(ls.risky, ", "), project)
	}
}

// checkProfileFlag validates a --profile value before anything is created.
func checkProfileFlag(name string) error {
	if name != "" && !profile.ValidName(name) {
		return fmt.Errorf("--profile %q is not a profile name ([a-z0-9][a-z0-9_-]{0,62})", ui.SafeLine(name))
	}
	return nil
}

// paneProfileArgs is the pane wrapper's ProfileArgs: the launch resolves
// the profile again from the current project and task files, so a
// withdrawn acknowledgement stops a risky launch; the record's risk mark
// follows what is passed. A task file that cannot be read is said; its
// profile is unknown then, so a launch that would be risky is refused.
func (e *agentsEnv) paneProfileArgs(out io.Writer) func(conv.Conversation, adapter.Adapter) ([]string, error) {
	return func(c conv.Conversation, a adapter.Adapter) ([]string, error) {
		p := workspace.Project{ID: c.Project}
		if ws, err := loadWorkspace(); err == nil {
			if wp, ok := ws.Project(c.Project); ok {
				p = wp
			}
		}
		taskProfile, taskUnread := "", false
		if c.Task != "" {
			ts, _, err := task.Load(wsRoot, e.dirs)
			var tk task.Task
			if err == nil {
				tk, err = task.Find(ts, c.Task)
			}
			if err != nil {
				taskUnread = true
				_, _ = fmt.Fprintf(out, "note: task %s cannot be read (%s); its profile is not applied\n", c.Task, ui.SafeLine(err.Error()))
			}
			taskProfile = tk.Profile
		}
		ls, err := e.launchProfile(a, p, c.Profile, taskProfile, c.Model)
		if err != nil {
			return nil, err
		}
		if taskUnread && c.Profile == "" && len(ls.risky) > 0 {
			return nil, fmt.Errorf("task %s cannot be read, and without its profile the launch would pass %s; fix the task file first",
				c.Task, strings.Join(ls.risky, ", "))
		}
		if len(ls.unsupported) > 0 {
			_, _ = fmt.Fprintf(out, "note: %s cannot express %s; left out\n", a.Name, strings.Join(ls.unsupported, ", "))
		}
		risk := len(ls.risky) > 0
		if risk {
			_, _ = fmt.Fprintf(out, "! launched with %s (allowed by i_understand_the_risk in project %s)\n", strings.Join(ls.risky, ", "), p.ID)
		}
		if risk != c.Risk {
			_, _ = e.store.Update(c.ID, func(r *conv.Conversation) error { r.Risk = risk; return nil })
		}
		var dirs []string
		for _, d := range p.Dirs {
			if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
				_, _ = fmt.Fprintf(out, "note: project dir %s is missing; not passed to %s\n", ui.SafeLine(d), a.Name)
				continue
			}
			dirs = append(dirs, d)
		}
		args := append(ls.args, a.DirArgs(dirs)...)
		margs, err := hubMCPArgs(a, e.dirs, agentSelf())
		if err != nil {
			_, _ = fmt.Fprintf(out, "note: the hub tools are not passed to %s: %s\n", a.Name, ui.SafeLine(err.Error()))
		}
		return append(args, margs...), nil
	}
}

// profileFindings are the profile part of agents doctor: problems in
// profiles.toml and each project that acknowledges risky flags.
func (e *agentsEnv) profileFindings() []agentsdoctor.Finding {
	var out []agentsdoctor.Finding
	if _, lerrs, err := e.loadProfiles(); err != nil {
		out = append(out, agentsdoctor.Finding{Tool: "profiles", Check: "load", Level: agentsdoctor.LevelWarn, Detail: err.Error()})
	} else {
		for _, le := range lerrs {
			out = append(out, agentsdoctor.Finding{Tool: "profiles", Check: "load", Level: agentsdoctor.LevelWarn, Detail: ui.SafeLine(le.Error())})
		}
	}
	if profile.UsesOldPath(wsRoot, e.dirs) {
		out = append(out, agentsdoctor.Finding{Tool: "profiles", Check: "path", Level: agentsdoctor.LevelWarn,
			Detail: "profiles are read from " + profile.OldPath(e.dirs) + "; move the file to " + profile.Path(e.dirs)})
	}
	if ws, err := loadWorkspace(); err == nil {
		for _, p := range ws.Projects {
			if p.Agents.IUnderstandTheRisk {
				out = append(out, agentsdoctor.Finding{Tool: "profiles", Check: "risk", Level: agentsdoctor.LevelWarn,
					Detail: "! project " + p.ID + " allows flags that skip permission checks (i_understand_the_risk = true)"})
			}
		}
	}
	return out
}

// sandboxFinding reports the sandbox a tool's own config sets (cairn
// passes none unless a profile does); nothing when the adapter names no
// config or the tool leaves it unset.
func (e *agentsEnv) sandboxFinding(a adapter.Adapter) []agentsdoctor.Finding {
	s, ok, err := profile.ToolSandbox(wsRoot, e.dirs, a)
	switch {
	case err != nil:
		return []agentsdoctor.Finding{{Tool: a.Name, Check: "sandbox", Level: agentsdoctor.LevelWarn,
			Detail: "cannot read the tool's sandbox setting: " + ui.SafeLine(err.Error())}}
	case !ok:
		return nil
	case s.Risky:
		return []agentsdoctor.Finding{{Tool: a.Name, Check: "sandbox", Level: agentsdoctor.LevelWarn,
			Detail: fmt.Sprintf("! %s sets %s = %q: conversations without a sandbox profile run unsandboxed", s.File, a.SandboxConfig.Key, ui.SafeLine(s.Value))}}
	}
	return []agentsdoctor.Finding{{Tool: a.Name, Check: "sandbox", Level: agentsdoctor.LevelOK,
		Detail: fmt.Sprintf("%s = %q in %s (used unless a profile sets sandbox)", a.SandboxConfig.Key, ui.SafeLine(s.Value), s.File)}}
}

func newAgentsProfileCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "Agent profiles: list them and set a project's default",
	}
	cmd.AddCommand(newAgentsProfileLsCmd(), newAgentsProfileDefaultCmd())
	return cmd
}

type profileToolJSON struct {
	Tool        string   `json:"tool"`
	Args        []string `json:"args"`
	Unsupported []string `json:"unsupported"`
	Risky       []string `json:"risky"`
	Problem     string   `json:"problem,omitempty"`
}

type profileJSON struct {
	Name     string            `json:"name"`
	Settings map[string]string `json:"settings"`
	Tools    []profileToolJSON `json:"tools"`
}

func newAgentsProfileLsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List profiles and what each passes to each tool (! marks flags that skip permission checks)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			ps, lerrs, err := e.loadProfiles()
			if err != nil {
				return err
			}
			names := make([]string, 0, len(ps))
			for n := range ps {
				names = append(names, n)
			}
			sort.Strings(names)
			tools := make([]string, 0, len(e.adapters))
			for n := range e.adapters {
				tools = append(tools, n)
			}
			sort.Strings(tools)
			rows := make([]profileJSON, 0, len(names))
			for _, n := range names {
				r := profileJSON{Name: n, Settings: ps[n].Settings}
				for _, t := range tools {
					a := e.adapters[t]
					args, uns := profile.Args(a, ps[n])
					tj := profileToolJSON{Tool: t, Args: nonNil(args), Unsupported: nonNil(uns),
						Risky: nonNil(profile.RiskyFlags(a, ps[n]))}
					if err := profile.Check(a, ps[n]); err != nil {
						tj.Problem = err.Error()
					}
					r.Tools = append(r.Tools, tj)
				}
				rows = append(rows, r)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, rows)
			}
			if len(rows) == 0 {
				_, _ = fmt.Fprintf(out, "no profiles (define them in %s)\n", profile.Path(e.dirs))
			}
			for _, r := range rows {
				var kv []string
				for _, k := range profile.Keys {
					if v, ok := r.Settings[k]; ok {
						kv = append(kv, k+"="+v)
					}
				}
				_, _ = fmt.Fprintf(out, "%s  %s\n", r.Name, ui.SafeLine(strings.Join(kv, " ")))
				for _, t := range r.Tools {
					badge := " "
					if len(t.Risky) > 0 {
						badge = "!"
					}
					line := fmt.Sprintf("  %s %s %s", badge, ui.Pad(ui.SafeLine(t.Tool), 8), ui.SafeLine(orNone(strings.Join(t.Args, " "))))
					if len(t.Unsupported) > 0 {
						line += "  (cannot express: " + strings.Join(t.Unsupported, ", ") + ")"
					}
					if t.Problem != "" {
						line += "  refused: " + ui.SafeLine(t.Problem)
					}
					_, _ = fmt.Fprintln(out, line)
				}
			}
			if ws, err := loadWorkspace(); err == nil {
				for _, p := range ws.Projects {
					if p.Agents.DefaultProfile == "" && !p.Agents.IUnderstandTheRisk {
						continue
					}
					line := "project " + p.ID
					if p.Agents.DefaultProfile != "" {
						line += ": default " + p.Agents.DefaultProfile
					}
					if p.Agents.IUnderstandTheRisk {
						line += "  ! i_understand_the_risk = true"
					}
					_, _ = fmt.Fprintln(out, line)
				}
			}
			for _, le := range lerrs {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "problem:", ui.SafeLine(le.Error()))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func newAgentsProfileDefaultCmd() *cobra.Command {
	var project string
	var clear bool
	cmd := &cobra.Command{
		Use:   "default [<profile>] --project <id>",
		Short: "Set (or --clear) the profile a project's conversations use unless they name one (undoable)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			if (name == "") == !clear {
				return errors.New("give a profile name or --clear")
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			ws, err := loadWorkspace()
			if err != nil {
				return err
			}
			p, err := projectFor(ws, project)
			if err != nil {
				return err
			}
			if name != "" {
				if err := checkProfileFlag(name); err != nil {
					return err
				}
				ps, _, err := e.loadProfiles()
				if err != nil {
					return err
				}
				if _, ok := ps[name]; !ok {
					return fmt.Errorf("unknown profile %q (see: cairn agent profile ls)", name)
				}
			}
			unlock, err := lockApply(cmd)
			if err != nil {
				return err
			}
			defer unlock()
			f, warn, err := projectEdit(e.dirs, p.ID, func(raw *workspace.Project, before []byte) func(workspace.Project) ([]byte, bool) {
				raw.Agents.DefaultProfile = name
				return func(want workspace.Project) ([]byte, bool) {
					return accept(setDefaultProfileText(string(before), name), want)
				}
			})
			if err != nil {
				return err
			}
			if warn != "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
			}
			summary := "clear the default profile of " + p.ID
			if name != "" {
				summary = "default profile of " + p.ID + ": " + name
			}
			if err := commitEdits(e.dirs, "agents.profile", summary, []fileEdit{f}); err != nil {
				return err
			}
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), summary)
			return nil
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "project (default: the one containing the current directory)")
	cmd.Flags().BoolVar(&clear, "clear", false, "remove the project's default profile")
	return cmd
}

// setDefaultProfileText sets (or, with name "", removes) default_profile in
// the [agents] table of a project file's text.
func setDefaultProfileText(text, name string) string {
	return setTableKeyText(text, "agents", "default_profile", name)
}

// setTableKeyText sets key = "value" (or, with value "", removes the key)
// in [table] of a TOML text, leaving every other line as it is; the table
// is added at the end when missing. key is a bare key.
func setTableKeyText(text, table, key, value string) string {
	lines := strings.SplitAfter(text, "\n")
	header, set := -1, -1
	in := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			rest, isTable := strings.CutPrefix(t, "["+table+"]")
			in = isTable && (rest == "" || strings.HasPrefix(strings.TrimSpace(rest), "#"))
			if in {
				header = i
			}
			continue
		}
		if in && set < 0 {
			if k, _, ok := strings.Cut(t, "="); ok && strings.Trim(strings.TrimSpace(k), `"'`) == key {
				set = i
			}
		}
	}
	line := key + " = " + strconv.Quote(value) + "\n"
	switch {
	case set >= 0 && value == "":
		lines = append(lines[:set], lines[set+1:]...)
	case set >= 0:
		lines[set] = line
	case value == "":
	case header >= 0:
		lines = append(lines[:header+1], append([]string{line}, lines[header+1:]...)...)
	default:
		if text != "" && !strings.HasSuffix(text, "\n") {
			lines = append(lines, "\n")
		}
		lines = append(lines, "\n["+table+"]\n", line)
	}
	return strings.Join(lines, "")
}

func newAgentsUsageCmd() *cobra.Command {
	var by string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "usage",
		Short: "Tokens and estimated cost per tool, project or task (from ccusage, if installed)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := baseEnv()
			if err != nil {
				return err
			}
			res, err := view.Usage(ctxOf(cmd), e, by)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, res)
			}
			for _, w := range res.Warnings {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning:", ui.SafeLine(w))
			}
			why := res.Why
			if len(res.Sources) == 0 {
				if len(why) == 0 {
					why = []string{"no conversations"}
				}
				_, _ = fmt.Fprintf(out, "usage: unavailable (%s)\n", ui.SafeLine(strings.Join(why, "; ")))
				return nil
			}
			st, styled := styleFor(out)
			head := fmt.Sprintf("%s %s %s %s", ui.Pad(strings.ToUpper(by), 28), ui.Pad("CONVERSATIONS", 14), ui.Pad("TOKENS", 12), "COST (estimate)")
			if styled {
				head = st.Dim(head)
			}
			_, _ = fmt.Fprintln(out, head)
			for _, g := range res.Groups {
				convs := fmt.Sprintf("%d/%d", g.WithData, g.Conversations)
				_, _ = fmt.Fprintf(out, "%s %s %s ~$%.2f\n", ui.Pad(ui.SafeLine(g.Key), 28), ui.Pad(convs, 14), ui.Pad(fmt.Sprint(g.Tokens), 12), g.CostUSD)
			}
			_, _ = fmt.Fprintf(out, "source: %s; conversations with data / all; costs are estimates, not a bill\n", strings.Join(res.Sources, ", "))
			if len(why) > 0 {
				_, _ = fmt.Fprintf(out, "without data: %s\n", ui.SafeLine(strings.Join(why, "; ")))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&by, "by", "tool", "group by tool, project or task")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}
