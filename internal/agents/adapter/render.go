package adapter

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const profileArgsPlaceholder = "{profile_args...}"

var knownPlaceholders = map[string]bool{
	"id": true, "name": true, "new_id": true, "native_id": true, "cwd": true, "value": true,
}

// scan walks one template element in a single pass, calling emit with each
// literal run and each placeholder name. Doubled braces emit one literal
// brace. Substituted text is never rescanned.
func scan(elem string, lit func(string), ph func(string) error) error {
	for i := 0; i < len(elem); {
		j := strings.IndexAny(elem[i:], "{}")
		if j < 0 {
			lit(elem[i:])
			return nil
		}
		lit(elem[i : i+j])
		i += j
		if i+1 < len(elem) && elem[i] == elem[i+1] {
			lit(elem[i : i+1])
			i += 2
			continue
		}
		if elem[i] == '}' {
			lit(elem[i : i+1])
			i++
			continue
		}
		end := strings.IndexByte(elem[i:], '}')
		if end < 0 {
			lit(strings.ReplaceAll(elem[i:], "{{", "{"))
			return nil
		}
		if err := ph(elem[i+1 : i+end]); err != nil {
			return err
		}
		i += end + 1
	}
	return nil
}

func containsPlaceholder(elem, name string) bool {
	found := false
	_ = scan(elem, func(string) {}, func(p string) error {
		found = found || p == name
		return nil
	})
	return found
}

type ctxKind int

const (
	ctxCommand ctxKind = iota // commands.*: every placeholder except {value}
	ctxFlag                   // profile_flags.*: only {value}
	ctxDir                    // add_dir: only {dir}
	ctxMCP                    // mcp_args: only {mcp_config} and {cairn}
)

// checkPlaceholder is the single rule for one placeholder name in one element.
func checkPlaceholder(name, elem string, k ctxKind) error {
	switch k {
	case ctxMCP:
		if name == "mcp_config" || name == "cairn" {
			return nil
		}
		return fmt.Errorf("{%s} is not valid in mcp_args (only {mcp_config} and {cairn}), got %q", name, elem)
	case ctxDir:
		if name == "dir" {
			return nil
		}
		return fmt.Errorf("{%s} is not valid in add_dir (only {dir}), got %q", name, elem)
	case ctxFlag:
		if name == "value" {
			return nil
		}
		if name == "profile_args..." || knownPlaceholders[name] {
			return fmt.Errorf("{%s} is not valid in profile_flags (only {value}), got %q", name, elem)
		}
	default:
		if name == "profile_args..." {
			return fmt.Errorf("{profile_args...} must be a whole element, got %q", elem)
		}
		if name == "value" {
			return fmt.Errorf("{value} is only valid in profile_flags, got %q", elem)
		}
		if knownPlaceholders[name] {
			return nil
		}
	}
	return fmt.Errorf("unknown placeholder {%s} in %q", name, elem)
}

// checkElement validates the placeholders of one template element.
func checkElement(elem string, k ctxKind) error {
	if k == ctxCommand && elem == profileArgsPlaceholder {
		return nil
	}
	return scan(elem, func(string) {}, func(name string) error { return checkPlaceholder(name, elem, k) })
}

func expand(tpl []string, vals map[string]string, spliced []string, k ctxKind) ([]string, error) {
	out := make([]string, 0, len(tpl))
	for _, elem := range tpl {
		if k == ctxCommand && elem == profileArgsPlaceholder {
			out = append(out, spliced...)
			continue
		}
		var b strings.Builder
		err := scan(elem, func(s string) { b.WriteString(s) }, func(name string) error {
			if err := checkPlaceholder(name, elem, k); err != nil {
				return err
			}
			b.WriteString(vals[name])
			return nil
		})
		if err != nil {
			return nil, err
		}
		out = append(out, b.String())
	}
	return out, nil
}

// Render turns the named command template into argv. Each placeholder inside
// an element is replaced as one string; {profile_args...} splices zero or more
// elements.
func (a Adapter) Render(cmd string, v Vars) ([]string, error) {
	tpl, ok := a.Commands[cmd]
	if !ok {
		return nil, fmt.Errorf("adapter %s: no %q command", a.Name, cmd)
	}
	switch cmd {
	case "fork":
		if !a.Capabilities.Fork {
			return nil, fmt.Errorf("adapter %s: fork is not supported (capabilities.fork is off)", a.Name)
		}
	case "list":
		if !a.Capabilities.ListJSON {
			return nil, fmt.Errorf("adapter %s: list is not supported (capabilities.list_json is off)", a.Name)
		}
	}
	return expand(tpl, map[string]string{
		"id": v.ID, "name": v.Name, "new_id": v.NewID, "native_id": v.NativeID, "cwd": v.Cwd,
	}, v.ProfileArgs, ctxCommand)
}

// ProfileArgs maps generic profile settings to this tool's flags in sorted key
// order. Keys the tool has no mapping for are returned, not treated as errors.
func (a Adapter) ProfileArgs(settings map[string]string) (args, unsupported []string) {
	keys := make([]string, 0, len(settings))
	for k := range settings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		tpl, ok := a.ProfileFlags[k]
		if !ok {
			unsupported = append(unsupported, k)
			continue
		}
		out, err := expand(tpl, map[string]string{"value": settings[k]}, nil, ctxFlag)
		if err != nil {
			unsupported = append(unsupported, k)
			continue
		}
		args = append(args, out...)
	}
	return args, unsupported
}

// DirArgs renders add_dir once per directory, in order; nil without
// add_dir or dirs.
func (a Adapter) DirArgs(dirs []string) []string {
	if len(a.AddDir) == 0 {
		return nil
	}
	var out []string
	for _, d := range dirs {
		args, err := expand(a.AddDir, map[string]string{"dir": d}, nil, ctxDir)
		if err != nil {
			return nil // Validate refuses such an add_dir
		}
		out = append(out, args...)
	}
	return out
}

// MCPArgsFor renders mcp_args with the MCP config file and the cairn
// executable; nil without mcp_args. A value that could not pass through
// the tool's config syntax intact (a quote, a backslash or a control
// character) is refused.
func (a Adapter) MCPArgsFor(mcpConfig, cairn string) ([]string, error) {
	if len(a.MCPArgs) == 0 {
		return nil, nil
	}
	for _, v := range []string{mcpConfig, cairn} {
		if strings.ContainsAny(v, "\"\\") || strings.IndexFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return nil, fmt.Errorf("adapter %s: mcp_args: unusable path %q", a.Name, v)
		}
	}
	return expand(a.MCPArgs, map[string]string{"mcp_config": mcpConfig, "cairn": cairn}, nil, ctxMCP)
}

// Validate checks the adapter against the schema rules.
func (a Adapter) Validate() []FieldError {
	var errs []FieldError
	add := func(f, m string) { errs = append(errs, FieldError{f, m}) }
	c := a.Capabilities

	if a.Name == "" {
		add("name", "required")
	}
	start, hasStart := a.Commands["start"]
	if !hasStart || len(start) == 0 {
		add("commands.start", "required")
	}
	for _, e := range start {
		if containsPlaceholder(e, "id") && !c.PreassignID {
			add("commands.start", "{id} requires capabilities.preassign_id")
			break
		}
	}
	if (c.ResumeByID || c.ResumeByName) && len(a.Commands["resume"]) == 0 {
		add("commands.resume", "required when resume_by_id or resume_by_name is set")
	}
	for _, r := range []struct {
		on   bool
		cmd  string
		capn string
	}{{c.Fork, "fork", "fork"}, {c.ListJSON, "list", "list_json"}, {c.Delete, "delete", "delete"}} {
		if r.on && len(a.Commands[r.cmd]) == 0 {
			add("commands."+r.cmd, "required when capabilities."+r.capn+" is set")
		}
	}
	if a.History.Locator != "" && a.History.Parser == "" {
		add("history.parser", "required when history.locator is set")
	}
	if a.History.Parser != "" && a.History.Locator == "" {
		add("history.locator", "required when history.parser is set")
	}
	for i, f := range a.History.SecretFields {
		if !fieldName(f) {
			add(fmt.Sprintf("history.secret_fields[%d]", i), fmt.Sprintf("must be a field name of [A-Za-z0-9_.-], got %q", f))
		}
	}
	switch c.Hooks {
	case "", "none", "settings-file", "config-override":
	default:
		add("capabilities.hooks", fmt.Sprintf("must be none, settings-file or config-override, got %q", c.Hooks))
	}
	errs = append(errs, a.validateHooks()...)
	errs = append(errs, a.validateApproval()...)
	switch c.Discovery {
	case "none", "dir-diff", "list", "state-file":
	case "":
		if !c.PreassignID && !c.NameAtStart {
			add("capabilities.discovery", "required when neither preassign_id nor name_at_start is set")
		}
	default:
		add("capabilities.discovery", fmt.Sprintf("must be none, dir-diff, list or state-file, got %q", c.Discovery))
	}

	errs = append(errs, a.validateProbe()...)

	names := make([]string, 0, len(a.Commands))
	for n := range a.Commands {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, e := range a.Commands[n] {
			if err := checkElement(e, ctxCommand); err != nil {
				add("commands."+n, err.Error())
			}
		}
	}
	flags := make([]string, 0, len(a.ProfileFlags))
	for n := range a.ProfileFlags {
		flags = append(flags, n)
	}
	sort.Strings(flags)
	for _, n := range flags {
		for _, e := range a.ProfileFlags[n] {
			if err := checkElement(e, ctxFlag); err != nil {
				add("profile_flags."+n, err.Error())
			}
		}
	}
	if len(a.AddDir) > 0 {
		hasDir := false
		for _, e := range a.AddDir {
			if err := checkElement(e, ctxDir); err != nil {
				add("add_dir", err.Error())
			}
			hasDir = hasDir || containsPlaceholder(e, "dir")
		}
		if !hasDir {
			add("add_dir", "must contain {dir}")
		}
	}
	for _, e := range a.MCPArgs {
		if err := checkElement(e, ctxMCP); err != nil {
			add("mcp_args", err.Error())
		}
	}
	errs = append(errs, a.validateProfile()...)
	for id, m := range a.Models {
		switch {
		case id == "" || strings.Contains(strings.TrimSuffix(id, "*"), "*"):
			add("models", fmt.Sprintf("%q: a model id, or a prefix ending in one *", id))
		case m.ContextWindow <= 0:
			add("models."+id+".context_window", "must be > 0")
		case m.MaxContextWindow != 0 && m.MaxContextWindow <= m.ContextWindow:
			add("models."+id+".max_context_window", "must be over context_window (or unset)")
		}
	}
	return append(errs, a.validateAccount()...)
}

// validateAccount checks the [account] table: all of env, base, login and
// logged_in, or none; the login file and the copy are private.
func (a Adapter) validateAccount() []FieldError {
	ac := a.Account
	if ac.Env == "" && ac.Base == "" && len(ac.Login) == 0 && ac.LoggedIn == "" && len(ac.Private) == 0 && len(ac.SharedDirs) == 0 && ac.Copy.From == "" && ac.Copy.To == "" {
		return nil
	}
	var errs []FieldError
	add := func(f, m string) { errs = append(errs, FieldError{f, m}) }
	if !envName(ac.Env) {
		add("account.env", fmt.Sprintf("%q must be an environment variable name", ac.Env))
	}
	if !strings.HasPrefix(ac.Base, "~/") && !filepath.IsAbs(ac.Base) {
		add("account.base", fmt.Sprintf("%q must start with ~/ or /", ac.Base))
	}
	if len(ac.Login) == 0 {
		add("account.login", "required")
	}
	for _, g := range ac.Private {
		if _, err := filepath.Match(g, ""); err != nil || g == "" || strings.Contains(g, "/") {
			add("account.private", fmt.Sprintf("%q must be a glob on a top-level name", g))
		}
	}
	for _, d := range ac.SharedDirs {
		if !fieldName(d) || d == "." || d == ".." || ac.IsPrivate(d) {
			add("account.shared_dirs", fmt.Sprintf("%q must be a top-level name that is not private", d))
		}
	}
	if !ac.IsPrivate(ac.LoggedIn) {
		add("account.logged_in", fmt.Sprintf("%q must match account.private (a login file is never shared)", ac.LoggedIn))
	}
	if ac.LimitMessage != "" {
		if _, err := regexp.Compile(ac.LimitMessage); err != nil {
			add("account.limit_message", fmt.Sprintf("not a regular expression: %v", err))
		}
	}
	if ac.Copy.From != "" || ac.Copy.To != "" {
		switch {
		case !strings.HasPrefix(ac.Copy.From, "~/") && !filepath.IsAbs(ac.Copy.From):
			add("account.copy.from", fmt.Sprintf("%q must start with ~/ or /", ac.Copy.From))
		case !ac.IsPrivate(ac.Copy.To):
			add("account.copy.to", fmt.Sprintf("%q must match account.private", ac.Copy.To))
		}
	}
	return errs
}

// IsPrivate reports whether the top-level name is one of the account's
// own entries (never linked to the base dir).
func (ac Account) IsPrivate(name string) bool {
	if name == "" || strings.Contains(name, "/") || name == "." || name == ".." {
		return false
	}
	for _, g := range ac.Private {
		if ok, _ := filepath.Match(g, name); ok {
			return true
		}
	}
	return false
}

func envName(s string) bool {
	return onlyChars(s, "_") && (s[0] < '0' || s[0] > '9')
}

// validateProfile checks profile_values, sandbox_config, usage and
// risky_flags.
func (a Adapter) validateProfile() []FieldError {
	var errs []FieldError
	add := func(f, m string) { errs = append(errs, FieldError{f, m}) }
	keys := make([]string, 0, len(a.ProfileValues))
	for k := range a.ProfileValues {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if len(a.ProfileFlags[k]) == 0 {
			add("profile_values."+k, "needs profile_flags."+k)
			continue
		}
		if len(a.ProfileValues[k]) == 0 {
			add("profile_values."+k, "lists no values")
		}
		for _, v := range a.ProfileValues[k] {
			if v == "" || strings.HasPrefix(v, "-") || strings.ContainsAny(v, "\x00\n\r\t") {
				add("profile_values."+k, fmt.Sprintf("%q must be a value, not empty or starting with \"-\"", v))
			}
		}
	}
	if sc := a.SandboxConfig; sc != (SandboxConfig{}) {
		switch {
		case !strings.HasPrefix(sc.File, "~/") && !filepath.IsAbs(sc.File):
			add("sandbox_config.file", fmt.Sprintf("%q must start with ~/ or /", sc.File))
		case !fieldName(sc.Key):
			add("sandbox_config.key", fmt.Sprintf("%q is not a key name", sc.Key))
		case len(a.ProfileFlags["sandbox"]) == 0:
			add("sandbox_config", "needs profile_flags.sandbox")
		}
	}
	switch a.Usage {
	case "", "ccusage":
	default:
		add("usage", fmt.Sprintf("must be empty or ccusage, got %q", a.Usage))
	}
	for i, f := range a.RiskyFlags {
		if !strings.HasPrefix(f, "-") || strings.Count(f, " ") > 1 {
			add(fmt.Sprintf("risky_flags[%d]", i), fmt.Sprintf("must be \"--flag\", \"--flag value\" or \"-c key=value\", got %q", f))
		}
	}
	return errs
}

func validKind(k string) bool {
	for _, x := range EventKinds {
		if k == x {
			return true
		}
	}
	return false
}

func onlyChars(s, extra string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(extra, r)
		if !ok {
			return false
		}
	}
	return true
}

// validateHooks checks the [hooks] section the hooks mode needs.
func (a Adapter) validateHooks() []FieldError {
	var errs []FieldError
	add := func(f, m string) { errs = append(errs, FieldError{f, m}) }
	h, mode := a.Hooks, a.Capabilities.Hooks
	switch mode {
	case "settings-file":
		if h.Flag == "" {
			add("hooks.flag", "required when capabilities.hooks is settings-file")
		}
		if h.Format != HookFormatClaudeSettings {
			add("hooks.format", fmt.Sprintf("unknown settings format %q (known: %s)", h.Format, HookFormatClaudeSettings))
		}
		if len(h.Events) == 0 {
			add("hooks.events", "required when capabilities.hooks is settings-file")
		}
		names := make([]string, 0, len(h.Events))
		for n := range h.Events {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if !onlyChars(n, "_") {
				add("hooks.events", fmt.Sprintf("event name %q must be letters, digits and _", n))
				continue
			}
			if !validKind(h.Events[n]) {
				add("hooks.events."+n, fmt.Sprintf("unknown event kind %q", h.Events[n]))
			}
		}
	case "config-override":
		if h.Flag == "" {
			add("hooks.flag", "required when capabilities.hooks is config-override")
		}
		switch {
		case h.Key == "":
			add("hooks.key", "required when capabilities.hooks is config-override")
		case !onlyChars(h.Key, "_-."):
			add("hooks.key", fmt.Sprintf("%q must be letters, digits, _, - and .", h.Key))
		}
		if !validKind(h.Kind) {
			add("hooks.kind", fmt.Sprintf("unknown event kind %q", h.Kind))
		}
	}
	return errs
}

// validateProbe checks probe_flags: each entry is a help command, so a
// doctor probe can never start a conversation.
func (a Adapter) validateProbe() []FieldError {
	var errs []FieldError
	for i, argv := range a.ProbeFlags {
		f := fmt.Sprintf("probe_flags[%d]", i)
		if len(argv) == 0 {
			errs = append(errs, FieldError{f, "must not be empty"})
			continue
		}
		help, bad := false, ""
		for _, e := range argv {
			switch e {
			case "--help", "-h", "help":
				help = true
			}
			if bad == "" && strings.ContainsAny(e, "{}") {
				bad = e
			}
		}
		if bad != "" {
			errs = append(errs, FieldError{f, fmt.Sprintf("placeholders are not allowed, got %q", bad)})
			continue
		}
		if !help {
			errs = append(errs, FieldError{f, fmt.Sprintf(`must contain "--help", "-h" or "help" (a probe never starts the tool), got %q`, argv)})
		}
	}
	return errs
}

// fieldName reports whether s is a non-empty name of [A-Za-z0-9_.-], safe to
// quote into a pattern.
func fieldName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}
