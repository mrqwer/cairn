package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// kindInit is the history kind of the cairn.toml cairn init writes.
const kindInit = "settings.init"

// initPinShown is how many repositories init offers to pin (spec v3 §9.3).
const initPinShown = 8

// modulesGuide is where the modules are explained (linked from the
// cairn.toml init writes).
const modulesGuide = "https://github.com/mrqwer/cairn/blob/main/docs/guide/modules.md"

// initTTY reports whether cairn init may ask (stdin is a terminal; a seam).
var initTTY = func(*cobra.Command) bool { return isTerminal(os.Stdin) }

// setUpAlready names what makes this home set up (init then changes
// nothing): cairn.toml in any form, a project file, a config dir it
// cannot read, or cairn state from before this home's first run of this
// version (the upgrade stamp says v2, or would: history, accounts), a
// damaged stamp kept aside, or cairn's user units; "" for none.
func setUpAlready(dirs xdg.Dirs) string {
	user := config.UserFile(dirs)
	if _, err := os.Lstat(user); !errors.Is(err, fs.ErrNotExist) {
		return user + " exists"
	}
	if baseline(dirs) == modules.BaselineV2 || len(damagedStamps(dirs)) > 0 {
		return "cairn was used on this home before"
	}
	if units, _ := filepath.Glob(filepath.Join(host.UserUnitDir(dirs), "cairn-*")); len(units) > 0 {
		return "cairn's services are installed"
	}
	pdir := filepath.Join(dirs.Config, "projects")
	es, err := os.ReadDir(pdir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return pdir + " cannot be read"
	}
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".toml") {
			return pdir + " has project files"
		}
	}
	return ""
}

// initAnswers are cairn init's four answers.
type initAnswers struct {
	pin    []view.HomeProject
	socket string // "cairn", "default", or "" (not chosen: not written)
	hooks  bool
	url    string
}

// initTOML renders the commented cairn.toml of a (≤ 30 lines, spec v3
// §9.3).
func initTOML(a initAnswers) string {
	var b strings.Builder
	b.WriteString("# cairn configuration, written by `cairn init`.\n")
	b.WriteString("# Change a value: cairn settings <key> <value> · every key: cairn settings\n\n")
	b.WriteString("[tmux]\n# Outside tmux, sessions go to: \"cairn\" (tmux -L cairn) or \"default\" (yours);\n")
	if a.socket == "" {
		b.WriteString("# unset, cairn keeps the server this home uses now.\n# socket = \"cairn\"\n")
	} else {
		b.WriteString("socket = " + strconv.Quote(a.socket) + "\n")
	}
	b.WriteString("\n[notify]\n# Phone push: an ntfy topic URL or a webhook (labels only); empty sends none.\n")
	b.WriteString("url = " + strconv.Quote(a.url) + "\n")
	b.WriteString("\n# Optional modules, off until turned on. Guide:\n# " + modulesGuide + "\n")
	b.WriteString("# [modules]\n")
	for _, m := range []struct{ name, what string }{
		{"servers", "machines: status and allowlisted actions over SSH"},
		{"notes", "a markdown note per project, shown in its preview"},
		{"host", "Linux laptop: sleep, hibernation, disk, backups"},
		{"hub", "config hub: share skills and settings between tools"},
		{"knowledge", "notes anchored to code, with an MCP server"},
		{"nvim", "the editor plugin"},
	} {
		fmt.Fprintf(&b, "# %-9s = true  # %s\n", m.name, m.what)
	}
	return b.String()
}

// subRun runs cairn args in this process (a fresh command tree) with the
// streams given, after printing the command: init's actions are the
// commands a person could type.
func subRun(cmd *cobra.Command, in io.Reader, args ...string) error {
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintln(out, "→ "+view.Action{Argv: args}.Command())
	root := NewRootCmd()
	root.SetArgs(args)
	root.SetIn(in)
	root.SetOut(out)
	root.SetErr(cmd.ErrOrStderr())
	return root.ExecuteContext(ctxOf(cmd))
}

// newSetupCmd is the top-level cairn init (spec v3 §9.3): four questions,
// Enter takes the default, --yes takes every default. It never touches a
// home that is set up already (setUpAlready). The old "cairn init --host"
// still runs cairn system init --host.
func newSetupCmd() *cobra.Command {
	var yes, hostFlag bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up cairn in four questions (Enter takes the default)",
		Example: "  cairn init\n" +
			"  cairn init --yes   # every default, no questions",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if hostFlag {
				return runHostInit(cmd)
			}
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			if why := setUpAlready(dirs); why != "" {
				return fmt.Errorf("already set up here (%s); init changes nothing. Change a setting: cairn settings <key> <value>", ui.SafeLine(why))
			}
			if !yes && !initTTY(cmd) {
				return errors.New("standard input is not a terminal: pass --yes to take every default")
			}
			out := cmd.OutOrStdout()
			in := bufio.NewReader(cmd.InOrStdin())
			line := func(prompt string) (string, error) {
				if yes { // shown with the default taken
					_, _ = fmt.Fprintln(out, prompt)
					return "", nil
				}
				s, err := askLine(ctxOf(cmd), in, out, prompt)
				return strings.TrimSpace(s), err
			}
			a, err := initAsk(cmd, dirs, line)
			if err != nil {
				return err
			}
			// cairn.toml first: a pin that fails then leaves a home that is set
			// up, not half of one.
			body := []byte(initTOML(a))
			if cfg, _, err := config.LoadWithUser(fsx.Root{Dir: "/"}, dirs, os.Getenv, body); err != nil {
				return err
			} else if errs := cfg.Validate(); len(errs) > 0 {
				return fmt.Errorf("the cairn.toml init would write is not valid: %v", errs[0])
			}
			if err := os.MkdirAll(dirs.Config, 0o700); err != nil {
				return err
			}
			lastEvent = ""
			if err := commitEdits(dirs, kindInit, "init: wrote cairn.toml", []fileEdit{{path: config.UserFile(dirs),
				after: body, afterExists: true, perm: 0o600}}); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "wrote %s (%d lines); cairn undo %s removes it\n", config.UserFile(dirs), strings.Count(string(body), "\n"), lastEvent)
			for _, p := range a.pin {
				if err := subRun(cmd, in, view.PromoteAction(p.Root).Argv...); err != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "  not pinned: %v\n", err)
				}
			}
			if a.hooks {
				if err := subRun(cmd, in, "agent", "hooks", "install", "--tool", "claude"); err != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "  hooks not installed: %v\n", err)
				}
			}
			_, err = fmt.Fprintln(out, "Ready: `cairn` home · `cairn web` browser · `:` everything else.")
			return err
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "take every default without asking")
	cmd.Flags().BoolVar(&hostFlag, "host", false, "write detected host values (now: cairn system init --host)")
	_ = cmd.Flags().MarkHidden("host")
	return cmd
}

// initAsk asks init's questions through line (which returns "" for a
// default) and returns the answers.
func initAsk(cmd *cobra.Command, dirs xdg.Dirs, line func(string) (string, error)) (initAnswers, error) {
	out := cmd.OutOrStdout()
	var a initAnswers
	n := 0
	num := func() string { n++; return strconv.Itoa(n) + ". " }
	// Repositories with conversations, imported first on a first run.
	repos := initRepos(cmd)
	if len(repos) > 0 {
		_, _ = fmt.Fprintln(out, num()+"Pin these repos as projects? (a tmux window each; the most recent first)")
		for i, p := range repos {
			_, _ = fmt.Fprintf(out, "   %d  %s  %s  %s\n", i+1, ui.SafeLine(filepath.Base(p.Root)),
				ui.Plural(len(p.Convs), "conversation", "conversations"), ui.SafeLine(p.Root))
		}
		for {
			s, err := line("   numbers to pin (e.g. 1 3), a = all, Enter = none: ")
			if err != nil {
				return a, err
			}
			pin, ok := pickRepos(s, repos)
			if ok {
				a.pin = pin
				break
			}
			_, _ = fmt.Fprintln(out, "   type numbers from the list, a, or nothing")
		}
	}
	// The tmux server outside tmux: written only when chosen; Enter keeps
	// the one this home uses now (the first-run rule).
	now := "your default server"
	if outsideTmuxSocket() == cairnSocket {
		now = "the separate `cairn` socket"
	}
	q := num()
	for {
		s, err := line(q + "tmux outside tmux: your default server or a separate `cairn` socket? [own/separate] (Enter = keep " + now + "): ")
		if err != nil {
			return a, err
		}
		switch strings.ToLower(s) {
		case "":
		case "own", "o":
			a.socket = stampSocketDefault
		case "separate", "s":
			a.socket = cairnSocket
		default:
			_, _ = fmt.Fprintln(out, "   own, separate, or Enter")
			continue
		}
		break
	}
	// Hooks for agents started by hand (only when claude is set up).
	if fi, err := os.Stat(filepath.Join(dirs.Home, ".claude")); err == nil && fi.IsDir() {
		s, err := line(num() + "Exact live state for agents you start by hand (adds a hook to ~/.claude/settings.json, diff shown)? [y/N] ")
		if err != nil {
			return a, err
		}
		a.hooks = strings.EqualFold(s, "y") || strings.EqualFold(s, "yes")
	}
	// Phone push: asked again until it is a URL notify.url takes.
	q = num()
	for {
		s, err := line(q + "Phone notifications URL (ntfy topic or webhook), empty to skip: ")
		if err != nil {
			return a, err
		}
		if msg := badPushURL(s); msg != "" {
			_, _ = fmt.Fprintln(out, "   "+msg)
			continue
		}
		a.url = s
		return a, nil
	}
}

// badPushURL is why notify.url cannot be u ("" when it can, or u is "").
func badPushURL(u string) string {
	c, err := config.Defaults()
	if err != nil || u == "" {
		return ""
	}
	c.Notify.URL = u
	for _, e := range c.Validate() {
		if e.Key == "notify.url" {
			return ui.SafeLine(e.Msg)
		}
	}
	return ""
}

// initRepos are the repositories init offers to pin: the implicit projects
// of the recorded conversations (imported now when none is recorded).
func initRepos(cmd *cobra.Command) []view.HomeProject {
	if e, err := loadAgents(); err == nil {
		if all, err := e.store.List(conv.Filter{Archived: true}); err == nil && len(all) == 0 {
			if rep, err := autoImport(ctxOf(cmd), nil); err == nil {
				autoImported(cmd.OutOrStdout(), rep)
			}
		}
	}
	e, err := baseEnv()
	if err != nil {
		return nil
	}
	ws, err := loadWorkspace()
	if err != nil {
		return nil
	}
	ps, err := view.ImplicitRepos(e, ws)
	if err != nil {
		return nil
	}
	return ps[:min(len(ps), initPinShown)]
}

// pickRepos parses init's pin answer: numbers from the list, "a" for all,
// "" for none; ok is false for anything else.
func pickRepos(s string, repos []view.HomeProject) ([]view.HomeProject, bool) {
	if strings.EqualFold(s, "a") || strings.EqualFold(s, "all") {
		return repos, true
	}
	var out []view.HomeProject
	seen := map[int]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' }) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 || n > len(repos) {
			return nil, false
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, repos[n-1])
		}
	}
	return out, true
}
