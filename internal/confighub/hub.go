package confighub

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/mrqwer/cairn/v3/internal/ui"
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
	idRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	toolRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	// keyRe never starts with "-": a key or id may reach a tool's argv.
	keyRe     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)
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
func (it Item) Source() string {
	if it.Line < 1 {
		return it.File
	}
	return fmt.Sprintf("%s:%d", it.File, it.Line)
}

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
// Control characters never reach the terminal. A Line of 0 means the line is
// not known and is left out.
func (p Problem) String() string {
	if p.Line < 1 {
		return ui.SafeLine(fmt.Sprintf("%s: %s", p.File, p.Msg))
	}
	return ui.SafeLine(fmt.Sprintf("%s:%d: %s", p.File, p.Line, p.Msg))
}

// Layer is one hub source: its name, directory and hub.toml path. Project
// is the project id of a project override or repo proposal layer (whose
// items have scope project:<id>); RepoHash is task.SetupHash of the repo
// file's bytes as read (repo layers only).
type Layer struct {
	Name, Dir, File string
	Project         string
	RepoHash        string

	// data is the repo file as read (shown whole by trust --from-repo);
	// broken marks a repo layer that had problems: its items are not the
	// whole truth, so their output is kept.
	data   []byte
	broken bool
}

// Key names the layer in ownership and trust records: "user", "profile",
// "project/<id>" or "repo/<id>".
func (l Layer) Key() string {
	if l.Project != "" {
		return l.Name + "/" + l.Project
	}
	return l.Name
}

// LayerKey is the Key of the layer the item was declared in.
func (it Item) LayerKey() string {
	if pid, ok := strings.CutPrefix(it.Scope, "project:"); ok && (it.Layer == LayerProject || it.Layer == LayerRepo) {
		return it.Layer + "/" + pid
	}
	return it.Layer
}

// Layer names beyond user and profile (spec 6).
const (
	LayerProject = "project"
	LayerRepo    = "repo"
)

// Hub is the merged result of Load. Replaced holds items that a later layer
// replaced or disabled.
type Hub struct {
	// Broken is set by Load when a layer has an error-level problem (it
	// did not parse, or an item failed validation and was left out): the
	// items are then not the whole truth, so nothing may be removed.
	Broken   bool
	Env      Env
	Layers   []Layer
	Items    []Item
	Replaced []Item
}

// Load reads the user layer and then the profile layer, validates both and
// merges them: a later layer replaces a whole item, disabled = true removes
// it. Then, per registered project, its project override
// (<Config>/hub/projects/<id>.toml) and its repo proposal (<root>/.cairn.toml
// [hub]) are merged the same way over each other; their items have scope
// project:<id> and render into the project's targets, so they never take a
// user-scope item away. Every problem is returned; a layer with a syntax
// error contributes no items. A repo layer's problems are warnings (a cloned
// repo never blocks the user's own apply); its output is then kept.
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
	for _, pr := range hubProjects(e, &ps) {
		pcur := map[string]Item{}
		for _, l := range []Layer{projectLayer(e, pr), repoLayer(pr)} {
			var items []Item
			var lps []Problem
			if l.Name == LayerRepo {
				items, lps = loadRepoLayer(e, &l)
			} else {
				items, lps = loadLayer(e, l)
			}
			h.Layers = append(h.Layers, l)
			ps = append(ps, lps...)
			for _, it := range items {
				key := it.Ref.String()
				if old, ok := pcur[key]; ok {
					h.Replaced = append(h.Replaced, old)
				}
				if it.Disabled {
					if _, own := pcur[key]; !own {
						if _, user := cur[key]; user {
							ps = append(ps, Problem{File: it.File, Line: it.Line, Warn: true, Msg: ui.SafeLine(key +
								": disabled = true only takes back this project's own item; the user item renders into the tools' global files and stays (disable it in hub.toml)")})
						}
					}
					delete(pcur, key)
					continue
				}
				pcur[key] = it
			}
		}
		for _, k := range sortedKeys(pcur) {
			h.Items = append(h.Items, pcur[k])
		}
	}
	if len(h.Items) > maxItems {
		ps = append(ps, Problem{File: hubFileName, Line: 1, Msg: fmt.Sprintf("hub holds %d items; the limit is %d", len(h.Items), maxItems)})
	}
	h.Broken = hasError(ps)
	return h, ps
}

// label is the file name shown in problems and Item.File.
func (l Layer) label() string {
	switch l.Name {
	case "user":
		return hubFileName
	case LayerProject:
		return "projects/" + l.Project + ".toml"
	case LayerRepo:
		return l.File
	}
	return l.Name + "/" + hubFileName
}

// scope is the scope of the layer's items.
func (l Layer) scope() string {
	if l.Project != "" {
		return "project:" + l.Project
	}
	return "user"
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

type layerCtx struct {
	e     Env
	l     Layer
	label string
	pos   positions
	ps    []Problem
	// reserved: see reservedSettings.
	reserved map[string]map[string]string
}

func (c *layerCtx) problem(line int, format string, a ...any) {
	if line < 0 {
		line = 0
	}
	c.ps = append(c.ps, Problem{File: c.label, Line: line, Msg: ui.SafeLine(fmt.Sprintf(format, a...))})
}

func loadLayer(e Env, l Layer) ([]Item, []Problem) {
	c := &layerCtx{e: e, l: l, label: l.label()}
	data, err := readLimited(l.File)
	if b, ok := e.hubBytes[l.File]; ok {
		data, err = b, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		// Absent is "no items"; something there that cannot be followed (a
		// dangling dotfiles link, a link to a moved directory) is an error,
		// never an empty hub.
		_, ferr := os.Lstat(l.File)
		_, dlerr := os.Lstat(l.Dir)
		_, dserr := os.Stat(l.Dir)
		if ferr == nil || dlerr == nil && dserr != nil {
			c.problem(0, "%s is a dangling symlink or cannot be followed; nothing is removed until it is fixed", ui.SafeLine(l.File))
			return nil, c.ps
		}
		return nil, nil
	}
	if err != nil {
		c.problem(0, "cannot read hub file: %s", reason(err))
		return nil, c.ps
	}
	var top map[string]any
	if err := toml.Unmarshal(data, &top); err != nil {
		c.decodeProblem(err)
		return nil, c.ps
	}
	c.pos = scanPositions(data)
	return c.items(top)
}

// items validates the decoded layer document top and builds its items.
func (c *layerCtx) items(top map[string]any) ([]Item, []Problem) {
	for _, k := range sortedKeys(top) {
		if k != "version" && !slices.Contains(kinds, k) {
			c.problem(c.pos.at(k, 0), "unknown kind %q (known: %s)", k, strings.Join(kinds, ", "))
		}
	}
	if v, ok := top["version"].(int64); !ok || v != 1 {
		c.problem(c.pos.at("version", 0), "version must be 1")
	}

	var tables []declared
	count := 0
	for _, kind := range kinds {
		raw, ok := top[kind]
		if !ok {
			continue
		}
		level := 1
		if IsPerTool(kind) {
			level = 2
		}
		count += c.collect(kind, kind, raw, level, &tables)
		if count > maxItems {
			break
		}
	}
	if count > maxItems {
		c.problem(0, "hub holds more than %d items; the limit is %d", maxItems, maxItems)
		return nil, c.ps
	}

	var items []Item
	for _, d := range tables {
		if d.kind == KindSetting {
			if it, ok := c.buildSetting(d.tool, d.id, d.value); ok {
				items = append(items, it)
			}
			continue
		}
		r, ok := c.decodeItem(d.path, d.table)
		if !ok {
			continue
		}
		if it, ok := c.build(d.kind, d.tool, d.id, r); ok {
			items = append(items, it)
		}
	}
	return items, c.ps
}

// declared is one item table found in the document, before field decoding.
type declared struct {
	kind, tool, id, path string
	table                map[string]any
	value                any // setting value
}

// collect walks kind's tables ([kind.id] or [kind.tool.id]) and returns how
// many items it found; a wrong shape is one problem.
func (c *layerCtx) collect(kind, path string, raw any, level int, out *[]declared) int {
	m, ok := raw.(map[string]any)
	if !ok {
		c.problem(c.pos.at(path, 0), "%s must be a table of tables", path)
		return 0
	}
	n := 0
	for _, k := range sortedKeys(m) {
		sub := path + "." + k
		if level > 1 {
			n += c.collect(kind, sub, m[k], level-1, out)
			continue
		}
		tool := ""
		id := k
		if IsPerTool(kind) {
			tool = strings.Split(path, ".")[1]
		}
		if kind == KindSetting {
			*out = append(*out, declared{kind: kind, tool: tool, id: id, path: sub, value: m[k]})
			n++
			continue
		}
		t, ok := m[k].(map[string]any)
		if !ok {
			c.problem(c.pos.at(sub, 0), "%s must be a table", sub)
			continue
		}
		*out = append(*out, declared{kind: kind, tool: tool, id: id, path: sub, table: t})
		n++
	}
	return n
}

// decodeItem strictly decodes one item table into rawItem; every problem of
// the table is reported with the line of its key.
func (c *layerCtx) decodeItem(path string, m map[string]any) (rawItem, bool) {
	var r rawItem
	data, err := toml.Marshal(m)
	if err != nil {
		c.problem(c.pos.at(path, 0), "%s: %s", path, reason(err))
		return r, false
	}
	dec := toml.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	err = dec.Decode(&r)
	if err == nil {
		return r, true
	}
	var sm *toml.StrictMissingError
	if errors.As(err, &sm) {
		for i := range sm.Errors {
			key := sm.Errors[i].Key()
			name := strings.Join(key, ".")
			c.problem(c.pos.at(path+"."+name, c.pos.at(path, 0)), "%s: unknown key %q", path, name)
		}
		return r, false
	}
	var de *toml.DecodeError
	if errors.As(err, &de) {
		name := strings.Join(de.Key(), ".")
		c.problem(c.pos.at(path+"."+name, c.pos.at(path, 0)), "%s: %s", path, strings.TrimPrefix(de.Error(), "toml: "))
		return r, false
	}
	c.problem(c.pos.at(path, 0), "%s: %s", path, reason(err))
	return r, false
}

func (c *layerCtx) decodeProblem(err error) {
	var de *toml.DecodeError
	if errors.As(err, &de) {
		line, _ := de.Position()
		c.problem(line, "%s", strings.TrimPrefix(de.Error(), "toml: "))
		return
	}
	c.problem(0, "%s", reason(err))
}

// reason is err's message without a file path.
func reason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// readLimited reads a regular file (a symlink to one is followed, as stowed
// dotfiles need) of at most maxHubFile bytes; a FIFO or device is refused
// without blocking.
func readLimited(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxHubFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxHubFile {
		return nil, errors.New("larger than 8 MiB")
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
