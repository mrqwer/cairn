package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	agentsdoctor "github.com/mrqwer/cairn/v3/internal/agents/doctor"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/harness"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// History kinds of agent hooks install and uninstall.
const (
	kindHooksInstall   = "agents.hooks.install"
	kindHooksUninstall = "agents.hooks.uninstall"
)

// newAgentsHooksCmd is "agent hooks" (spec §8.2): cairn's event hooks in a
// tool's own settings, for agents started by hand. Off by default:
// conversations cairn starts get their hooks per process.
func newAgentsHooksCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hooks",
		Short: "cairn's event hooks in a tool's own settings (opt-in; undoable)",
	}
	cmd.AddCommand(newHooksEditCmd(true), newHooksEditCmd(false), newHooksStatusCmd())
	return cmd
}

// hookFile is one tool settings file cairn's hooks go in: the account's
// file and, when that is a link, the file it links to (written; the link
// stays).
type hookFile struct {
	Tool    string   `json:"tool"`
	Account []string `json:"accounts"`
	Path    string   `json:"path"`
	Target  string   `json:"target"`
	perm    fs.FileMode
	// bad: the account's file cannot be resolved (no directory, a
	// dangling or looping link); it is reported, never written.
	bad string
	// same is Target with every symlink resolved: the file's identity.
	same string
}

// hookTool is the adapter of tool when cairn can install hooks for it.
func hookTool(e *agentsEnv, tool string) (adapter.Adapter, string, error) {
	a, ok := e.adapter(tool)
	if !ok {
		return a, "", fmt.Errorf("unknown tool %q", tool)
	}
	switch a.Capabilities.Hooks {
	case "settings-file":
		return a, "settings.json", nil
	case "config-override":
		return a, "config.toml", nil
	}
	return a, "", fmt.Errorf("%s has no hooks cairn can install (its adapter declares none)", tool)
}

// hookFiles are the files of tool's accounts (one, or all with main),
// each written file once. An account whose file cannot be resolved is a
// file of its own with bad set, so it never hides the others; main's
// directory missing is an error (the tool is not set up here).
func hookFiles(e *agentsEnv, tool, acct string, all bool) (adapter.Adapter, []hookFile, error) {
	a, name, err := hookTool(e, tool)
	if err != nil {
		return a, nil, err
	}
	names := []string{account.Main}
	switch {
	case all:
		reg, _, _, err := e.registry()
		if err != nil {
			return a, nil, err
		}
		names = append(names, reg[tool]...)
	case acct != "":
		if err := e.checkAccount(a, acct); err != nil {
			return a, nil, err
		}
		names = []string{acct}
	}
	var out []hookFile
	for _, n := range names {
		dir := account.Path(a, e.dirs, n)
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			err := fmt.Errorf("%s account %s: %s is not a directory (log in first: cairn account login %s %s)", tool, n, dir, tool, n)
			if n == account.Main || len(names) == 1 {
				return a, nil, err
			}
			out = append(out, hookFile{Tool: tool, Account: []string{n}, Path: p, Target: p, bad: err.Error()})
			continue
		}
		target, perm, err := configTarget(p)
		if err != nil {
			if len(names) == 1 {
				return a, nil, err
			}
			out = append(out, hookFile{Tool: tool, Account: []string{n}, Path: p, Target: p,
				bad: err.Error() + " (fix or remove the link; cairn leaves this account alone)"})
			continue
		}
		// One file however it is reached: a directory link above it
		// (~/.claude into a dotfiles repository) is resolved for the
		// comparison only.
		same := resolveExisting(target)
		if i := slices.IndexFunc(out, func(f hookFile) bool { return f.same == same }); i >= 0 {
			out[i].Account = append(out[i].Account, n)
			continue
		}
		out = append(out, hookFile{Tool: tool, Account: []string{n}, Path: p, Target: target, perm: perm, same: same})
	}
	return a, out, nil
}

// hookSelf is the cairn path a hook runs: the cairn on PATH when it is
// this binary (a stable link, such as a package manager's bin link, that
// an upgrade moving the real file does not break), else the resolved
// binary.
func hookSelf() (string, error) {
	self, err := selfPath()
	if err != nil {
		return "", err
	}
	if p, err := exec.LookPath("cairn"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			if r, err := filepath.EvalSymlinks(abs); err == nil && r == self && plan.CheckSelfPath(abs) == nil {
				return abs, nil
			}
		}
	}
	return self, nil
}

// hookEvents are the claude events cairn hooks (the adapter's).
func hookEvents(a adapter.Adapter) []string { return slices.Sorted(maps.Keys(a.Hooks.Events)) }

// hookEdit is the change install (or uninstall) makes to f.
func hookEdit(a adapter.Adapter, f hookFile, self string, install bool) (fileEdit, error) {
	before, err := wsRoot.ReadFile(f.Target)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fileEdit{}, err
	}
	var after []byte
	switch {
	case !install && !exists:
		after = before
	case a.Capabilities.Hooks == "settings-file" && install:
		after, err = harness.ClaudeInstall(before, self, hookEvents(a))
	case a.Capabilities.Hooks == "settings-file":
		after, err = harness.ClaudeUninstall(before)
	case install:
		after, err = harness.CodexInstall(before, self)
	default:
		after, err = harness.CodexUninstall(before)
	}
	if err != nil {
		return fileEdit{}, fmt.Errorf("%s: %w; nothing was written", f.Target, err)
	}
	return fileEdit{path: f.Target, before: before, beforeExists: exists, after: after, afterExists: exists || install, perm: f.perm}, nil
}

// hookEditFile is one file of agent hooks install/uninstall --json.
type hookEditFile struct {
	Accounts []string `json:"accounts"`
	Path     string   `json:"path"`
	Target   string   `json:"target"`
	Changed  bool     `json:"changed"`
	Diff     string   `json:"diff,omitempty"`
	Skipped  string   `json:"skipped,omitempty"`
}

// hookEditResult is agent hooks install/uninstall --json: what changed
// (or, with --plan, would) and the history event that undoes it.
type hookEditResult struct {
	Tool  string         `json:"tool"`
	Plan  bool           `json:"plan"`
	Files []hookEditFile `json:"files"`
	Event string         `json:"event,omitempty"`
}

func newHooksEditCmd(install bool) *cobra.Command {
	var tool, acct string
	var all, plan, yes, asJSON bool
	verb, kind := "install", kindHooksInstall
	short := "Add cairn's hooks to a tool's settings (diff, confirm; undoable)"
	if !install {
		verb, kind = "uninstall", kindHooksUninstall
		short = "Remove exactly cairn's hooks from a tool's settings (undoable)"
	}
	cmd := &cobra.Command{
		Use:   verb + " --tool T [--account A|--all-accounts]",
		Short: short,
		Example: "  cairn agent hooks " + verb + " --tool claude\n" +
			"  cairn agent hooks " + verb + " --tool codex --all-accounts --plan",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if tool == "" {
				return errors.New("--tool is required: claude or codex")
			}
			if all && acct != "" {
				return errors.New("give --account or --all-accounts, not both")
			}
			if asJSON && !plan && !yes {
				return errors.New("--json does not ask: pass --yes, or --plan to only show the diff")
			}
			self := ""
			if install { // uninstall finds cairn's entries by their command, any path
				var err error
				if self, err = hookSelf(); err != nil {
					return err
				}
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			a, files, err := hookFiles(e, tool, acct, all)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			text := func(format string, args ...any) {
				if !asJSON {
					_, _ = fmt.Fprintf(out, format, args...)
				}
			}
			res := hookEditResult{Tool: tool, Plan: plan, Files: []hookEditFile{}}
			var edits []fileEdit
			for _, f := range files {
				rf := hookEditFile{Accounts: f.Account, Path: f.Path, Target: f.Target}
				if f.bad != "" {
					rf.Skipped = f.bad
					res.Files = append(res.Files, rf)
					text("%s@%s: skipped: %s\n", ui.SafeLine(tool), ui.SafeLine(f.Account[0]), ui.SafeLine(f.bad))
					continue
				}
				ed, err := hookEdit(a, f, self, install)
				if err != nil {
					return err
				}
				where := tool + "@" + strings.Join(f.Account, ",")
				if f.Target != f.Path {
					where += " (" + f.Path + " links to it)"
				}
				if ed.beforeExists == ed.afterExists && bytes.Equal(ed.before, ed.after) {
					res.Files = append(res.Files, rf)
					state := "already installed"
					if !install {
						state = "no cairn hooks"
					}
					text("%s: %s in %s\n", ui.SafeLine(where), state, ui.SafeLine(f.Target))
					continue
				}
				rf.Changed = true
				rf.Diff = ui.SafeText(history.RedactedDiff(history.FileChange{Path: ed.path, Before: ed.before, After: ed.after,
					BeforeExists: ed.beforeExists, AfterExists: ed.afterExists}, index.Redact))
				res.Files = append(res.Files, rf)
				text("%s:\n%s", ui.SafeLine(where), rf.Diff)
				edits = append(edits, ed)
			}
			if len(edits) == 0 || plan {
				if asJSON {
					return writeJSON(out, res)
				}
				return nil
			}
			if !yes {
				if !stdinTTY(cmd) {
					return errors.New("refusing without confirmation: standard input is not a terminal; pass --yes (or --plan to only show the diff)")
				}
				ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, "Write this?")
				if err != nil || !ok {
					if err == nil {
						_, _ = fmt.Fprintln(out, "nothing changed")
					}
					return err
				}
			}
			summary := fmt.Sprintf("agent hooks %s: %s", verb, tool)
			if all {
				summary += " (all accounts)"
			} else if acct != "" {
				summary += "@" + acct
			}
			lastEvent = ""
			if err := commitEdits(e.dirs, kind, summary, edits); err != nil {
				return err
			}
			if res.Event = lastEvent; asJSON {
				return writeJSON(out, res)
			}
			_, err = fmt.Fprintf(out, "%sed cairn's hooks in %d file(s); cairn undo %s reverts\n", verb, len(edits), lastEvent)
			return err
		},
	}
	f := cmd.Flags()
	f.StringVar(&tool, "tool", "", "claude or codex")
	f.StringVar(&acct, "account", "", "the account (default main, the tool's own directory)")
	f.BoolVar(&all, "all-accounts", false, "main and every account of the tool")
	f.BoolVar(&plan, "plan", false, "show the diff, write nothing")
	f.BoolVar(&yes, "yes", false, "write without asking")
	f.BoolVar(&asJSON, "json", false, "machine-readable output (needs --yes or --plan)")
	return cmd
}

// hookStatusRow is one line of agent hooks status.
type hookStatusRow struct {
	hookFile
	harness.Status
}

func newHooksStatusCmd() *cobra.Command {
	var tool string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status [--tool claude|codex] [--json]",
		Short: "Show cairn's hooks per tool@account: installed, outdated, broken",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rows, err := hookStatus(tool)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), rows)
			}
			for _, r := range rows {
				line := cell(r.Tool, 7) + " " + cell(strings.Join(r.Account, ","), 15) + " " + cell(r.State, 13) + " " + ui.SafeLine(r.Target)
				if r.Detail != "" {
					line += "  (" + ui.SafeLine(r.Detail) + ")"
				}
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), line)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&tool, "tool", "", "only this tool")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// hookStatus reads the hook state of every account of tool ("" each tool
// with hooks). It never writes.
func hookStatus(tool string) ([]hookStatusRow, error) {
	// A cairn path that does not resolve still compares: every hook of
	// another path reads outdated, which is what status should say.
	self, err := hookSelf()
	if err != nil {
		if self, err = exePath(); err != nil {
			return nil, err
		}
	}
	e, err := loadAgents()
	if err != nil {
		return nil, err
	}
	tools := []string{tool}
	if tool == "" {
		tools = nil
		for _, n := range slices.Sorted(maps.Keys(e.adapters)) {
			if _, _, err := hookTool(e, n); err == nil {
				tools = append(tools, n)
			}
		}
	}
	rows := []hookStatusRow{}
	for _, t := range tools {
		a, files, err := hookFiles(e, t, "", true)
		if err != nil {
			if tool == "" {
				continue // a tool not set up here
			}
			return nil, err
		}
		for _, f := range files {
			doc, err := wsRoot.ReadFile(f.Target)
			var st harness.Status
			switch {
			case f.bad != "":
				st = harness.Status{State: harness.StateBroken, Detail: f.bad}
			case errors.Is(err, fs.ErrNotExist):
				st = harness.Status{State: harness.StateNone}
			case err != nil:
				st = harness.Status{State: harness.StateBroken, Detail: err.Error()}
			case a.Capabilities.Hooks == "settings-file":
				st = harness.ClaudeStatus(doc, self, hookEvents(a))
			default:
				st = harness.CodexStatus(doc, self)
			}
			rows = append(rows, hookStatusRow{f, st})
		}
	}
	return rows, nil
}

// hooksHistory lets undo and restore of agent hooks events write the
// tools' settings files, and nothing else: the roots are each tool's
// account directories (and the directories their settings link into),
// the guard admits only settings.json and config.toml. Undoing an install
// whose file changed since removes cairn's entries from the file as it is
// now.
func hooksHistory(h *history.Store, d xdg.Dirs) {
	h.KindRoots["agents.hooks."] = func() ([]string, error) { return hookRoots(d) }
	h.KindGuards["agents.hooks."] = func() func(string) error {
		return func(p string) error {
			if b := filepath.Base(p); b == "settings.json" || b == "config.toml" {
				return nil
			}
			return fmt.Errorf("%s: agent hooks write only a tool's settings.json or config.toml", p)
		}
	}
	if h.UndoHooks == nil {
		h.UndoHooks = map[string]history.UndoHook{}
	}
	h.UndoHooks[kindHooksInstall] = func(e history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		var plan history.UndoPlan
		for _, c := range e.Files {
			now, exists, err := cur(c.Path)
			if err != nil {
				return plan, err
			}
			if exists == c.AfterExists && bytes.Equal(now, c.After) {
				plan.Files = append(plan.Files, history.FileChange{Path: c.Path, Before: now, After: c.Before, BeforeExists: exists, AfterExists: c.BeforeExists})
				continue
			}
			if !exists {
				continue // gone: nothing of cairn's left in it
			}
			var back []byte
			if filepath.Base(c.Path) == "settings.json" {
				back, err = harness.ClaudeUninstall(now)
			} else {
				back, err = harness.CodexUninstall(now)
			}
			if err != nil {
				plan.Conflicts = append(plan.Conflicts, c.Path+" ("+err.Error()+")")
				continue
			}
			if !bytes.Equal(back, now) {
				plan.Files = append(plan.Files, history.FileChange{Path: c.Path, Before: now, After: back, BeforeExists: true, AfterExists: true})
			}
		}
		return plan, nil
	}
}

// hookRoots are the directories agent hooks may write: every hook tool's
// account directories and the directories their settings files link into.
func hookRoots(d xdg.Dirs) ([]string, error) {
	as, _, err := adapter.Load(wsRoot, d)
	if err != nil {
		return nil, err
	}
	e := &agentsEnv{dirs: d, store: agentStore(d), adapters: map[string]adapter.Adapter{}}
	for _, a := range as {
		e.adapters[a.Name] = a
	}
	var roots []string
	for _, a := range as {
		if _, _, err := hookTool(e, a.Name); err != nil {
			continue
		}
		roots = append(roots, account.Path(a, d, account.Main)) // main, whatever the accounts
		_, files, _ := hookFiles(e, a.Name, "", true)
		for _, f := range files {
			if f.bad == "" {
				roots = append(roots, filepath.Dir(f.Path), filepath.Dir(f.Target))
			}
		}
	}
	slices.Sort(roots)
	return slices.Compact(roots), nil
}

// hookFindings are the doctor's hook findings: a warning only for cairn's
// installed hooks that are broken (spec §8.2), none when nothing is
// installed.
func hookFindings() []agentsdoctor.Finding {
	rows, err := hookStatus("")
	if err != nil {
		return nil
	}
	var out []agentsdoctor.Finding
	for _, r := range rows {
		if r.Hooked && r.State == harness.StateBroken {
			out = append(out, agentsdoctor.Finding{Tool: "hooks", Check: r.Tool, Level: agentsdoctor.LevelWarn,
				Detail: ui.SafeLine(r.Tool + "@" + strings.Join(r.Account, ",") + ": " + r.Target + ": " + r.Detail)})
		}
	}
	return out
}
