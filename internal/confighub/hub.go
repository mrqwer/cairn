package confighub

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Item kinds. Portable kinds are rendered into every chosen tool; the
// per-tool kinds name their tool in the reference.
const (
	KindContext = "context"
	KindRule    = "rule"
	KindMCP     = "mcp"
	KindSkill   = "skill"
	KindCommand = "command"
	KindAgent   = "agent"
	KindHook    = "hook"
	KindSetting = "setting"
	KindPlugin  = "plugin"
	KindSnippet = "snippet"
)

// Limits and file names.
const (
	maxItems    = 2000
	maxHubFile  = 8 << 20
	maxSkillMD  = 1 << 20
	hubFileName = "hub.toml"
)

var kinds = []string{KindContext, KindRule, KindMCP, KindSkill, KindCommand, KindAgent,
	KindHook, KindSetting, KindPlugin, KindSnippet}

// IsPerTool reports whether items of kind name their tool (hook, setting,
// plugin, snippet).
func IsPerTool(kind string) bool {
	switch kind {
	case KindHook, KindSetting, KindPlugin, KindSnippet:
		return true
	}
	return false
}

var (
	idRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	toolRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	keyRe     = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ValidID reports whether s is an item id: [a-z0-9][a-z0-9_-]{0,63}.
func ValidID(s string) bool { return idRe.MatchString(s) }

// Ref names one item: mcp.github, hook.claude.notify,
// setting.claude.statusLine.
type Ref struct{ Kind, Tool, ID string }

// String is the dotted form of r.
func (r Ref) String() string {
	if IsPerTool(r.Kind) {
		return r.Kind + "." + r.Tool + "." + r.ID
	}
	return r.Kind + "." + r.ID
}

// ParseRef parses the dotted form of a Ref and validates every part.
func ParseRef(s string) (Ref, error) {
	parts := strings.Split(s, ".")
	if len(parts) < 2 || !slices.Contains(kinds, parts[0]) {
		return Ref{}, fmt.Errorf("invalid reference %q: want kind.id or kind.tool.id", s)
	}
	r := Ref{Kind: parts[0]}
	if IsPerTool(r.Kind) {
		if len(parts) != 3 || !toolRe.MatchString(parts[1]) {
			return Ref{}, fmt.Errorf("invalid reference %q: want %s.<tool>.<id>", s, r.Kind)
		}
		r.Tool, r.ID = parts[1], parts[2]
	} else {
		if len(parts) != 2 {
			return Ref{}, fmt.Errorf("invalid reference %q: want %s.<id>", s, r.Kind)
		}
		r.ID = parts[1]
	}
	if r.Kind == KindSetting {
		if !keyRe.MatchString(r.ID) {
			return Ref{}, fmt.Errorf("invalid reference %q: setting key must match [A-Za-z0-9_-]+", s)
		}
	} else if !ValidID(r.ID) {
		return Ref{}, fmt.Errorf("invalid reference %q: id must match [a-z0-9][a-z0-9_-]{0,63}", s)
	}
	return r, nil
}

// Value is an env or header value: a literal, or a reference resolved at
// launch ({ env = "NAME" } or { secret_cmd = [argv] }, optional prefix).
type Value struct {
	Literal   string
	Env       string
	SecretCmd []string
	Prefix    string
}

// IsRef reports whether v is a reference rather than a literal.
func (v Value) IsRef() bool { return v.Env != "" || len(v.SecretCmd) > 0 }

// Item is one declared hub entry. File and Line locate its declaration;
// Body is the context, rule, command, agent or snippet file (or the skill
// directory) relative to the layer's hub directory.
type Item struct {
	Ref          Ref
	Layer, File  string
	Line         int
	Scope        string
	Tools        []string
	Disabled     bool
	Body         string
	Order        int
	Paths        []string
	Command      string
	Args         []string
	Env, Headers map[string]Value
	URL          string
	Event        string
	Matcher      string
	Argv         []string
	Setting      any
	PluginSource string
	Marketplace  string
}

// Source is "<file>:<line>" of the declaration.
func (it Item) Source() string { return fmt.Sprintf("%s:%d", it.File, it.Line) }

// Executable reports whether the item runs code and so needs trust: an mcp
// with a command, every hook, plugin and snippet, and a setting whose key
// (or a path below it) is in execKeys.
func (it Item) Executable(execKeys []string) bool {
	switch it.Ref.Kind {
	case KindMCP:
		return it.Command != ""
	case KindHook, KindPlugin, KindSnippet:
		return true
	case KindSetting:
		for _, k := range execKeys {
			if k == it.Ref.ID || strings.HasPrefix(k, it.Ref.ID+".") {
				return true
			}
		}
	}
	return false
}

// Problem is one validation finding.
type Problem struct {
	File string
	Line int
	Msg  string
	Warn bool
}

// String is "file:line: msg".
func (p Problem) String() string { return fmt.Sprintf("%s:%d: %s", p.File, p.Line, p.Msg) }

// Layer is one hub source: its name, directory and hub.toml path.
type Layer struct{ Name, Dir, File string }

// Hub is the merged result of Load. Replaced holds items that a later layer
// replaced or disabled.
type Hub struct {
	Env      Env
	Layers   []Layer
	Items    []Item
	Replaced []Item
}

// Load reads the user layer and then the profile layer, validates both and
// merges them: a later layer replaces a whole item, disabled = true removes
// it. Every problem is returned; a layer with a syntax error contributes no
// items.
func Load(e Env) (Hub, []Problem) {
	h := Hub{Env: e}
	var ps []Problem
	layers := []Layer{{Name: "user", Dir: filepath.Join(e.XDG.Config, "hub")}}
	if e.Profile != "" {
		if e.Profile != filepath.Base(e.Profile) || e.Profile == "." || e.Profile == ".." {
			ps = append(ps, Problem{File: hubFileName, Line: 1, Msg: fmt.Sprintf("invalid profile name %q", e.Profile)})
		} else {
			layers = append(layers, Layer{Name: "profile", Dir: filepath.Join(e.XDG.Config, "profiles", e.Profile, "hub")})
		}
	}
	cur := map[string]Item{}
	for _, l := range layers {
		l.File = filepath.Join(l.Dir, hubFileName)
		h.Layers = append(h.Layers, l)
		items, lps := loadLayer(e, l)
		ps = append(ps, lps...)
		for _, it := range items {
			key := it.Ref.String()
			if old, ok := cur[key]; ok {
				h.Replaced = append(h.Replaced, old)
			}
			if it.Disabled {
				delete(cur, key)
				continue
			}
			cur[key] = it
		}
	}
	for _, k := range sortedKeys(cur) {
		h.Items = append(h.Items, cur[k])
	}
	if len(h.Items) > maxItems {
		ps = append(ps, Problem{File: hubFileName, Line: 1, Msg: fmt.Sprintf("hub holds %d items; the limit is %d", len(h.Items), maxItems)})
	}
	return h, ps
}

// label is the file name shown in problems and Item.File.
func (l Layer) label() string {
	if l.Name == "user" {
		return hubFileName
	}
	return l.Name + "/" + hubFileName
}

// rawItem is the union of the fields of every kind; strict decoding refuses
// unknown ones.
type rawItem struct {
	File        string         `toml:"file"`
	Tools       []string       `toml:"tools"`
	Order       int            `toml:"order"`
	Disabled    bool           `toml:"disabled"`
	Paths       []string       `toml:"paths"`
	Command     any            `toml:"command"`
	Args        []string       `toml:"args"`
	Env         map[string]any `toml:"env"`
	Headers     map[string]any `toml:"headers"`
	URL         string         `toml:"url"`
	Event       string         `toml:"event"`
	Matcher     string         `toml:"matcher"`
	Source      string         `toml:"source"`
	Marketplace string         `toml:"marketplace"`
}

type rawFile struct {
	Version int                           `toml:"version"`
	Context map[string]rawItem            `toml:"context"`
	Rule    map[string]rawItem            `toml:"rule"`
	MCP     map[string]rawItem            `toml:"mcp"`
	Skill   map[string]rawItem            `toml:"skill"`
	Command map[string]rawItem            `toml:"command"`
	Agent   map[string]rawItem            `toml:"agent"`
	Hook    map[string]map[string]rawItem `toml:"hook"`
	Plugin  map[string]map[string]rawItem `toml:"plugin"`
	Snippet map[string]map[string]rawItem `toml:"snippet"`
	Setting map[string]map[string]any     `toml:"setting"`
}

type layerCtx struct {
	e      Env
	l      Layer
	label  string
	pos    positions
	ps     []Problem
	nItems int
}

func (c *layerCtx) problem(line int, format string, a ...any) {
	if line < 1 {
		line = 1
	}
	c.ps = append(c.ps, Problem{File: c.label, Line: line, Msg: fmt.Sprintf(format, a...)})
}

func loadLayer(e Env, l Layer) ([]Item, []Problem) {
	c := &layerCtx{e: e, l: l, label: l.label()}
	data, err := readLimited(l.File)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		c.problem(1, "cannot read hub file: %v", errors.Unwrap(err))
		return nil, c.ps
	}
	c.pos = scanPositions(string(data))

	var top map[string]any
	if err := toml.Unmarshal(data, &top); err != nil {
		c.decodeProblem(err)
		return nil, c.ps
	}
	unknown := map[string]bool{}
	for k := range top {
		if k != "version" && !slices.Contains(kinds, k) {
			unknown[k] = true
			c.problem(c.pos.first(k), "unknown kind %q (known: %s)", k, strings.Join(kinds, ", "))
		}
	}

	var raw rawFile
	dec := toml.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		var sm *toml.StrictMissingError
		if errors.As(err, &sm) {
			for i := range sm.Errors {
				de := &sm.Errors[i]
				key := de.Key()
				if len(key) > 0 && unknown[key[0]] {
					continue
				}
				line, _ := de.Position()
				c.problem(line, "unknown key %q in [%s]", key[len(key)-1], strings.Join(key[:len(key)-1], "."))
			}
		} else {
			c.decodeProblem(err)
			return nil, c.ps
		}
	}
	if _, ok := top["version"]; !ok || raw.Version != 1 {
		c.problem(c.pos.first("version"), "version must be 1")
	}

	count := len(raw.Context) + len(raw.Rule) + len(raw.MCP) + len(raw.Skill) + len(raw.Command) + len(raw.Agent)
	for _, m := range []map[string]map[string]rawItem{raw.Hook, raw.Plugin, raw.Snippet} {
		for _, in := range m {
			count += len(in)
		}
	}
	for _, in := range raw.Setting {
		count += len(in)
	}
	if count > maxItems {
		c.problem(1, "hub holds %d items; the limit is %d", count, maxItems)
		return nil, c.ps
	}

	var items []Item
	add := func(kind, tool, id string, r rawItem) {
		if it, ok := c.build(kind, tool, id, r); ok {
			items = append(items, it)
		}
	}
	for _, kv := range []struct {
		kind string
		m    map[string]rawItem
	}{{KindContext, raw.Context}, {KindRule, raw.Rule}, {KindMCP, raw.MCP}, {KindSkill, raw.Skill},
		{KindCommand, raw.Command}, {KindAgent, raw.Agent}} {
		for _, id := range sortedKeys(kv.m) {
			add(kv.kind, "", id, kv.m[id])
		}
	}
	for _, kv := range []struct {
		kind string
		m    map[string]map[string]rawItem
	}{{KindHook, raw.Hook}, {KindPlugin, raw.Plugin}, {KindSnippet, raw.Snippet}} {
		for _, tool := range sortedKeys(kv.m) {
			for _, id := range sortedKeys(kv.m[tool]) {
				add(kv.kind, tool, id, kv.m[tool][id])
			}
		}
	}
	for _, tool := range sortedKeys(raw.Setting) {
		for _, key := range sortedKeys(raw.Setting[tool]) {
			if it, ok := c.buildSetting(tool, key, raw.Setting[tool][key]); ok {
				items = append(items, it)
			}
		}
	}
	return items, c.ps
}

func (c *layerCtx) decodeProblem(err error) {
	var de *toml.DecodeError
	if errors.As(err, &de) {
		line, _ := de.Position()
		c.problem(line, "%s", strings.TrimPrefix(de.Error(), "toml: "))
		return
	}
	c.problem(1, "%v", err)
}

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxHubFile+1))
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	if len(data) > maxHubFile {
		return nil, fmt.Errorf("read: %w", errors.New("hub file is larger than 8 MiB"))
	}
	return data, nil
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
