package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/agents"
	"github.com/mrqwer/cairn/v4/internal/agents/account"
	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	agentsdoctor "github.com/mrqwer/cairn/v4/internal/agents/doctor"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// registry reads the account registry and its bytes (for a recorded edit).
func (e *agentsEnv) registry() (account.Registry, []byte, bool, error) {
	b, err := wsRoot.ReadFile(account.RegistryPath(e.dirs))
	if errors.Is(err, fs.ErrNotExist) {
		return account.Registry{}, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	r, err := account.DecodeRegistry(b)
	if err != nil {
		return nil, nil, false, fmt.Errorf("%s: %w", account.RegistryPath(e.dirs), err)
	}
	return r, b, true, nil
}

// accountTool is the adapter of tool, which must have accounts.
func (e *agentsEnv) accountTool(tool string) (adapter.Adapter, error) {
	a, ok := e.adapter(tool)
	if !ok {
		return a, fmt.Errorf("unknown tool %q", tool)
	}
	if !a.HasAccounts() {
		return a, fmt.Errorf("%s has no accounts (its adapter declares no [account])", tool)
	}
	return a, nil
}

// checkAccount reports an unknown account of a (main always exists).
func (e *agentsEnv) checkAccount(a adapter.Adapter, name string) error {
	if name == "" || name == account.Main {
		return nil
	}
	if !a.HasAccounts() {
		return fmt.Errorf("%s has no accounts (its adapter declares no [account]); only main", a.Name)
	}
	r, _, _, err := e.registry()
	if err != nil {
		return err
	}
	if !r.Has(a.Name, name) {
		return fmt.Errorf("unknown account %q of %s (see: cairn account ls; add it: cairn account add %s %s)", ui.SafeLine(name), a.Name, a.Name, ui.SafeLine(name))
	}
	return nil
}

// launchAccount is the account a new conversation of a in project p runs
// on: flag, else the project's [agents.account], else the global one,
// else main. An unknown account is an error; a cairn.toml that cannot be
// read is said on warn. "" is main.
func (e *agentsEnv) launchAccount(a adapter.Adapter, p workspace.Project, flag string, warn io.Writer) (string, error) {
	name := flag
	if name == "" {
		name = p.Agents.Account[a.Name]
	}
	if name == "" && a.HasAccounts() {
		cfg, _, err := loadConfig()
		if err != nil {
			_, _ = fmt.Fprintf(warn, "note: %v; its [agents.account] is not applied (account main)\n", err)
		} else {
			name = cfg.Agents.Account[a.Name]
		}
	}
	if err := e.checkAccount(a, name); err != nil {
		return "", err
	}
	if name == account.Main {
		name = ""
	}
	return name, nil
}

// paneAccount is the pane wrapper's Account: the conversation's recorded
// account must exist; its links are refreshed and its variable returned.
func (e *agentsEnv) paneAccount(a adapter.Adapter, c conv.Conversation) ([]string, error) {
	if c.Account == "" || c.Account == account.Main {
		return nil, nil
	}
	if err := e.checkAccount(a, c.Account); err != nil {
		return nil, err
	}
	if err := account.Refresh(a, e.dirs.Home, account.Dir(e.dirs, a.Name, c.Account)); err != nil {
		return nil, fmt.Errorf("account %s: %w", c.Account, err)
	}
	return account.Env(a, e.dirs, c.Account), nil
}

// accountOf is c's account name for display ("main" for "").
func accountOf(c conv.Conversation) string {
	if c.Account == "" {
		return account.Main
	}
	return c.Account
}

// runLogin runs the tool's login on account name in this terminal.
func runLogin(cmd *cobra.Command, e *agentsEnv, a adapter.Adapter, name string) error {
	argv := a.Account.Login
	c := exec.CommandContext(ctxOf(cmd), argv[0], argv[1:]...) //nolint:gosec // argv comes from the user's adapter
	// The account variable is never inherited: main runs without it.
	var env []string
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != a.Account.Env {
			env = append(env, kv)
		}
	}
	c.Env = append(env, account.Env(a, e.dirs, name)...)
	c.Stdin, c.Stdout, c.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	if err := c.Run(); err != nil {
		return fmt.Errorf("%s: %w", strings.Join(argv, " "), err)
	}
	return nil
}

func newAccountsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "accounts",
		Short: "Accounts per AI tool: add, list, log in, set the default, remove",
	}
	cmd.AddCommand(newAccountsAddCmd(), newAccountsLsCmd(), newAccountsLoginCmd(), newAccountsRmCmd(), newAccountsDefaultCmd(), newAccountsUsageCmd())
	return cmd
}

func newAccountsDefaultCmd() *cobra.Command {
	var project string
	var revs []string
	cmd := &cobra.Command{
		Use:   "default <tool> <name|main> [--project p]",
		Short: "Set the account a tool launches on, in a project or (without --project) everywhere (undoable)",
		Example: "  cairn account default claude work --project api\n" +
			"  cairn account default codex main",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			a, err := e.accountTool(args[0])
			if err != nil {
				return err
			}
			name := args[1]
			if err := e.checkAccount(a, name); err != nil {
				return err
			}
			unlock, err := lockApply(cmd)
			if err != nil {
				return err
			}
			defer unlock()
			var f fileEdit
			summary := fmt.Sprintf("default account of %s: %s", a.Name, name)
			if cmd.Flags().Changed("project") {
				ws, err := loadWorkspace()
				if err != nil {
					return err
				}
				p, err := ws.RequireProject(project)
				if err != nil {
					return err
				}
				if err := checkProjectRev(p.ID, revs); err != nil {
					return err
				}
				var warn string
				f, warn, err = projectEdit(e.dirs, p.ID, func(raw *workspace.Project, before []byte) func(workspace.Project) ([]byte, bool) {
					if raw.Agents.Account == nil {
						raw.Agents.Account = map[string]string{}
					}
					raw.Agents.Account[a.Name] = name
					return func(want workspace.Project) ([]byte, bool) {
						return accept(setTableKeyText(string(before), "agents.account", a.Name, name), want)
					}
				})
				if err != nil {
					return err
				}
				if warn != "" {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
				}
				summary += " in project " + p.ID
			} else if err := checkFileRev(filepath.Join(e.dirs.Config, "cairn.toml"), "cairn.toml", revs); err != nil {
				return err
			} else if f, err = configAccountEdit(filepath.Join(e.dirs.Config, "cairn.toml"), a.Name, name); err != nil {
				return err
			}
			if err := commitEdits(e.dirs, "accounts.default", summary, []fileEdit{f}); err != nil {
				return err
			}
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), summary)
			return nil
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "set it in this project's file (default: cairn.toml, every project)")
	addExpectRev(cmd, &revs) // of the file it writes: the project's, else cairn.toml
	return cmd
}

// configAccountEdit sets [agents.account] tool = name in the user's
// cairn.toml (created when missing), keeping every other line.
func configAccountEdit(path, tool, name string) (fileEdit, error) {
	path, perm, err := configTarget(path)
	if err != nil {
		return fileEdit{}, err
	}
	before, err := wsRoot.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fileEdit{}, err
	}
	after := setTableKeyText(string(before), "agents.account", tool, name)
	var got struct {
		Agents struct {
			Account map[string]string `toml:"account"`
		} `toml:"agents"`
	}
	if err := toml.Unmarshal([]byte(after), &got); err != nil || got.Agents.Account[tool] != name {
		return fileEdit{}, fmt.Errorf("%s: cannot set [agents.account] %s in place (is it written another way?); edit it by hand", path, tool)
	}
	return fileEdit{path: path, before: before, beforeExists: existed, after: []byte(after), afterExists: true, perm: perm}, nil
}

func newAccountsAddCmd() *cobra.Command {
	var noLogin bool
	cmd := &cobra.Command{
		Use:   "add <tool> <name> [--no-login]",
		Short: "Add an account: its directory and links, then the tool's login in this terminal",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			a, err := e.accountTool(args[0])
			if err != nil {
				return err
			}
			name := args[1]
			if !account.ValidName(name) || name == account.Main || name == account.Auto {
				return fmt.Errorf("account name %q must match [a-z0-9-]+ and be neither main nor auto", ui.SafeLine(name))
			}
			r, before, existed, err := e.registry()
			if err != nil {
				return err
			}
			if r.Has(a.Name, name) {
				return fmt.Errorf("%s already has an account %s (log in again: cairn account login %s %s)", a.Name, name, a.Name, name)
			}
			dir := account.Dir(e.dirs, a.Name, name)
			if fi, err := os.Lstat(dir); err == nil && fi.IsDir() {
				in := "no"
				if account.LoggedIn(a, dir) {
					in = "yes"
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "reusing the existing directory %s (logged in: %s)\n", dir, in)
			}
			if err := account.Refresh(a, e.dirs.Home, dir); err != nil {
				return err
			}
			if err := account.Seed(a, e.dirs.Home, dir); err != nil {
				return fmt.Errorf("copy %s: %w", a.Account.Copy.From, err)
			}
			edit := fileEdit{path: account.RegistryPath(e.dirs), before: before, beforeExists: existed,
				after: r.Add(a.Name, name).Encode(), afterExists: true, perm: 0o600}
			if err := commitEdits(e.dirs, "accounts.add", fmt.Sprintf("add account %s of %s", name, a.Name), []fileEdit{edit}); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "added account %s of %s in %s\n", name, a.Name, dir)
			if noLogin {
				_, _ = fmt.Fprintf(out, "log in later: cairn account login %s %s\n", a.Name, name)
				return nil
			}
			return runLogin(cmd, e, a, name)
		},
	}
	cmd.Flags().BoolVar(&noLogin, "no-login", false, "do not run the tool's login now")
	return cmd
}

func newAccountsLoginCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "login <tool> <name>",
		Short: "Run the tool's login on an account again (an expired token)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			a, err := e.accountTool(args[0])
			if err != nil {
				return err
			}
			if err := e.checkAccount(a, args[1]); err != nil {
				return err
			}
			if args[1] != account.Main {
				if err := account.Refresh(a, e.dirs.Home, account.Dir(e.dirs, a.Name, args[1])); err != nil {
					return err
				}
			}
			if noTerminal() {
				// A cairn web job: the login (a terminal UI, a browser
				// sign-in) runs in a new window of the owner's tmux.
				self, err := selfPath()
				if err != nil {
					return err
				}
				ok, err := handoffWindow(cmd, socketName(cmd), "login "+args[1], e.dirs.Home, nil, []string{self, "account", "login", args[0], args[1]})
				if err != nil || ok {
					return err
				}
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "the login needs a terminal and no tmux client is attached; run: cairn account login %s %s\n", args[0], args[1])
				return &ExitError{Code: 1}
			}
			return runLogin(cmd, e, a, args[1])
		},
	}
}

// runningOn counts the conversations of tool whose tool runs (their lock
// looks held), by account.
func (e *agentsEnv) runningOn(tool string) (map[string]int, error) {
	cs, err := e.store.List(conv.Filter{Tool: tool, Archived: true})
	if err != nil {
		return nil, err
	}
	n := map[string]int{}
	for _, c := range cs {
		if e.store.LockLive(c.Tool, "cairn-"+c.ID) || (c.NativeID != "" && e.store.LockLive(c.Tool, c.NativeID)) {
			n[accountOf(c)]++
		}
	}
	return n, nil
}

// accountJSON is one account in cairn account ls --json.
type accountJSON struct {
	Tool     string `json:"tool"`
	Name     string `json:"name"`
	LoggedIn bool   `json:"logged_in"`
	Running  int    `json:"running"`
	Dir      string `json:"dir"`
	// Default: cairn.toml's [agents.account] names it (main when it names
	// none); Projects: the projects launching on it unless told otherwise.
	Default  bool     `json:"default"`
	Projects []string `json:"projects"`
}

// accountDefaults is the account each tool launches on: in cairn.toml, and
// per project (its own [agents.account], else cairn.toml's, else main).
func accountDefaults(tool string) (global string, byProject map[string]string) {
	global = account.Main
	if cfg, _, err := loadConfig(); err == nil && cfg.Agents.Account[tool] != "" {
		global = cfg.Agents.Account[tool]
	}
	byProject = map[string]string{}
	if ws, err := loadWorkspace(); err == nil {
		for _, p := range ws.Projects {
			byProject[p.ID] = global
			if n := p.Agents.Account[tool]; n != "" {
				byProject[p.ID] = n
			}
		}
	}
	return global, byProject
}

func newAccountsLsCmd() *cobra.Command {
	var tool string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls [--tool T]",
		Short: "List accounts: logged in, conversations running on each, directory (links are refreshed)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			r, _, _, err := e.registry()
			if err != nil {
				return err
			}
			var tools []string
			for n, a := range e.adapters {
				if a.HasAccounts() && (tool == "" || n == tool) {
					tools = append(tools, n)
				}
			}
			if tool != "" && len(tools) == 0 {
				if _, err := e.accountTool(tool); err != nil {
					return err
				}
			}
			sort.Strings(tools)
			rows := []accountJSON{}
			for _, t := range tools {
				a := e.adapters[t]
				running, err := e.runningOn(t)
				if err != nil {
					return err
				}
				global, byProject := accountDefaults(t)
				for _, name := range append([]string{account.Main}, r[t]...) {
					dir := account.Path(a, e.dirs, name)
					if name != account.Main {
						if err := account.Refresh(a, e.dirs.Home, dir); err != nil {
							_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: account %s of %s: %v\n", name, t, err)
						}
					}
					row := accountJSON{Tool: t, Name: name, LoggedIn: account.LoggedIn(a, dir), Running: running[name], Dir: dir,
						Default: global == name, Projects: []string{}}
					for p, n := range byProject {
						if n == name {
							row.Projects = append(row.Projects, p)
						}
					}
					sort.Strings(row.Projects)
					rows = append(rows, row)
				}
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, rows)
			}
			st, styled := styleFor(out)
			head := fmt.Sprintf("%s %s %s %s %s", ui.Pad("TOOL", 8), ui.Pad("NAME", 16), ui.Pad("LOGGED-IN", 9), ui.Pad("RUNNING", 7), "DIR")
			if styled {
				head = st.Dim(head)
			}
			_, _ = fmt.Fprintln(out, head)
			for _, row := range rows {
				in := "no"
				if row.LoggedIn {
					in = "yes"
				}
				_, _ = fmt.Fprintf(out, "%s %s %s %s %s\n", ui.Pad(row.Tool, 8), ui.Pad(row.Name, 16), ui.Pad(in, 9),
					ui.Pad(fmt.Sprint(row.Running), 7), ui.SafeLine(row.Dir))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&tool, "tool", "", "only this tool")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output (with the projects launching on each account)")
	return cmd
}

func newAccountsRmCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "rm <tool> <name> [--force]",
		Short: "Remove an account (undoable, except its login files); shared history and settings stay",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			a, err := e.accountTool(args[0])
			if err != nil {
				return err
			}
			name := args[1]
			if name == account.Main {
				return errors.New("main is the tool's own directory and cannot be removed")
			}
			r, before, existed, err := e.registry()
			if err != nil {
				return err
			}
			if !r.Has(a.Name, name) {
				return fmt.Errorf("unknown account %q of %s (see: cairn account ls)", ui.SafeLine(name), a.Name)
			}
			running, err := e.runningOn(a.Name)
			if err != nil {
				return err
			}
			if n := running[name]; n > 0 {
				return fmt.Errorf("%d conversation(s) are running on account %s of %s; stop them or switch them first (cairn agent switch <conv> --account <other>)", n, name, a.Name)
			}
			dir := account.Dir(e.dirs, a.Name, name)
			out := cmd.OutOrStdout()
			if !force {
				if !interactive(cmd.InOrStdin()) {
					return errors.New("removing an account needs confirmation: re-run with --force")
				}
				_, _ = fmt.Fprintf(out, "removes %s; its links are unlinked (history and settings stay), its login files deleted.\n"+
					"not undoable: its login files are deleted (cairn undo brings the account back logged out)\n", dir)
				ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, "Remove account "+name+" of "+a.Name+"?")
				if err != nil {
					return err
				}
				if !ok {
					_, _ = fmt.Fprintln(out, "nothing removed")
					return nil
				}
			}
			// The directory first: when it cannot go (it holds entries that
			// are not shared), the account stays listed.
			if err := account.Remove(a, e.dirs, dir); err != nil {
				return err
			}
			edit := fileEdit{path: account.RegistryPath(e.dirs), before: before, beforeExists: existed,
				after: r.Remove(a.Name, name).Encode(), afterExists: true, perm: 0o600}
			if err := commitEdits(e.dirs, "accounts.rm", fmt.Sprintf("remove account %s of %s", name, a.Name), []fileEdit{edit}); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "removed account %s of %s (cairn undo brings it back, logged out)\n", name, a.Name)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "do not ask")
	return cmd
}

// switchWait bounds how long agents switch waits for the pane to stop the
// tool and record the new account.
var switchWait = 30 * time.Second

func newAgentsSwitchCmd() *cobra.Command {
	var acct string
	var revs []string
	var refresh, onLimit bool
	cmd := &cobra.Command{
		Use:   "switch <id|name> --account NAME|auto",
		Short: "Move a conversation to another account and continue it in its pane",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			if acct == "" {
				return errors.New("--account is required (see: cairn account ls)")
			}
			if err := checkRefreshFlag(acct, refresh); err != nil {
				return err
			}
			if onLimit {
				if acct != account.Auto {
					return errors.New("--on-limit goes with --account auto")
				}
				return switchOnLimit(cmd, e, args[0])
			}
			if acct == account.Auto {
				// Chosen before the edit lock: a refresh may take seconds.
				c, err := e.resolve(args[0])
				if err != nil {
					return err
				}
				a, err := e.accountTool(c.Tool)
				if err != nil {
					return err
				}
				best, err := e.autoAccount(cmd, a, refresh)
				if err != nil {
					return err
				}
				acct = best.Name
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), autoNote(best))
			}
			// The edit lock covers the check and the change or the
			// request to the pane, not the wait for the pane.
			cs, release, err := e.lockResolve(args, revs)
			if err != nil {
				return err
			}
			defer release()
			c := cs[0]
			a, err := e.accountTool(c.Tool)
			if err != nil {
				return err
			}
			if err := e.checkAccount(a, acct); err != nil {
				return err
			}
			want := acct
			if want == account.Main {
				want = ""
			}
			out := cmd.OutOrStdout()
			if c.Account == want {
				_, _ = fmt.Fprintf(out, "%s is already on account %s\n", convTitle(c), acct)
				return nil
			}
			rel, err := agents.AcquireConvLocks(e.store, c)
			if err == nil {
				_, err = e.store.Update(c.ID, func(r *conv.Conversation) error { r.Account = want; return nil })
				rel()
				if err != nil {
					return err
				}
				_, _ = fmt.Fprintf(out, "%s is now on account %s of %s; it is not running (cairn agent open %s)\n",
					convTitle(c), acct, a.Name, c.ID)
				return nil
			}
			var el conv.ErrLocked
			if !errors.As(err, &el) {
				return fmt.Errorf("%s: cannot take the conversation lock: %w", convTitle(c), err)
			}
			if c.NativeID == "" {
				// A relaunch could only start a new conversation.
				return fmt.Errorf("%s runs, but its %s id is not known yet, so it cannot be resumed on another account; "+
					"wait until it is found (or run cairn agent import), then switch again", convTitle(c), a.Name)
			}
			if err := agents.RequestSwitch(e.store, c.ID, acct); err != nil {
				return err
			}
			release()
			_, _ = fmt.Fprintf(out, "stopping %s in its pane...\n", convTitle(c))
			for deadline := time.Now().Add(switchWait); ; {
				if u, ok, err := e.store.Get(c.ID); err == nil && ok && u.Account == want {
					_, _ = fmt.Fprintf(out, "%s is now on account %s of %s; its pane resumes it\n", convTitle(c), acct, a.Name)
					return nil
				}
				if time.Now().After(deadline) {
					if agents.CancelSwitch(e.store, c.ID) {
						return fmt.Errorf("%s runs, but its pane did not take the switch; exit the tool and run the switch again", convTitle(c))
					}
					return fmt.Errorf("the pane of %s took the switch but has not resumed it yet; see its pane", convTitle(c))
				}
				select {
				case <-ctxOf(cmd).Done():
					if !agents.CancelSwitch(e.store, c.ID) {
						_, _ = fmt.Fprintf(out, "\nthe pane already took the switch; it goes on there\n")
					}
					return &ExitError{Code: exitInterrupted}
				case <-time.After(100 * time.Millisecond):
				}
			}
		},
	}
	cmd.Flags().StringVar(&acct, "account", "", "the account to continue on (main: the tool's own; auto: the logged-in one with the most headroom)")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "with --account auto: ask every tool for its limits first (else the cache must be under 10 min old)")
	cmd.Flags().BoolVar(&onLimit, "on-limit", false, "run by the event hook (agents.auto_switch): switch only when the pane shows the tool's limit message, once per 5 h")
	_ = cmd.Flags().MarkHidden("on-limit")
	addExpectRev(cmd, &revs)
	return cmd
}

// accountDefaultFindings check every [agents.account] (cairn.toml and each
// project) against the tools and their accounts: an unknown one would stop
// the next launch.
func (e *agentsEnv) accountDefaultFindings() []agentsdoctor.Finding {
	var out []agentsdoctor.Finding
	check := func(where string, m map[string]string) {
		tools := make([]string, 0, len(m))
		for t := range m {
			tools = append(tools, t)
		}
		sort.Strings(tools)
		for _, t := range tools {
			n := m[t]
			a, ok := e.adapter(t)
			switch {
			case !ok:
				out = append(out, agentsdoctor.Finding{Tool: "accounts", Check: "default", Level: agentsdoctor.LevelWarn,
					Detail: fmt.Sprintf("%s: [agents.account] names unknown tool %q", where, ui.SafeLine(t))})
			case e.checkAccount(a, n) != nil:
				out = append(out, agentsdoctor.Finding{Tool: "accounts", Check: "default", Level: agentsdoctor.LevelWarn,
					Detail: fmt.Sprintf("%s: [agents.account] %s = %q is not an account of %s; launches there fail (cairn account ls)", where, t, ui.SafeLine(n), t)})
			}
		}
	}
	if cfg, _, err := loadConfig(); err == nil {
		check("cairn.toml", cfg.Agents.Account)
	}
	if ws, err := loadWorkspace(); err == nil {
		for _, p := range ws.Projects {
			check("project "+p.ID, p.Agents.Account)
		}
	}
	return out
}
