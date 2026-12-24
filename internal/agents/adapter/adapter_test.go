package adapter_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

func loadBuiltins(t *testing.T) map[string]adapter.Adapter {
	t.Helper()
	dir := t.TempDir()
	as, lerrs, err := adapter.Load(fsx.Root{Dir: dir}, xdg.Dirs{Config: "/cfg"})
	if err != nil || len(lerrs) != 0 {
		t.Fatalf("Load: %v %v", err, lerrs)
	}
	m := map[string]adapter.Adapter{}
	for _, a := range as {
		m[a.Name] = a
	}
	return m
}

func TestRenderClaudeStart(t *testing.T) {
	a := loadBuiltins(t)["claude"]
	args, unsupported := a.ProfileArgs(map[string]string{"model": "opus"})
	if len(unsupported) != 0 {
		t.Fatalf("unsupported: %v", unsupported)
	}
	got, err := a.Render("start", adapter.Vars{ID: "u-1", Name: "fix bug", ProfileArgs: args})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"claude", "--session-id", "u-1", "--name", "fix bug", "--model", "opus"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	got, _ = a.Render("start", adapter.Vars{ID: "u-1", Name: "n"})
	if len(got) != 5 {
		t.Fatalf("empty profile args must splice nothing: %q", got)
	}
}

func TestRenderPreservesSpacesAndQuotes(t *testing.T) {
	a := adapter.Adapter{Name: "x", Commands: map[string][]string{"start": {"x", "--name", "n={name}"}}}
	got, err := a.Render("start", adapter.Vars{Name: `a "b" c`})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2] != `n=a "b" c` {
		t.Fatalf("got %q", got)
	}
	// substituted text is not rescanned
	got, _ = a.Render("start", adapter.Vars{Name: "{id}"})
	if got[2] != "n={id}" {
		t.Fatalf("rescanned: %q", got)
	}
}

func TestRenderEscapedBraces(t *testing.T) {
	a := okAdapter()
	a.Commands["start"] = []string{"x", `--json={{"a":1}}`, "{{id}}", "{{{name}}}", "{{profile_args...}}", "{profile_args...}"}
	a.ProfileFlags = map[string][]string{"model": {"--model={{mode}}:{value}"}}
	a.AddDir = []string{"--dir={{root}}:{dir}"}
	if errs := a.Validate(); len(errs) != 0 {
		t.Fatalf("Validate: %v", errs)
	}

	args, unsupported := a.ProfileArgs(map[string]string{"model": "{{literal}}"})
	if len(unsupported) != 0 {
		t.Fatalf("unsupported: %v", unsupported)
	}
	args = append(args, a.DirArgs([]string{"/work"})...)
	got, err := a.Render("start", adapter.Vars{Name: "sample", ProfileArgs: args})
	want := []string{"x", `--json={"a":1}`, "{id}", "{sample}", "{profile_args...}", "--model={mode}:{{literal}}", "--dir={root}:/work"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Render: got %q, %v; want %q", got, err, want)
	}
}

func TestEscapedDirDoesNotMeetPlaceholderRequirement(t *testing.T) {
	a := okAdapter()
	a.AddDir = []string{"--dir={{dir}}"}
	errs := a.Validate()
	if len(errs) != 1 || errs[0].Error() != "add_dir: must contain {dir}" {
		t.Fatalf("Validate: %v", errs)
	}
}

func TestProfileArgsReportsUnsupported(t *testing.T) {
	a := loadBuiltins(t)["agy"]
	args, unsupported := a.ProfileArgs(map[string]string{"model": "m", "effort": "high", "zzz": "1"})
	if !reflect.DeepEqual(args, []string{"--model", "m"}) {
		t.Fatalf("args %q", args)
	}
	if !reflect.DeepEqual(unsupported, []string{"effort", "zzz"}) {
		t.Fatalf("unsupported %q", unsupported)
	}
}

func writeTool(t *testing.T, cfg, name, body string) fsx.Root {
	t.Helper()
	root := fsx.Root{Dir: t.TempDir()}
	dir := root.Path(filepath.Join(cfg, "tools"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestUserOverridesBuiltin(t *testing.T) {
	root := writeTool(t, "/cfg", "claude.toml", `name = "claude"
binary = "myclaude"
[capabilities]
hooks = "none"
discovery = "list"
[commands]
start = ["myclaude"]
`)
	as, lerrs, err := adapter.Load(root, xdg.Dirs{Config: "/cfg"})
	if err != nil || len(lerrs) != 0 {
		t.Fatalf("%v %v", err, lerrs)
	}
	var names []string
	for _, a := range as {
		names = append(names, a.Name)
		if a.Name == "claude" && a.Binary != "myclaude" {
			t.Fatalf("not overridden: %+v", a)
		}
	}
	if !reflect.DeepEqual(names, []string{"agy", "claude", "codex"}) {
		t.Fatalf("names %v", names)
	}
}

func TestStrictUnknownKey(t *testing.T) {
	root := writeTool(t, "/cfg", "bad.toml", "name = \"bad\"\nbogus = 1\n[commands]\nstart = [\"bad\"]\n")
	as, lerrs, err := adapter.Load(root, xdg.Dirs{Config: "/cfg"})
	if err != nil {
		t.Fatal(err)
	}
	if len(as) != 3 || len(lerrs) != 1 {
		t.Fatalf("adapters %d errs %v", len(as), lerrs)
	}
	if !strings.Contains(lerrs[0].File, "bad.toml") || !strings.Contains(lerrs[0].Error(), "bogus") {
		t.Fatalf("error must name file and key: %v", lerrs[0])
	}
}

func okAdapter() adapter.Adapter {
	return adapter.Adapter{Name: "x", Capabilities: adapter.Capabilities{Discovery: "list"},
		Commands: map[string][]string{"start": {"x"}}}
}

func TestValidateErrors(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*adapter.Adapter)
		want string
	}{
		{"id without preassign", func(a *adapter.Adapter) { a.Commands["start"] = []string{"x", "{id}"} },
			"commands.start: {id} requires capabilities.preassign_id"},
		{"unknown placeholder", func(a *adapter.Adapter) { a.Commands["start"] = []string{"x", "{foo}"} },
			`commands.start: unknown placeholder {foo} in "{foo}"`},
		{"embedded splice", func(a *adapter.Adapter) { a.Commands["start"] = []string{"x", "--a={profile_args...}"} },
			`commands.start: {profile_args...} must be a whole element, got "--a={profile_args...}"`},
		{"value in command", func(a *adapter.Adapter) { a.Commands["start"] = []string{"x", "{value}"} },
			`commands.start: {value} is only valid in profile_flags, got "{value}"`},
		{"command placeholder in profile flag", func(a *adapter.Adapter) {
			a.ProfileFlags = map[string][]string{"model": {"--m", "{name}"}}
		}, `profile_flags.model: {name} is not valid in profile_flags (only {value}), got "{name}"`},
		{"splice in profile flag", func(a *adapter.Adapter) {
			a.ProfileFlags = map[string][]string{"model": {"{profile_args...}"}}
		}, `profile_flags.model: {profile_args...} is not valid in profile_flags (only {value}), got "{profile_args...}"`},
		{"unknown placeholder in profile flag", func(a *adapter.Adapter) {
			a.ProfileFlags = map[string][]string{"model": {"{nope}"}}
		}, `profile_flags.model: unknown placeholder {nope} in "{nope}"`},
		{"model window zero", func(a *adapter.Adapter) { a.Models = map[string]adapter.Model{"m": {}} },
			"models.m.context_window: must be > 0"},
		{"model max under window", func(a *adapter.Adapter) {
			a.Models = map[string]adapter.Model{"m": {ContextWindow: 10, MaxContextWindow: 5}}
		}, "models.m.max_context_window: must be over context_window (or unset)"},
		{"model inner star", func(a *adapter.Adapter) { a.Models = map[string]adapter.Model{"a*b": {ContextWindow: 1}} },
			`models: "a*b": a model id, or a prefix ending in one *`},
		{"discovery missing", func(a *adapter.Adapter) { a.Capabilities.Discovery = "" },
			"capabilities.discovery: required when neither preassign_id nor name_at_start is set"},
		{"discovery bad enum", func(a *adapter.Adapter) { a.Capabilities.Discovery = "magic" },
			`capabilities.discovery: must be none, dir-diff, list or state-file, got "magic"`},
		{"hooks bad enum", func(a *adapter.Adapter) { a.Capabilities.Hooks = "magic" },
			`capabilities.hooks: must be none, settings-file or config-override, got "magic"`},
		{"start missing", func(a *adapter.Adapter) { delete(a.Commands, "start") }, "commands.start: required"},
		{"resume missing", func(a *adapter.Adapter) { a.Capabilities.ResumeByID = true },
			"commands.resume: required when resume_by_id or resume_by_name is set"},
		{"fork command missing", func(a *adapter.Adapter) { a.Capabilities.Fork = true },
			"commands.fork: required when capabilities.fork is set"},
		{"list command missing", func(a *adapter.Adapter) { a.Capabilities.ListJSON = true },
			"commands.list: required when capabilities.list_json is set"},
		{"delete command missing", func(a *adapter.Adapter) { a.Capabilities.Delete = true },
			"commands.delete: required when capabilities.delete is set"},
		{"history half set", func(a *adapter.Adapter) { a.History.Locator = "~/x/*.jsonl" },
			"history.parser: required when history.locator is set"},
		{"history parser only", func(a *adapter.Adapter) { a.History.Parser = "p@1" },
			"history.locator: required when history.parser is set"},
		{"secret field empty", func(a *adapter.Adapter) { a.History.SecretFields = []string{""} },
			`history.secret_fields[0]: must be a field name of [A-Za-z0-9_.-], got ""`},
		{"secret field pattern", func(a *adapter.Adapter) { a.History.SecretFields = []string{"a|b"} },
			`history.secret_fields[0]: must be a field name of [A-Za-z0-9_.-], got "a|b"`},
		{"probe without help", func(a *adapter.Adapter) { a.ProbeFlags = [][]string{{"x", "agents"}} },
			`probe_flags[0]: must contain "--help", "-h" or "help" (a probe never starts the tool), got ["x" "agents"]`},
		{"probe empty", func(a *adapter.Adapter) { a.ProbeFlags = [][]string{{}} },
			"probe_flags[0]: must not be empty"},
		{"probe placeholder", func(a *adapter.Adapter) { a.ProbeFlags = [][]string{{"x", "{name}", "--help"}} },
			`probe_flags[0]: placeholders are not allowed, got "{name}"`},
		{"account without login", func(a *adapter.Adapter) { a.Account = okAccount(); a.Account.Login = nil },
			"account.login: required"},
		{"account bad env", func(a *adapter.Adapter) { a.Account = okAccount(); a.Account.Env = "X=1" },
			`account.env: "X=1" must be an environment variable name`},
		{"account relative base", func(a *adapter.Adapter) { a.Account = okAccount(); a.Account.Base = "x" },
			`account.base: "x" must start with ~/ or /`},
		{"account private path", func(a *adapter.Adapter) {
			a.Account = okAccount()
			a.Account.Private = append(a.Account.Private, "a/b")
		},
			`account.private: "a/b" must be a glob on a top-level name`},
		{"account login file linked", func(a *adapter.Adapter) { a.Account = okAccount(); a.Account.LoggedIn = "other.json" },
			`account.logged_in: "other.json" must match account.private (a login file is never shared)`},
		{"account shared dir private", func(a *adapter.Adapter) { a.Account = okAccount(); a.Account.SharedDirs = []string{"auth.x"} },
			`account.shared_dirs: "auth.x" must be a top-level name that is not private`},
		{"account copy not private", func(a *adapter.Adapter) {
			a.Account = okAccount()
			a.Account.Copy = adapter.AccountCopy{From: "~/.x.json", To: "x.json"}
		}, `account.copy.to: "x.json" must match account.private`},
		{"account bad limit message", func(a *adapter.Adapter) { a.Account = okAccount(); a.Account.LimitMessage = "(limit" },
			"account.limit_message: not a regular expression: error parsing regexp: missing closing ): `(limit`"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := okAdapter()
			c.mod(&a)
			errs := a.Validate()
			if len(errs) != 1 || errs[0].Error() != c.want {
				t.Fatalf("want exactly [%s], got %v", c.want, errs)
			}
		})
	}
	if errs := okAdapter().Validate(); len(errs) != 0 {
		t.Fatalf("baseline must be valid: %v", errs)
	}
}

func TestDuplicateUserNameIsLoadError(t *testing.T) {
	root := writeTool(t, "/cfg", "a.toml", "name = \"dup\"\n[capabilities]\ndiscovery = \"list\"\n[commands]\nstart = [\"dup\"]\n")
	dir := root.Path("/cfg/tools")
	body := "name = \"dup\"\nbinary = \"other\"\n[capabilities]\ndiscovery = \"list\"\n[commands]\nstart = [\"dup\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "b.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	as, lerrs, err := adapter.Load(root, xdg.Dirs{Config: "/cfg"})
	if err != nil {
		t.Fatal(err)
	}
	if len(lerrs) != 1 || !strings.HasSuffix(lerrs[0].File, "b.toml") ||
		lerrs[0].Err.Error() != `duplicate adapter name "dup" (already defined in a.toml)` {
		t.Fatalf("errs: %v", lerrs)
	}
	for _, a := range as {
		if a.Name == "dup" && a.Binary != "" {
			t.Fatalf("first file must win: %+v", a)
		}
	}
}

func TestBuiltinsValidate(t *testing.T) {
	m := loadBuiltins(t)
	for _, n := range []string{"claude", "codex", "agy"} {
		a, ok := m[n]
		if !ok {
			t.Fatalf("missing built-in %s", n)
		}
		if errs := a.Validate(); len(errs) != 0 {
			t.Errorf("%s: %v", n, errs)
		}
	}
	for n, want := range map[string][][]string{
		"claude": {{"claude", "--help"}, {"claude", "agents", "--help"}},
		"codex":  {{"codex", "--help"}, {"codex", "resume", "--help"}, {"codex", "fork", "--help"}},
		"agy":    {{"agy", "--help"}},
	} {
		if !reflect.DeepEqual(m[n].ProbeFlags, want) {
			t.Errorf("%s probe_flags = %v, want %v", n, m[n].ProbeFlags, want)
		}
	}
	if m["codex"].Capabilities.Hooks != "config-override" || m["codex"].Capabilities.Discovery != "dir-diff" {
		t.Errorf("codex caps: %+v", m["codex"].Capabilities)
	}
}

func TestForkNeedsCapability(t *testing.T) {
	m := loadBuiltins(t)
	if _, err := m["claude"].Render("fork", adapter.Vars{ID: "a", NewID: "b"}); err != nil {
		t.Fatal(err)
	}
	a := m["claude"]
	a.Capabilities.Fork = false
	if _, err := a.Render("fork", adapter.Vars{}); err == nil {
		t.Fatal("fork without capability must fail")
	}
	if _, err := a.Render("nope", adapter.Vars{}); err == nil {
		t.Fatal("unknown command must fail")
	}
}

func TestValidateHooks(t *testing.T) {
	settings := func(a *adapter.Adapter) {
		a.Capabilities.Hooks = "settings-file"
		a.Hooks = adapter.HookConfig{Flag: "--settings", Format: adapter.HookFormatClaudeSettings,
			Events: map[string]string{"Stop": "idle"}}
	}
	override := func(a *adapter.Adapter) {
		a.Capabilities.Hooks = "config-override"
		a.Hooks = adapter.HookConfig{Flag: "-c", Key: "notify", Kind: "idle"}
	}
	cases := []struct {
		name string
		mod  func(*adapter.Adapter)
		want string
	}{
		{"settings flag missing", func(a *adapter.Adapter) { settings(a); a.Hooks.Flag = "" },
			"hooks.flag: required when capabilities.hooks is settings-file"},
		{"settings format unknown", func(a *adapter.Adapter) { settings(a); a.Hooks.Format = "yaml@9" },
			`hooks.format: unknown settings format "yaml@9" (known: claude-settings@1)`},
		{"settings events missing", func(a *adapter.Adapter) { settings(a); a.Hooks.Events = nil },
			"hooks.events: required when capabilities.hooks is settings-file"},
		{"settings bad kind", func(a *adapter.Adapter) { settings(a); a.Hooks.Events["Stop"] = "sleeping" },
			`hooks.events.Stop: unknown event kind "sleeping"`},
		{"settings bad event name", func(a *adapter.Adapter) { settings(a); a.Hooks.Events["a b"] = "idle" },
			`hooks.events: event name "a b" must be letters, digits and _`},
		{"override key missing", func(a *adapter.Adapter) { override(a); a.Hooks.Key = "" },
			"hooks.key: required when capabilities.hooks is config-override"},
		{"override bad key", func(a *adapter.Adapter) { override(a); a.Hooks.Key = "a=b" },
			`hooks.key: "a=b" must be letters, digits, _, - and .`},
		{"override bad kind", func(a *adapter.Adapter) { override(a); a.Hooks.Kind = "" },
			`hooks.kind: unknown event kind ""`},
		{"override flag missing", func(a *adapter.Adapter) { override(a); a.Hooks.Flag = "" },
			"hooks.flag: required when capabilities.hooks is config-override"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := okAdapter()
			c.mod(&a)
			errs := a.Validate()
			if len(errs) != 1 || errs[0].Error() != c.want {
				t.Fatalf("want exactly [%s], got %v", c.want, errs)
			}
		})
	}
	for _, mod := range []func(*adapter.Adapter){settings, override} {
		a := okAdapter()
		mod(&a)
		if errs := a.Validate(); len(errs) != 0 {
			t.Fatalf("valid hooks rejected: %v", errs)
		}
	}
	m := loadBuiltins(t)
	if ev := m["claude"].Hooks.Events; ev["Notification"] != "waiting" || ev["UserPromptSubmit"] != "working" ||
		ev["Stop"] != "idle" || ev["SessionEnd"] != "stopped" {
		t.Fatalf("claude hook events: %v", ev)
	}
	if h := m["codex"].Hooks; h.Flag != "-c" || h.Key != "notify" || h.Kind != "idle" {
		t.Fatalf("codex hooks: %+v", h)
	}
}

func okAccount() adapter.Account {
	return adapter.Account{Env: "X_HOME", Base: "~/.x", Private: []string{"auth*"}, Login: []string{"x", "login"}, LoggedIn: "auth.json"}
}

func TestBuiltinAccounts(t *testing.T) {
	m := loadBuiltins(t)
	c, x := m["claude"].Account, m["codex"].Account
	if c.Env != "CLAUDE_CONFIG_DIR" || c.Base != "~/.claude" || c.LoggedIn != ".credentials.json" ||
		!reflect.DeepEqual(c.Login, []string{"claude", "/login"}) ||
		!reflect.DeepEqual(c.Private, []string{".credentials.json*", ".claude.json*", "policy-limits*", "remote-settings*"}) ||
		!reflect.DeepEqual(c.SharedDirs, []string{"projects"}) ||
		c.Copy.From != "~/.claude.json" || c.Copy.To != ".claude.json" ||
		!reflect.DeepEqual(c.Copy.KeepKeys, []string{"mcpServers", "projects", "hasCompletedOnboarding", "theme"}) {
		t.Fatalf("claude account %+v", c)
	}
	if x.Env != "CODEX_HOME" || x.Base != "~/.codex" || x.LoggedIn != "auth.json" || x.Copy.From != "" ||
		!reflect.DeepEqual(x.Private, []string{"auth.json*", "auth.lock"}) || !reflect.DeepEqual(x.SharedDirs, []string{"sessions"}) ||
		!reflect.DeepEqual(x.Login, []string{"codex", "login"}) {
		t.Fatalf("codex account %+v", x)
	}
	if !m["claude"].HasAccounts() || m["agy"].HasAccounts() {
		t.Fatal("HasAccounts: claude yes, agy no")
	}
}

func TestDirArgs(t *testing.T) {
	as := loadBuiltins(t)
	for _, n := range []string{"claude", "codex", "agy"} {
		got := as[n].DirArgs([]string{"/p/front end", "/p/api"})
		want := []string{"--add-dir", "/p/front end", "--add-dir", "/p/api"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: dir args %q, want %q", n, got, want)
		}
		if as[n].DirArgs(nil) != nil {
			t.Errorf("%s: no dirs must give no args", n)
		}
	}
	if got := (adapter.Adapter{}).DirArgs([]string{"/x"}); got != nil {
		t.Errorf("a tool without add_dir passes nothing, got %q", got)
	}
}

func TestValidateAddDir(t *testing.T) {
	a := loadBuiltins(t)["claude"]
	for _, bad := range [][]string{{"--add-dir"}, {"--add-dir", "{value}"}, {"--add-dir", "{id}"}} {
		a.AddDir = bad
		found := false
		for _, e := range a.Validate() {
			found = found || e.Field == "add_dir"
		}
		if !found {
			t.Errorf("add_dir %q must be refused", bad)
		}
	}
}

func TestContextWindow(t *testing.T) {
	c := loadBuiltins(t)["claude"]
	for _, tc := range []struct {
		model  string
		tokens int64
		want   int64
	}{
		{"claude-opus-4-5", 100000, 200000},
		{"claude-opus-4-5", 200000, 200000},
		{"claude-opus-4-5", 200001, 1000000}, // the 1M mode, seen by its input
		{"claude-opus-5-5", 1000, 1000000},   // the opus-5 and sonnet-5 families run with 1M
		{"claude-opus-5-5", 185000, 1000000},
		{"claude-sonnet-5-5", 185000, 1000000},
		{"claude-opus-5-5", 1200000, 1200000}, // over every window: never over 100 %
		{"gpt-5", 1, 0},
		{"", 1, 0},
	} {
		if got := c.ContextWindow(tc.model, tc.tokens); got != tc.want {
			t.Errorf("%s %d: %d, want %d", tc.model, tc.tokens, got, tc.want)
		}
	}
	if pct := 185000 * 100 / c.ContextWindow("claude-opus-5-5", 185000); pct >= 80 {
		t.Errorf("185k on claude-opus-5-5 is %d %%", pct)
	}
	a := adapter.Adapter{Models: map[string]adapter.Model{"g*": {ContextWindow: 1}, "gpt-*": {ContextWindow: 2}, "gpt-5": {ContextWindow: 3}}}
	for m, want := range map[string]int64{"gpt-5": 3, "gpt-4": 2, "gx": 1, "x": 0} {
		if got := a.ContextWindow(m, 0); got != want {
			t.Errorf("%s: %d, want %d", m, got, want)
		}
	}
	// An input over the model's window takes the next larger window the
	// table knows, else the input itself (100 %).
	b := adapter.Adapter{Models: map[string]adapter.Model{"small": {ContextWindow: 100}, "big": {ContextWindow: 400}}}
	for tokens, want := range map[int64]int64{50: 100, 150: 400, 500: 500} {
		if got := b.ContextWindow("small", tokens); got != want {
			t.Errorf("small %d: %d, want %d", tokens, got, want)
		}
	}
}

// mcp_args pass cairn mcp per process: claude a config file, codex -c overrides (TOML values,
// the same form the runner converts a config file into); agy has none.
func TestMCPArgs(t *testing.T) {
	as := loadBuiltins(t)
	for n, want := range map[string][]string{
		"claude": {"--mcp-config", "/s/agents/mcp/cairn.json"},
		"codex":  {"-c", `mcp_servers.cairn.command="/usr/local/bin/cairn"`, "-c", `mcp_servers.cairn.args=["mcp"]`},
		"agy":    nil,
	} {
		got, err := as[n].MCPArgsFor("/s/agents/mcp/cairn.json", "/usr/local/bin/cairn")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q %v, want %q", n, got, err, want)
		}
	}
	for _, bad := range []string{`/b/ca"rn`, `/b\cairn`, "/b/cai\nrn"} {
		if _, err := as["codex"].MCPArgsFor("/s/x.json", bad); err == nil {
			t.Errorf("cairn path %q accepted", bad)
		}
	}
	a := as["claude"]
	for _, bad := range [][]string{{"--mcp-config", "{dir}"}, {"--mcp-config", "{id}"}, {"{value}"}} {
		a.MCPArgs = bad
		found := false
		for _, e := range a.Validate() {
			found = found || e.Field == "mcp_args"
		}
		if !found {
			t.Errorf("mcp_args %q must be refused", bad)
		}
	}
}
