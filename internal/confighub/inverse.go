package confighub

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
)

// inverseOf is the hub item that renders exactly v at target rt, or why
// there is none: the value is mapped back field by field, then rendered
// again; only an identical rendering is adoptable (spec 10: adopting never
// changes a tool file).
func inverseOf(d Descriptor, t Target, rt Resolved, f *Found, v any) (*Item, issues) {
	var is issues
	it := newItem(f.ref, d.Tool)
	var unsup string
	switch f.Kind {
	case KindMCP:
		unsup = inverseMCP(it, v)
		f.fp = mcpPrint(it)
	case KindSetting:
		conv, err := tomlCompatible(v)
		if err != nil {
			unsup = err.Error()
			break
		}
		it.Setting = conv
		if m, ok := conv.(map[string]any); ok && hasRefShape(m) {
			unsup = "the value looks like a hub reference table, which a setting cannot hold"
		}
	case KindPlugin:
		unsup = inversePlugin(it, v)
	case KindHook:
		if t.Shape == "claude-hook" {
			unsup = inverseClaudeHook(it, f.src.event, v)
		} else {
			unsup = inverseAgyHook(it, v)
		}
	default:
		unsup = "this kind is not adopted from an entry"
	}
	f.Executable = it.Executable(d.ExecKeys)
	if unsup != "" {
		is.unsup = unsup
		return it, is
	}
	if names := secretNames(*it); len(names) > 0 {
		is.secret = fmt.Sprintf("holds a literal secret; export it as the environment variable %s, reference that variable in the file instead and adopt again",
			strings.Join(names, ", "))
		if f.Kind == KindSetting {
			is.secret = fmt.Sprintf("holds a literal secret; a setting cannot reference one: export %s in your shell instead, remove it from the file and adopt again",
				strings.Join(names, ", "))
		}
		return it, is
	}
	if f.Kind == KindMCP && refMode(*it, t) == "wrapper" {
		// Spec 18: native expansion of references is unverified, so every
		// target passes them through the exec wrapper (or cannot carry them).
		f.wrapper = true
		is.unsup = wrapperDetail(*it)
		return it, is
	}
	var got any
	if t.Ownership == "native" && f.Kind == KindPlugin {
		got = pluginValue(*it)
	} else {
		var why string
		var err error
		got, why, err = renderValue(*it, t, d.Tool)
		switch {
		case err != nil:
			is.unsup = safeMsg(err)
			return it, is
		case why != "":
			is.unsup = why
			return it, is
		}
	}
	if h := ValueHash(got); h == "" || h != ValueHash(v) {
		is.unsup = "cairn would write it differently, so adopting it would change the file"
		return it, is
	}
	if _, _, err := hubTable(*it); err != nil {
		is.unsup = "it cannot be written to hub.toml: " + safeMsg(err)
		return it, is
	}
	f.target = rt
	f.desired = Desired{Resolved: rt, Value: got, Exists: true}
	if f.Executable {
		f.trustHash = TrustHash(RenderTrustValue(*it, rt, f.desired))
	}
	return it, is
}

// refRe is a value a tool expands: an optional prefix, then ${NAME}.
var refRe = regexp.MustCompile(`^(.*)\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)

// valueOf maps a rendered env or header string back to a hub value.
func valueOf(s string) Value {
	if m := refRe.FindStringSubmatch(s); m != nil && !strings.Contains(m[1], "${") {
		return Value{Env: m[2], Prefix: m[1]}
	}
	return Value{Literal: s}
}

func stringList(v any) ([]string, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func valueMap(v any) (map[string]Value, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	out := map[string]Value{}
	for k, x := range m {
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		out[k] = valueOf(s)
	}
	if len(out) == 0 {
		return nil, true
	}
	return out, true
}

// inverseMCP fills it from an MCP server value of any shape; the render
// check decides whether the shape matches.
func inverseMCP(it *Item, v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "not an object"
	}
	for _, k := range sortedKeys(m) {
		x := m[k]
		bad := false
		switch k {
		case "type":
		case "command":
			it.Command, ok = x.(string)
			bad = !ok
		case "args":
			it.Args, ok = stringList(x)
			bad = !ok
		case "env":
			var vals map[string]Value
			vals, ok = valueMap(x)
			bad = !ok
			for n, val := range vals {
				if it.Env == nil {
					it.Env = map[string]Value{}
				}
				it.Env[n] = val
			}
		case "headers":
			it.Headers, ok = valueMap(x)
			bad = !ok
		case "url", "serverUrl":
			it.URL, ok = x.(string)
			bad = !ok
		case "env_vars":
			names, ok := stringList(x)
			bad = !ok
			for _, n := range names {
				if it.Env == nil {
					it.Env = map[string]Value{}
				}
				it.Env[n] = Value{Env: n}
			}
		case "bearer_token_env_var":
			s, ok := x.(string)
			bad = !ok
			it.Headers = map[string]Value{"Authorization": {Env: s, Prefix: "Bearer "}}
		default:
			return "field " + k + " has no hub equivalent"
		}
		if bad {
			return "field " + k + " has an unexpected type"
		}
	}
	if it.Command == "" && it.URL == "" {
		return "it has neither a command nor a url"
	}
	if it.Command != "" && it.URL != "" {
		return "it has both a command and a url"
	}
	return ""
}

// mcpPrint identifies an MCP server's content for the cross-tool
// comparison (values included; never printed).
func mcpPrint(it *Item) string {
	vals := func(m map[string]Value) map[string]any {
		out := map[string]any{}
		for k, v := range m {
			out[k] = map[string]any{"l": v.Literal, "e": v.Env, "p": v.Prefix}
		}
		return out
	}
	return ValueHash(map[string]any{"command": it.Command, "args": strSlice(it.Args), "url": it.URL,
		"env": vals(it.Env), "headers": vals(it.Headers)})
}

func inversePlugin(it *Item, v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "not an object"
	}
	for k, x := range m {
		switch k {
		case "enabled":
			if x != true {
				return "the plugin is not enabled"
			}
		case "source":
			it.PluginSource, _ = x.(string)
		case "marketplace":
			it.Marketplace, _ = x.(string)
		default:
			return "field " + k + " has no hub equivalent"
		}
	}
	if it.PluginSource == "" {
		return "it names no source"
	}
	return ""
}

func inverseClaudeHook(it *Item, event string, v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "not an object"
	}
	for _, k := range sortedKeys(m) {
		if k != "matcher" && k != "hooks" {
			return "the element has a " + k + " key, which cairn does not write (it renders matcher and hooks only)"
		}
	}
	matcher, ok := m["matcher"].(string)
	if !ok {
		return "the element has no matcher key (cairn always writes one, \"matcher\": \"\", so adopting would change the file)"
	}
	hs, _ := m["hooks"].([]any)
	if len(hs) != 1 {
		return "cairn adopts a hook element with exactly one command in hooks"
	}
	h, _ := hs[0].(map[string]any)
	for _, k := range sortedKeys(h) {
		if k != "type" && k != "command" {
			return "the command has a " + k + " key, which cairn does not write (it renders type and command only)"
		}
	}
	cmd, _ := h["command"].(string)
	if h["type"] != "command" || cmd == "" {
		return "cairn adopts command hooks only (type \"command\")"
	}
	argv, err := shellSplit(cmd)
	if err != nil {
		return "the command is not a plain argument list (" + err.Error() + ")"
	}
	it.Event, it.Argv, it.Matcher = event, argv, matcher
	return ""
}

func inverseAgyHook(it *Item, v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "not an object"
	}
	it.Event, _ = m["event"].(string)
	it.Matcher, _ = m["matcher"].(string)
	argv, ok := stringList(m["command"])
	if !ok || len(argv) == 0 || it.Event == "" {
		return "it needs an event and a command array"
	}
	it.Argv = argv
	return ""
}

// shellSplit undoes shellJoin: plain words and single-quoted parts (an
// embedded quote as '\”). Any other shell syntax is refused.
func shellSplit(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	word := false
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ':
			if word {
				out = append(out, cur.String())
				cur.Reset()
				word = false
			}
			i++
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, errors.New("unbalanced quote")
			}
			cur.WriteString(s[i+1 : i+1+j])
			word, i = true, i+j+2
		case c == '\\' && i+1 < len(s) && s[i+1] == '\'':
			cur.WriteByte('\'')
			word, i = true, i+2
		case strings.IndexByte("\"$`|&;<>()*?[]{}~#!\\\t\n", c) >= 0:
			return nil, fmt.Errorf("shell syntax %q", string(c))
		default:
			cur.WriteByte(c)
			word, i = true, i+1
		}
	}
	if word {
		out = append(out, cur.String())
	}
	if len(out) == 0 {
		return nil, errors.New("empty")
	}
	return out, nil
}

// tomlCompatible is v with JSON numbers as TOML numbers; null has no TOML
// form.
func tomlCompatible(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, errors.New("null has no TOML form")
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, nil
		}
		f, err := x.Float64()
		if err != nil {
			return nil, errors.New("a number has no TOML form")
		}
		return f, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			c, err := tomlCompatible(e)
			if err != nil {
				return nil, err
			}
			out[k] = c
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			c, err := tomlCompatible(e)
			if err != nil {
				return nil, err
			}
			out[i] = c
		}
		return out, nil
	}
	return v, nil
}

// secretNames are the environment variables to export instead of the
// literal secrets of it (names only, never a value).
func secretNames(it Item) []string {
	var out []string
	add := func(n string) {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	id := envName(it.Ref.ID)
	if it.Ref.Kind == KindSetting {
		var walk func(v any, inCreds bool, key string)
		walk = func(v any, inCreds bool, key string) {
			switch x := v.(type) {
			case map[string]any:
				for _, k := range sortedKeys(x) {
					lk := strings.ToLower(k)
					walk(x[k], inCreds || lk == "env" || lk == "headers", k)
				}
			case []any:
				for _, el := range x {
					walk(el, inCreds, key)
				}
			case string:
				if index.Redact(x) != x || inCreds && x != "" && literalIsSecret(key, x) {
					add(envName(key))
				}
			case int64, float64:
				if inCreds && literalIsSecret(key, fmt.Sprint(x)) {
					add(envName(key))
				}
			}
		}
		top := strings.ToLower(it.Ref.ID)
		walk(it.Setting, top == "env" || top == "headers", it.Ref.ID)
		return out
	}
	for _, k := range sortedKeys(it.Env) {
		if v := it.Env[k]; !v.IsRef() && v.Literal != "" && literalIsSecret(k, v.Literal) {
			add(envName(k))
		}
	}
	for _, k := range sortedKeys(it.Headers) {
		if v := it.Headers[k]; !v.IsRef() && v.Literal != "" && literalIsSecret(k, v.Literal) {
			if strings.EqualFold(k, "Authorization") {
				add(id + "_TOKEN")
			} else {
				add(envName(k))
			}
		}
	}
	if len(CheckLiteralSecrets(it)) > 0 && len(out) == 0 {
		add(id + "_TOKEN")
	}
	return out
}

// maskSecrets is v with every string that holds a literal secret (by the
// rules of the literal-secret check) replaced, for showing.
func maskSecrets(v any, inCreds bool, key string) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			lk := strings.ToLower(k)
			out[k] = maskSecrets(e, inCreds || lk == "env" || lk == "headers", k)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = maskSecrets(e, inCreds, key)
		}
		return out
	case string:
		if index.Redact(x) != x || inCreds && x != "" && literalIsSecret(key, x) {
			return "[literal secret: export " + envName(key) + "]"
		}
	case json.Number:
		if inCreds && literalIsSecret(key, string(x)) {
			return "[literal secret: export " + envName(key) + "]"
		}
	}
	return v
}

// wrapperDetail says why an MCP server with references is not adopted and
// how to manage it by hand.
func wrapperDetail(it Item) string {
	if it.Command == "" {
		return "its header references need native env expansion, which is not verified for this tool (cairn config doctor); " +
			"cairn cannot write it here, so leave it to the tool"
	}
	var names []string
	for _, k := range sortedKeys(it.Env) {
		if it.Env[k].IsRef() {
			names = append(names, it.Env[k].Env)
		}
	}
	ex := "NAME"
	if len(names) > 0 {
		ex = names[0]
	}
	return fmt.Sprintf("its env references (%s) need the cairn config exec wrapper here, so adopting it as it is would change the tool's file; "+
		"to manage it, add [mcp.%s] to hub.toml with command, args and env = { %s = { env = %q } }, then run cairn config apply (it is rewritten as the wrapper after approval)",
		strings.Join(names, ", "), it.Ref.ID, ex, ex)
}
