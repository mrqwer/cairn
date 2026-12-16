package confighub

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

// Markers of a managed Markdown block and the header of files cairn
// creates (spec 8.1).
const (
	BeginMarker = mdblock.BeginMarker
	EndMarker   = mdblock.EndMarker
	HeaderText  = "managed by cairn: edit the hub, then cairn config apply"
)

// SectionMarker heads one section of a managed block.
func SectionMarker(id string) string { return "<!-- cairn:section " + id + " -->" }

// Limits of rendered output and skill directories (spec 14).
const (
	maxRendered    = 1 << 20
	maxSkillFiles  = 200
	maxSkillBytes  = 4 << 20
	maxSkillDepth  = 4
	foldedRuleSect = "rule."
)

// Desired is what one target should hold. Bytes is a whole file or a
// Markdown block (markers included); for a block, Block is true and Inner
// is the text between the marker lines (what mdblock.Put takes; write it
// with PutBlock, never by passing Bytes to Put). Value is an entry's
// target-shaped value (references as names or the exec wrapper, never a
// value);
// Dir the files of a skill directory by slash-separated relative name.
// Exists is false when nothing is rendered (unsupported, disabled,
// unresolved).
type Desired struct {
	Resolved Resolved
	Bytes    []byte
	Inner    []byte
	Block    bool
	Value    any
	Dir      map[string][]byte
	Exists   bool
}

// PutBlock writes d's managed block into doc with mdblock.Put and returns
// what Put added outside the block (keep it with the ownership record for
// mdblock.Remove). d must be a rendered block; the bytes of the block in
// the result are d.Bytes in doc's line endings.
func PutBlock(doc []byte, d Desired) ([]byte, mdblock.Sep, error) {
	if !d.Block || !d.Exists {
		return nil, mdblock.Sep{}, errors.New("not a rendered Markdown block")
	}
	return mdblock.Put(doc, d.Inner)
}

// section is one context or folded rule section of a block.
type section struct {
	id    string
	order int
	body  []byte
	rule  bool
}

// renderBlock joins the sections, contexts first, each group in (order,
// id) order, between the begin and end markers; it returns the block and
// the text between its marker lines.
func renderBlock(secs []section) (block, inner []byte) {
	sort.SliceStable(secs, func(i, j int) bool {
		a, b := secs[i], secs[j]
		if a.rule != b.rule {
			return !a.rule
		}
		if a.order != b.order {
			return a.order < b.order
		}
		return a.id < b.id
	})
	inner = blockInner(secs)
	block = make([]byte, 0, len(BeginMarker)+len(EndMarker)+2+len(inner))
	block = append(append(block, BeginMarker+"\n"...), inner...)
	return append(block, EndMarker+"\n"...), inner
}

// blockInner is the text between the markers: each section's marker line
// and body.
func blockInner(secs []section) []byte {
	var b bytes.Buffer
	for _, s := range secs {
		b.WriteString(SectionMarker(s.id) + "\n")
		b.Write(textBody(s.body))
	}
	return b.Bytes()
}

// textBody is normalized text ending in exactly one newline (empty stays
// empty).
func textBody(b []byte) []byte {
	b = bytes.TrimRight(Normalize(b), "\n")
	if len(b) == 0 {
		return nil
	}
	return append(append([]byte(nil), b...), '\n')
}

// appliesTo is the line a rule's path globs become where the target has no
// frontmatter for them.
func appliesTo(paths []string) string {
	q := make([]string, len(paths))
	for i, p := range paths {
		q[i] = "`" + p + "`"
	}
	return "Applies to files matching: " + strings.Join(q, ", ") + "\n\n"
}

// splitFrontmatter returns a leading "---" frontmatter (with its closing
// line) and the rest; fm is nil when there is none.
func splitFrontmatter(b []byte) (fm, rest []byte) {
	if !bytes.HasPrefix(b, []byte("---\n")) {
		return nil, b
	}
	i := 4
	for i <= len(b) {
		j := bytes.IndexByte(b[i:], '\n')
		line := b[i:]
		next := len(b)
		if j >= 0 {
			line, next = b[i:i+j], i+j+1
		}
		if string(bytes.TrimRight(line, " \t")) == "---" {
			return b[:next], b[next:]
		}
		if j < 0 {
			break
		}
		i = next
	}
	return nil, b
}

// headerFor is the managed-by line for a created file, by extension: an
// HTML comment in Markdown, "--" in Lua, none in JSON, "#" elsewhere (tmux,
// TOML, shell).
func headerFor(rel string) string {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".md", ".markdown":
		return "<!-- " + HeaderText + " -->\n"
	case ".lua":
		return "-- " + HeaderText + "\n"
	case ".json":
		return ""
	}
	return "# " + HeaderText + "\n"
}

// withHeader puts header after a frontmatter, else first.
func withHeader(body []byte, header string) []byte {
	fm, rest := splitFrontmatter(body)
	out := append([]byte(nil), fm...)
	out = append(out, header...)
	return append(out, rest...)
}

// renderFile is a created Markdown or raw file: the header, a rule's path
// globs as `paths:` frontmatter (shape claude-rule) or as an "Applies to"
// line, then the body. warn is set when the globs cannot take effect.
func renderFile(it Item, t Target, tool, rel string, body []byte) (out []byte, warn string) {
	body = textBody(body)
	if it.Ref.Kind == KindRule && len(it.Paths) > 0 {
		fm, rest := splitFrontmatter(body)
		switch {
		case t.Shape == "claude-rule" && fm != nil:
			warn = fmt.Sprintf("%s@%s: the rule file has its own frontmatter, so its paths are not added; put paths: into that frontmatter", it.Ref, tool)
		case t.Shape == "claude-rule":
			var b strings.Builder
			b.WriteString("---\npaths:\n")
			for _, p := range it.Paths {
				b.WriteString("  - " + strconv.Quote(p) + "\n")
			}
			b.WriteString("---\n")
			body = append([]byte(b.String()), body...)
		default:
			body = append(append(append([]byte(nil), fm...), appliesTo(it.Paths)...), rest...)
			warn = widenWarning(it, tool)
		}
	}
	return withHeader(body, headerFor(rel)), warn
}

// widenWarning says that a rule's globs become prose: the tool has no
// verified path scoping, so the rule applies to every file.
func widenWarning(it Item, tool string) string {
	return fmt.Sprintf("%s@%s: %s has no verified path scoping; the rule applies to every file (its paths are written as an \"Applies to\" line)", it.Ref, tool, tool)
}

// renderSkill adds the header to SKILL.md (after its frontmatter); other
// files are copied verbatim.
func renderSkill(src map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(src))
	for n, b := range src {
		if n == "SKILL.md" {
			b = withHeader(Normalize(b), headerFor(n))
		}
		out[n] = b
	}
	return out
}

func argvOf(it Item) []any {
	if it.Ref.Kind == KindHook {
		return strSlice(it.Argv)
	}
	if it.Command == "" {
		return nil
	}
	return strSlice(append([]string{it.Command}, it.Args...))
}

func strSlice(s []string) []any {
	out := make([]any, len(s))
	for i, x := range s {
		out[i] = x
	}
	return out
}

// renderValue is an entry's target-shaped value. A reference is rendered
// as the variable's name where the target expands it (EnvRefs "native"),
// else the server is rendered as the exec wrapper; no value of a reference
// is ever looked up here. A field the target's shape has no spec-listed
// key for makes the item unsupported there: unsup names the field, never
// its value. err is a rendering that cannot be computed (the cairn binary
// the wrapper names is not found).
func renderValue(it Item, t Target, tool string) (v any, unsup string, err error) {
	switch it.Ref.Kind {
	case KindSetting:
		return it.Setting, "", nil
	case KindPlugin:
		v := map[string]any{"source": it.PluginSource}
		if it.Marketplace != "" {
			v["marketplace"] = it.Marketplace
		}
		return v, "", nil
	case KindHook:
		switch t.Shape {
		case "claude-hook":
			return map[string]any{
				"matcher": it.Matcher,
				"hooks":   []any{map[string]any{"type": "command", "command": shellJoin(it.Argv)}},
			}, "", nil
		default: // agy-hook (U, disabled) and unknown shapes: argv as an array, no shell
			v := map[string]any{"event": it.Event, "command": strSlice(it.Argv)}
			if it.Matcher != "" {
				v["matcher"] = it.Matcher
			}
			return v, "", nil
		}
	case KindMCP:
		return renderMCP(it, t, tool)
	}
	return nil, "", nil
}

// UnsupportedHTTPRef is why an http server whose headers hold a reference
// the target cannot expand is not rendered there.
const UnsupportedHTTPRef = "no target format can carry a secret command for an http server; use an env reference on a tool that expands it"

// refMode is how an MCP server's references reach the target: "" (none),
// "native" (the target expands the variable by name) or "wrapper" (cairn
// config exec resolves them at launch). A stdio server's references are
// its env, an http server's its headers.
func refMode(it Item, t Target) string {
	vals := it.Headers
	if it.Command != "" {
		vals = it.Env
	}
	has, cmd := false, false
	for _, v := range vals {
		if v.IsRef() {
			has = true
			cmd = cmd || len(v.SecretCmd) > 0
		}
	}
	switch {
	case !has:
		return ""
	case t.EnvRefs == "native" && !cmd && nativeExpands(it, t.Shape):
		return "native"
	}
	return "wrapper"
}

// nativeExpands reports whether the shape can name every reference of a
// stdio server's env: Codex passes a variable through only under its own
// name (env_vars) and without a prefix.
func nativeExpands(it Item, shape string) bool {
	switch shape {
	case "claude-mcp", "agy-mcp":
		return true
	case "codex-mcp":
		if it.Command == "" {
			return true // headers: mcpUnsupported decides
		}
		for k, v := range it.Env {
			if v.IsRef() && (v.Env != k || v.Prefix != "") {
				return false
			}
		}
		return true
	}
	return false
}

func renderMCP(it Item, t Target, tool string) (any, string, error) {
	mode := refMode(it, t)
	switch {
	case mode == "wrapper" && it.Command == "":
		return nil, t.Shape + ": " + UnsupportedHTTPRef, nil
	case mode == "wrapper":
		bin, err := cairnPath()
		if err != nil {
			return nil, "", fmt.Errorf("cannot find the cairn binary for the exec wrapper: %s", safeMsg(err))
		}
		return mcpWrapper(it, t.Shape, bin, tool), "", nil
	}
	if why := mcpUnsupported(it, t.Shape); why != "" {
		return nil, why, nil
	}
	return mcpValue(it, t.Shape), "", nil
}

// mcpUnsupported names a field of it that the shape has no key for in spec
// section 7. Codex lists command, args, url and, for references only,
// env_vars and bearer_token_env_var; agy lists command, args, env and
// serverUrl.
func mcpUnsupported(it Item, shape string) string {
	switch shape {
	case "codex-mcp":
		for _, k := range sortedKeys(it.Env) {
			if it.Command != "" && !it.Env[k].IsRef() {
				return "codex-mcp: a literal env value has no key in spec section 7 (it lists env_vars, names of references only); use a reference"
			}
		}
		for _, k := range sortedKeys(it.Headers) {
			v := it.Headers[k]
			if !strings.EqualFold(k, "Authorization") || v.Env == "" || v.Prefix != "Bearer " {
				return "codex-mcp: headers have no key in spec section 7 besides bearer_token_env_var for Authorization = { env = NAME, prefix = \"Bearer \" }"
			}
		}
	case "agy-mcp":
		if len(it.Headers) > 0 {
			return "agy-mcp: headers have no key in spec section 7 (it lists command, args, env and serverUrl)"
		}
	}
	return ""
}

// nativeRef is a reference as a target that expands variables reads it:
// the prefix, then ${NAME}.
func nativeRef(v Value) string { return v.Prefix + "${" + v.Env + "}" }

// expanded is env or headers with each reference as ${NAME} (only called
// when every reference there is an env reference).
func expanded(m map[string]Value) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if v.IsRef() {
			out[k] = nativeRef(v)
		} else {
			out[k] = v.Literal
		}
	}
	return out
}

// literalsOnly is env without its references (the wrapper resolves them).
func literalsOnly(m map[string]Value) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if !v.IsRef() {
			out[k] = v.Literal
		}
	}
	return out
}

// refNames lists the variable names of the references of m, sorted.
func refNames(m map[string]Value) []any {
	var names []string
	for _, v := range m {
		if v.Env != "" {
			names = append(names, v.Env)
		}
	}
	sort.Strings(names)
	return strSlice(slices.Compact(names))
}

// mcpValue is the server without the wrapper: literals as they are and
// env references by name (nothing else reaches it, see refMode).
func mcpValue(it Item, shape string) map[string]any {
	v := map[string]any{}
	stdio := it.Command != ""
	setList := func(k string, x []string, keep bool) {
		if len(x) > 0 || keep {
			v[k] = strSlice(x)
		}
	}
	setMap := func(k string, m map[string]Value, keep bool) {
		if len(m) > 0 || keep {
			v[k] = expanded(m)
		}
	}
	setStr := func(k, x string) {
		if x != "" {
			v[k] = x
		}
	}
	switch shape {
	case "claude-mcp":
		if stdio {
			v["type"] = "stdio"
			setStr("command", it.Command)
			setList("args", it.Args, true)
			setMap("env", it.Env, true)
		} else {
			v["type"] = "http"
			setStr("url", it.URL)
			setMap("headers", it.Headers, true)
		}
	case "codex-mcp": // env and headers: references by name only, see mcpUnsupported
		if stdio {
			setStr("command", it.Command)
			setList("args", it.Args, false)
			if names := refNames(it.Env); len(names) > 0 {
				v["env_vars"] = names
			}
		} else {
			setStr("url", it.URL)
			for k, h := range it.Headers {
				if strings.EqualFold(k, "Authorization") {
					v["bearer_token_env_var"] = h.Env
				}
			}
		}
	case "agy-mcp": // headers: none listed, see mcpUnsupported
		if stdio {
			setStr("command", it.Command)
			setList("args", it.Args, false)
			setMap("env", it.Env, false)
		} else {
			setStr("serverUrl", it.URL)
		}
	default:
		setStr("command", it.Command)
		setList("args", it.Args, false)
		setMap("env", it.Env, false)
		setStr("url", it.URL)
		setMap("headers", it.Headers, false)
	}
	return v
}

// WrapperPassEnv is the environment cairn config exec needs beyond the
// referenced variables, passed through by a tool that clears a server's
// environment (Codex env_vars): where the hub, the state and the tools'
// config directories live (the wrapper's trust check resolves the target
// the way apply did), and the
// agent sockets a secret command (pass, gpg, ssh, a keyring) talks to.
var WrapperPassEnv = []string{
	"HOME", "PATH", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR",
	"SSH_AUTH_SOCK", "GNUPGHOME", "GPG_AGENT_INFO", "DBUS_SESSION_BUS_ADDRESS", "PASSWORD_STORE_DIR",
}

// wrapperEnvVars is the referenced variable names, then WrapperPassEnv,
// each once.
func wrapperEnvVars(it Item) []any {
	names := refNames(it.Env)
	for _, n := range WrapperPassEnv {
		if !slices.Contains(names, any(n)) {
			names = append(names, n)
		}
	}
	return names
}

// mcpWrapper is a stdio server rendered as cairn config exec: the command
// is the cairn binary, the args name the item and the server's argv, and
// env holds the non-secret literals only (the wrapper sets every value).
func mcpWrapper(it Item, shape, bin, tool string) map[string]any {
	v := map[string]any{"command": bin, "args": strSlice(wrapperArgs(it, tool))}
	lit := literalsOnly(it.Env)
	switch shape {
	case "claude-mcp":
		v["type"] = "stdio"
		v["env"] = lit
	case "codex-mcp":
		// No env key (the wrapper sets the literals too), but Codex starts
		// a server with a cleared environment: env_vars passes through the
		// referenced variables and what the wrapper itself needs to find
		// the hub and run a secret command.
		v["env_vars"] = wrapperEnvVars(it)
	default:
		if len(lit) > 0 {
			v["env"] = lit
		}
	}
	return v
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellJoin quotes argv for a tool that runs its hook command through a
// shell: single quotes, an embedded ' as '\”.
func shellJoin(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		if shellSafe.MatchString(a) {
			q[i] = a
			continue
		}
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}

// RenderTrustValue is the canonical JSON that trust approves for an
// executable item: argv, env and header names with what each refers to
// (a variable name, a secret command, or the hash of a non-secret
// literal), url, event, matcher, plugin source and marketplace, the target
// path and key, and the hash of rendered content or setting value. No
// value of a reference and no literal value appears in it.
func RenderTrustValue(it Item, r Resolved, d Desired) []byte {
	m := map[string]any{"item": it.Ref.String(), "target": r.Abs}
	put := func(k string, v any) {
		switch x := v.(type) {
		case string:
			if x != "" {
				m[k] = x
			}
		case []any:
			if len(x) > 0 {
				m[k] = x
			}
		case map[string]any:
			if len(x) > 0 {
				m[k] = x
			}
		}
	}
	put("tool", r.Tool)
	put("key", r.Key)
	put("argv", argvOf(it))
	put("env", trustValues(it.Env))
	put("headers", trustValues(it.Headers))
	put("url", it.URL)
	put("event", it.Event)
	put("matcher", it.Matcher)
	put("plugin_source", it.PluginSource)
	put("marketplace", it.Marketplace)
	if it.Ref.Kind == KindSetting {
		put("value", ValueHash(it.Setting))
	}
	// The descriptor fields that decide how and where it is written and
	// what a native target runs: a descriptor override that changes them
	// needs a new approval.
	put("descriptor", descriptorTrust(r))
	if d.Value != nil {
		// What is written, so a renderer that maps the same fields to
		// another executable value needs a new approval; the exec wrapper's
		// binary path is left out (an upgrade that moves cairn keeps it).
		put("rendered", ValueHash(trustRendered(d.Value)))
	}
	switch {
	case d.Dir != nil:
		put("content", DirHash(d.Dir))
	case d.Bytes != nil:
		put("content", ContentHash(d.Bytes))
	}
	b, err := CanonicalJSON(m)
	if err != nil {
		return nil
	}
	return b
}

// descriptorTrust is the part of r's target (and, for a native target,
// the binary) that trust covers; empty fields are left out.
func descriptorTrust(r Resolved) map[string]any {
	t := r.Target
	m := map[string]any{}
	str := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	list := func(k string, v []string) {
		if len(v) > 0 {
			a := make([]any, len(v))
			for i, s := range v {
				a[i] = s
			}
			m[k] = a
		}
	}
	str("format", t.Format)
	str("ownership", t.Ownership)
	str("shape", t.Shape)
	str("env_refs", t.EnvRefs)
	str("key", t.Key)
	if t.Ownership == "native" {
		str("binary", r.Binary)
		list("add", t.Add)
		list("remove", t.Remove)
		list("enable", t.Enable)
		str("read_back", t.ReadBack.Base+"/"+t.ReadBack.Path+"#"+t.ReadBack.Key)
	}
	return m
}

// trustRendered is a rendered entry value with the exec wrapper's binary
// path (command of a value whose args start config exec) replaced by a
// fixed name.
func trustRendered(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	args, _ := m["args"].([]any)
	if len(args) < 2 || args[0] != "config" || args[1] != "exec" {
		return v
	}
	out := make(map[string]any, len(m))
	for k, x := range m {
		out[k] = x
	}
	out["command"] = "cairn"
	return out
}

func trustValues(vals map[string]Value) map[string]any {
	out := map[string]any{}
	for k, v := range vals {
		switch {
		case v.Env != "":
			out[k] = map[string]any{"env": v.Env, "prefix": v.Prefix}
		case len(v.SecretCmd) > 0:
			out[k] = map[string]any{"secret_cmd": strSlice(v.SecretCmd), "prefix": v.Prefix}
		default:
			out[k] = map[string]any{"literal": ContentHash([]byte(v.Literal))}
		}
	}
	return out
}

// errTreeLimit is a directory over the skill limits.
var errTreeLimit = errors.New("over the skill directory limits (200 files, 4 MiB, depth 4)")

// readTree reads every regular file below base/rel without following any
// symlink: a symlink is fsx.ErrSymlink, another non-regular entry
// fsx.ErrUnsafePath, the limits errTreeLimit. A missing rel is
// fs.ErrNotExist.
func readTree(base, rel string) (map[string][]byte, error) {
	out := map[string][]byte{}
	total := 0
	var walk func(sub string, depth int) error
	walk = func(sub string, depth int) error {
		if depth > maxSkillDepth {
			return errTreeLimit
		}
		ents, err := fsx.Root{}.ReadDirBeneath(base, path.Join(rel, sub))
		if err != nil {
			return err
		}
		for _, ent := range ents {
			name := path.Join(sub, ent.Name())
			switch t := ent.Type(); {
			case t&fs.ModeSymlink != 0:
				return fmt.Errorf("%w: %s", fsx.ErrSymlink, name)
			case t.IsDir():
				if err := walk(name, depth+1); err != nil {
					return err
				}
			case t.IsRegular():
				if len(out) >= maxSkillFiles {
					return errTreeLimit
				}
				data, _, err := fsx.Root{}.ReadFileBeneath(base, path.Join(rel, name), int64(maxSkillBytes-total))
				if errors.Is(err, fsx.ErrTooLarge) {
					return errTreeLimit
				}
				if err != nil {
					return err
				}
				total += len(data)
				out[name] = data
			default:
				return fmt.Errorf("%w: %s is not a regular file", fsx.ErrUnsafePath, name)
			}
		}
		return nil
	}
	if err := walk("", 1); err != nil {
		return nil, err
	}
	return out, nil
}

// sameTree compares two directories byte for byte: skill files are owned
// whole and may be binary, so no line-ending normalisation applies.
func sameTree(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for n, x := range a {
		y, ok := b[n]
		if !ok || !bytes.Equal(x, y) {
			return false
		}
	}
	return true
}
