package confighub

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/internal/fsx"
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
// target-shaped value (NeedsRefs while references cannot be rendered yet);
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

// NeedsRefs marks an entry whose env or headers hold references: its value
// is rendered once references are (wrapper or native expansion); until then
// the plan shows it pending and never writes it. Keys are "env.<NAME>" and
// "headers.<Name>", never values.
type NeedsRefs struct{ Keys []string }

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

// refKeys lists the env and headers keys that hold references.
func refKeys(it Item) []string {
	var out []string
	for _, k := range sortedKeys(it.Env) {
		if it.Env[k].IsRef() {
			out = append(out, "env."+k)
		}
	}
	for _, k := range sortedKeys(it.Headers) {
		if it.Headers[k].IsRef() {
			out = append(out, "headers."+k)
		}
	}
	return out
}

func literals(m map[string]Value) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v.Literal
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

// renderValue is an entry's target-shaped value. An item with references
// yields NeedsRefs: no value of a reference is ever looked up here. A
// field the target's shape has no spec-listed key for makes the item
// unsupported there: unsup names the field, never its value.
func renderValue(it Item, t Target) (v any, unsup string) {
	switch it.Ref.Kind {
	case KindSetting:
		return it.Setting, ""
	case KindPlugin:
		v := map[string]any{"source": it.PluginSource}
		if it.Marketplace != "" {
			v["marketplace"] = it.Marketplace
		}
		return v, ""
	case KindHook:
		switch t.Shape {
		case "claude-hook":
			return map[string]any{
				"matcher": it.Matcher,
				"hooks":   []any{map[string]any{"type": "command", "command": shellJoin(it.Argv)}},
			}, ""
		default: // agy-hook (U, disabled) and unknown shapes: argv as an array, no shell
			v := map[string]any{"event": it.Event, "command": strSlice(it.Argv)}
			if it.Matcher != "" {
				v["matcher"] = it.Matcher
			}
			return v, ""
		}
	case KindMCP:
		if why := mcpUnsupported(it, t.Shape); why != "" {
			return nil, why
		}
		if keys := refKeys(it); len(keys) > 0 {
			return NeedsRefs{Keys: keys}, ""
		}
		return mcpValue(it, t.Shape), ""
	}
	return nil, ""
}

// mcpUnsupported names a field of it that the shape has no key for in spec
// section 7. Codex lists command, args, url and, for references only,
// env_vars and bearer_token_env_var; agy lists command, args, env and
// serverUrl.
func mcpUnsupported(it Item, shape string) string {
	switch shape {
	case "codex-mcp":
		for _, k := range sortedKeys(it.Env) {
			if !it.Env[k].IsRef() {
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

func mcpValue(it Item, shape string) map[string]any {
	v := map[string]any{}
	set := func(k string, x any, keep bool) {
		switch y := x.(type) {
		case []string:
			if len(y) > 0 || keep {
				v[k] = strSlice(y)
			}
		case map[string]Value:
			if len(y) > 0 || keep {
				v[k] = literals(y)
			}
		case string:
			if y != "" {
				v[k] = y
			}
		}
	}
	stdio := it.Command != ""
	switch shape {
	case "claude-mcp":
		if stdio {
			v["type"] = "stdio"
			set("command", it.Command, false)
			set("args", it.Args, true)
			set("env", it.Env, true)
		} else {
			v["type"] = "http"
			set("url", it.URL, false)
			set("headers", it.Headers, true)
		}
	case "codex-mcp": // env and headers: references only (Task 11), see mcpUnsupported
		if stdio {
			set("command", it.Command, false)
			set("args", it.Args, false)
		} else {
			set("url", it.URL, false)
		}
	case "agy-mcp": // headers: none listed, see mcpUnsupported
		if stdio {
			set("command", it.Command, false)
			set("args", it.Args, false)
			set("env", it.Env, false)
		} else {
			set("serverUrl", it.URL, false)
		}
	default:
		set("command", it.Command, false)
		set("args", it.Args, false)
		set("env", it.Env, false)
		set("url", it.URL, false)
		set("headers", it.Headers, false)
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
