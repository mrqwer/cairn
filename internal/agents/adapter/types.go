// Package adapter describes AI coding tools as data: a TOML file per tool is
// loaded, validated and rendered into argv. No tool name appears in engine code.
package adapter

import "strings"

// Adapter is one tool description (spec §9.1).
type Adapter struct {
	Name         string              `toml:"name"`
	Binary       string              `toml:"binary"`
	VersionCheck []string            `toml:"version_check"`
	Capabilities Capabilities        `toml:"capabilities"`
	Commands     map[string][]string `toml:"commands"`
	ProfileFlags map[string][]string `toml:"profile_flags"`
	// AddDir passes one more directory of the project to the tool ({dir}
	// is the directory); repeated per project dir and spliced into
	// {profile_args...}. Empty: the tool is given no extra directories.
	AddDir []string `toml:"add_dir"`
	// MCPArgs passes cairn's MCP server (cairn mcp: the hub handoff tools)
	// to the tool for this process only, spliced like add_dir; only when a
	// hub is joined. {mcp_config} is a cairn-owned MCP config file
	// ({"mcpServers":{"cairn":{"command":<cairn>,"args":["mcp"]}}}) and
	// {cairn} the cairn executable. The tool's own config is never edited.
	MCPArgs []string `toml:"mcp_args"`
	// ProfileValues lists, per generic profile key, the values the tool
	// takes; a profile with another value is refused before anything is
	// created (a profile may give per-tool values in [profiles.<n>.<tool>]).
	ProfileValues map[string][]string `toml:"profile_values"`
	// SandboxConfig names the tool's own config file and key that set its
	// sandbox, read only by `agents doctor` to report it. cairn passes a
	// sandbox flag only when a profile sets one.
	SandboxConfig SandboxConfig `toml:"sandbox_config"`
	// Usage is the usage source of the tool's conversations: "" (none) or
	// "ccusage".
	Usage string `toml:"usage"`
	// Quota is where the tool's own plan limits are read, locally only:
	// "" (the tool exposes none) or "codex-rollout@1" (the rate limits
	// codex writes into its newest session file).
	Quota string `toml:"quota"`
	// Limits is where cairn account usage asks for the plan limits of each
	// account: "" (none), "claude-oauth@1" (the endpoint the tool's /usage
	// asks, with the account's token), "codex-app-server@1" (the tool's
	// app-server on the account) or "agy-language-server@1" (the local API
	// of the running tool).
	Limits string `toml:"limits"`
	// RiskyFlags are arguments that skip the tool's permission checks or
	// sandbox, as "--flag", "--flag value", "-f value" or "-c key=value"
	// (matched in every spelling); a profile or command using one needs
	// i_understand_the_risk in the project.
	RiskyFlags []string `toml:"risky_flags"`
	Env        Env      `toml:"env"`
	History    History  `toml:"history"`
	// StateFile ("~/" is the home directory) is a JSON object mapping a
	// directory to the id of the tool's newest conversation there; with
	// discovery state-file a launch's id is the entry of its directory
	// that changed since the launch.
	StateFile string     `toml:"state_file"`
	Hooks     HookConfig `toml:"hooks"`
	// ProbeFlags are help commands (each must contain --help, -h or help)
	// whose output `cairn agents doctor` searches for the flags and
	// subcommands the commands use; the first is the top-level help, where
	// options placed right after the binary (hooks) must appear.
	ProbeFlags [][]string `toml:"probe_flags"`
	// Account makes the tool usable with several logged-in accounts
	// (spec accounts §4); a tool without it has only its base dir.
	Account Account `toml:"account"`
	// Approval says how cairn reads a permission prompt off the tool's
	// pane and answers it (cairn agent approve|deny|send, spec §8.1); a
	// tool without it has no approvals from cairn.
	Approval Approval `toml:"approval"`
	// Models are what cairn knows of the tool's models, by the model id
	// its transcripts name; a key ending in "*" matches every id it
	// starts (the longest key wins). Context health (spec §8.4) divides
	// the last input by the model's window; a model not listed has none.
	Models map[string]Model `toml:"models"`
}

// Model is one [models.<id>] table.
type Model struct {
	// ContextWindow is the model's context window in tokens.
	ContextWindow int64 `toml:"context_window"`
	// MaxContextWindow is a larger window the model may run with (a
	// long-context mode the transcript does not name): used when the last
	// input is over ContextWindow. 0: none.
	MaxContextWindow int64 `toml:"max_context_window"`
}

// ContextWindow is the context window of model for a conversation whose
// last input was tokens: the [models] entry's window (its larger one when
// tokens is over it), else 0 (unknown). An input over the entry's windows
// means the model runs with a larger one than the table says: the
// smallest window the table knows that holds it, else the input itself,
// so the use is never over 100 %.
func (a Adapter) ContextWindow(model string, tokens int64) int64 {
	w := a.modelWindow(model, tokens)
	if w == 0 || tokens <= w {
		return w
	}
	best := int64(0)
	for _, m := range a.Models {
		for _, x := range []int64{m.ContextWindow, m.MaxContextWindow} {
			if x >= tokens && (best == 0 || x < best) {
				best = x
			}
		}
	}
	if best == 0 {
		return tokens
	}
	return best
}

// modelWindow is ContextWindow by the [models] entry alone.
func (a Adapter) modelWindow(model string, tokens int64) int64 {
	m, ok := a.Models[model]
	if !ok {
		best := -1
		for k, v := range a.Models {
			if p, wild := strings.CutSuffix(k, "*"); wild && strings.HasPrefix(model, p) && len(p) > best {
				m, best, ok = v, len(p), true
			}
		}
	}
	if !ok || model == "" {
		return 0
	}
	if tokens > m.ContextWindow && m.MaxContextWindow > m.ContextWindow {
		return m.MaxContextWindow
	}
	return m.ContextWindow
}

// Approval is the [approval] table. Keys are tmux key names. There is no
// way to declare an "always allow" or "don't ask again" choice: approve
// keys press one numbered option, whose on-screen label must match
// ApproveOption and never reads as such a choice (checked at load and on
// every approve), and deny is Escape only.
//
// A prompt is read from the bottom of the pane up: blank and footer lines,
// then the option block ("N. label" lines numbered 1, 2, ...), then the
// question line (when QuestionRegex is set), then up to the nearest header
// line (PromptRegex). The lines between the header and the question are
// the command span. Each regex matches one whole line.
type Approval struct {
	// PromptRegex matches the header line a prompt starts with.
	PromptRegex string `toml:"prompt_regex"`
	// QuestionRegex matches the question line right above the options
	// ("" when the tool has none).
	QuestionRegex string `toml:"question_regex"`
	// FooterRegex are the only lines allowed below the options.
	FooterRegex []string `toml:"footer_regex"`
	// Approve turns approve on; without it only show and deny work (a
	// table not yet checked against the real tool).
	Approve bool `toml:"approve"`
	// ApproveKeys are one option digit, optionally followed by "Enter".
	ApproveKeys []string `toml:"approve_keys"`
	// ApproveOption matches the label of that option ("Yes").
	ApproveOption string `toml:"approve_option"`
	// DenyKeys must be ["Escape"].
	DenyKeys []string `toml:"deny_keys"`
	// InputPrompt matches the pane's last lines when the tool waits for
	// a typed reply (cairn agent send).
	InputPrompt string `toml:"input_prompt"`
	// InputRule: the input line sits in a box, with a rule (─) as the
	// nearest line above and below it; a line input_prompt matches
	// without them (a picker's cursor row) is not the input line.
	InputRule bool `toml:"input_rule"`
}

// HasApproval reports whether the adapter declares an [approval] table.
func (a Adapter) HasApproval() bool { return a.Approval.PromptRegex != "" }

// Account says how one tool runs on another account: an account is a
// directory passed in Env, holding the Private entries (the login) and a
// symlink to every other top-level entry of Base.
type Account struct {
	// Env is the tool's config-dir variable.
	Env string `toml:"env"`
	// Base is the tool's own dir ("~/" is home), the account "main".
	Base string `toml:"base"`
	// Private are globs on top-level names that are never linked.
	Private []string `toml:"private"`
	// Login is the argv that logs the tool in (run with Env set).
	Login []string `toml:"login"`
	// LoggedIn is the private file whose existence means logged in (it
	// is never opened).
	LoggedIn string `toml:"logged_in"`
	// SharedDirs are base entries that hold history: made in the base
	// dir when missing, so an account links them instead of growing its
	// own copy.
	SharedDirs []string    `toml:"shared_dirs"`
	Copy       AccountCopy `toml:"copy"`
	// LimitMessage matches a line the tool shows when the account hit its
	// plan limit ("" none): with agents.auto_switch, a conversation that
	// stops with it on screen moves to the account with the most headroom.
	LimitMessage string `toml:"limit_message"`
}

// AccountCopy is the one file copied into a new account: From ("~/" is
// home) with only the top-level JSON keys KeepKeys (an allowlist), written
// as To.
type AccountCopy struct {
	From     string   `toml:"from"`
	To       string   `toml:"to"`
	KeepKeys []string `toml:"keep_keys"`
}

// HasAccounts reports whether the tool declares an [account] table.
func (a Adapter) HasAccounts() bool { return a.Account.Env != "" }

// SandboxConfig is where a tool keeps its sandbox setting: File ("~/" is
// the home directory) and a top-level Key in it (TOML).
type SandboxConfig struct {
	File string `toml:"file"`
	Key  string `toml:"key"`
}

// Capabilities declares what a tool can do; cairn fills the gaps.
type Capabilities struct {
	NameAtStart  bool `toml:"name_at_start"`
	PreassignID  bool `toml:"preassign_id"`
	ResumeByID   bool `toml:"resume_by_id"`
	ResumeByName bool `toml:"resume_by_name"`
	Fork         bool `toml:"fork"`
	ListJSON     bool `toml:"list_json"`
	Delete       bool `toml:"delete"`
	// Hooks is none | settings-file | config-override.
	Hooks string `toml:"hooks"`
	// Discovery is none | dir-diff | list | state-file; required when the tool
	// neither pre-assigns an id nor takes a name at start.
	Discovery string `toml:"discovery"`
}

// Env adjusts the environment of the launched tool.
type Env struct {
	Unset []string          `toml:"unset"`
	Set   map[string]string `toml:"set"`
}

// History says where a tool keeps transcripts and which parser reads them.
type History struct {
	Locator string `toml:"locator"`
	Parser  string `toml:"parser"`
	// SecretFields are field names whose values the index always masks
	// (as "name: value", "name=value" or a JSON member), on top of the
	// built-in secret patterns.
	SecretFields []string `toml:"secret_fields"`
}

// HookFormatClaudeSettings is the settings-file layout of a JSON file with
// {"hooks": {<Event>: [{"hooks": [{"type": "command", "command": ...}]}]}}.
const HookFormatClaudeSettings = "claude-settings@1"

// HookConfig says how cairn's event hooks are passed to a tool, per process
// (capabilities.hooks). The tool's own settings are never edited.
type HookConfig struct {
	// Flag takes the settings file path (settings-file) or one key=value
	// override (config-override).
	Flag string `toml:"flag"`
	// Format is the layout of the settings file cairn writes (settings-file).
	Format string `toml:"format"`
	// Events maps a tool hook event to a cairn event kind (settings-file).
	Events map[string]string `toml:"events"`
	// Key is the config key set to the event command and Kind the event kind
	// it posts (config-override).
	Key  string `toml:"key"`
	Kind string `toml:"kind"`
}

// HooksReport reports whether the adapter's hooks post event kind k.
func (a Adapter) HooksReport(k string) bool {
	switch a.Capabilities.Hooks {
	case "settings-file":
		for _, v := range a.Hooks.Events {
			if v == k {
				return true
			}
		}
	case "config-override":
		return a.Hooks.Kind == k
	}
	return false
}

// EventKinds are the kinds `cairn event --kind` accepts, the single list
// adapters and the state fold use: the states working … stopped; ready
// (the tool is up and awaits input: starting → idle only, nothing in any
// other state, so a mid-turn restart signal cannot end a turn); activity
// (only the time moves); tool (a tool call is about to run: its name and command are kept as
// the pending tool a following permission notification is about).
var EventKinds = []string{"working", "waiting", "idle", "done", "failed", "stopped", "ready", "activity", "tool"}

// FieldError is one validation problem, naming the TOML key.
type FieldError struct {
	Field string
	Msg   string
}

func (e FieldError) Error() string { return e.Field + ": " + e.Msg }

// LoadError reports one adapter file that could not be loaded.
type LoadError struct {
	File string
	Err  error
}

func (e LoadError) Error() string { return e.File + ": " + e.Err.Error() }
func (e LoadError) Unwrap() error { return e.Err }

// Vars are the values substituted into command templates.
type Vars struct {
	ID, Name, NewID, NativeID, Cwd string
	ProfileArgs                    []string
}
