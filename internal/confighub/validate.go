package confighub

import (
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/pelletier/go-toml/v2/unstable"
)

// positions maps dotted TOML paths (every table, key and intermediate
// path) to 1-based lines, as the TOML parser saw them.
type positions map[string]int

// scanPositions walks the document with go-toml's own parser, so dotted
// keys, inline tables and multi-line strings map to the right line. A
// document that does not parse yields what was seen before the error (Load
// has already reported the syntax error).
func scanPositions(src []byte) positions {
	pos := positions{}
	var starts []int // byte offset of each line start
	starts = append(starts, 0)
	for i, c := range src {
		if c == '\n' {
			starts = append(starts, i+1)
		}
	}
	lineOf := func(off uint32) int {
		return sort.Search(len(starts), func(i int) bool { return starts[i] > int(off) })
	}
	record := func(parts []string, line int) {
		for i := range parts {
			k := strings.Join(parts[:i+1], ".")
			if _, ok := pos[k]; !ok {
				pos[k] = line
			}
		}
	}
	keyParts := func(it unstable.Iterator) ([]string, int) {
		var parts []string
		line := 0
		for it.Next() {
			n := it.Node()
			if line == 0 {
				line = lineOf(n.Raw.Offset)
			}
			parts = append(parts, string(n.Data))
		}
		return parts, line
	}
	var walk func(kv *unstable.Node, prefix []string)
	walk = func(kv *unstable.Node, prefix []string) {
		parts, line := keyParts(kv.Key())
		full := append(append([]string(nil), prefix...), parts...)
		record(full, line)
		if v := kv.Value(); v != nil && v.Kind == unstable.InlineTable {
			for c := v.Child(); c != nil; c = c.Next() {
				if c.Kind == unstable.KeyValue {
					walk(c, full)
				}
			}
		}
	}
	var p unstable.Parser
	p.Reset(src)
	var table []string
	for p.NextExpression() {
		n := p.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			parts, line := keyParts(n.Key())
			table = parts
			record(table, line)
		case unstable.KeyValue:
			walk(n, table)
		}
	}
	return pos
}

// at is the line of path, or fallback when the parser never saw it.
func (p positions) at(path string, fallback int) int {
	if l, ok := p[path]; ok {
		return l
	}
	return fallback
}

func itemPath(kind, tool, id string) string {
	if IsPerTool(kind) {
		return kind + "." + tool + "." + id
	}
	return kind + "." + id
}

func (c *layerCtx) checkTool(tool string, line int, who string) {
	switch {
	case !toolRe.MatchString(tool):
		c.problem(line, "%s: tool %q must match [a-z0-9][a-z0-9_-]*", who, tool)
	case c.e.KnownTool != nil && !c.e.KnownTool(tool):
		c.problem(line, "%s: unknown tool %q", who, tool)
	}
}

// build validates one table item and returns it; ok is false when it has a
// problem that makes it unusable.
func (c *layerCtx) build(kind, tool, id string, r rawItem) (Item, bool) {
	p := itemPath(kind, tool, id)
	line := c.pos.at(p, 0)
	nBefore := len(c.ps)
	who := p
	it := Item{
		Ref: Ref{Kind: kind, Tool: tool, ID: id}, Layer: c.l.Name, File: c.label, Line: line,
		Scope: c.l.scope(), Disabled: r.Disabled, Order: r.Order, Paths: r.Paths,
	}
	if !ValidID(id) {
		c.problem(line, "%s: id %q must match [a-z0-9][a-z0-9_-]{0,63}", who, id)
	}
	if IsPerTool(kind) {
		c.checkTool(tool, line, who)
		it.Tools = []string{tool}
	} else {
		it.Tools = append([]string(nil), r.Tools...)
		if len(r.Tools) == 0 {
			it.Tools = append([]string(nil), c.e.Tools...)
		}
		for _, t := range r.Tools {
			c.checkTool(t, c.pos.at(p+".tools", line), who)
		}
	}
	if r.Disabled {
		return it, len(c.ps) == nBefore
	}

	c.body(&it, p, r)
	c.mcpFields(&it, p, r)
	if kind == KindHook {
		if r.Event == "" {
			c.problem(line, "%s: event is required", who)
		}
		if len(it.Argv) == 0 {
			c.problem(c.pos.at(p+".command", line), "%s: command must be a non-empty array of strings", who)
		}
		it.Event, it.Matcher = r.Event, r.Matcher
	}
	if kind == KindPlugin {
		if r.Source == "" {
			c.problem(line, "%s: source is required", who)
		}
		it.PluginSource, it.Marketplace = r.Source, r.Marketplace
	}
	it.Env = c.values(p, "env", r.Env, line)
	it.Headers = c.values(p, "headers", r.Headers, line)
	c.ps = append(c.ps, CheckLiteralSecrets(it)...)
	return it, len(c.ps) == nBefore
}

// body resolves and validates the file or directory an item points at.
func (c *layerCtx) body(it *Item, p string, r rawItem) {
	id, line := it.Ref.ID, it.Line
	rel := r.File
	switch it.Ref.Kind {
	case KindContext:
		if rel == "" {
			rel = "context/" + id + ".md"
		}
	case KindRule:
		if rel == "" {
			rel = "rules/" + id + ".md"
		}
	case KindCommand:
		if rel == "" {
			rel = "commands/" + id + ".md"
		}
	case KindAgent:
		if rel == "" {
			rel = "agents/" + id + ".md"
		}
	case KindSnippet:
		if rel == "" {
			c.problem(line, "%s: file is required", p)
			return
		}
	case KindSkill:
		if r.File != "" {
			c.problem(c.pos.at(p+".file", line), "%s: a skill is the directory skills/%s/; file is not allowed", p, id)
		}
		if !ValidID(id) {
			return
		}
		it.Body = "skills/" + id
		c.skill(p, id, line)
		return
	default:
		if r.File != "" {
			c.problem(c.pos.at(p+".file", line), "%s: file is not used by %s items", p, it.Ref.Kind)
		}
		return
	}
	if err := fsx.CleanRel(rel); err != nil {
		c.problem(c.pos.at(p+".file", line), "%s: file %q must be a clean path below the hub directory", p, rel)
		return
	}
	it.Body = rel
}

// skill checks skills/<id>/SKILL.md frontmatter: name = id, description set.
func (c *layerCtx) skill(p, id string, line int) {
	rel := "skills/" + id + "/SKILL.md"
	data, _, err := fsx.Root{}.ReadFileBeneath(c.l.Dir, rel, maxSkillMD)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			c.problem(line, "%s: %s does not exist", p, rel)
		} else {
			c.problem(line, "%s: cannot read %s", p, rel)
		}
		return
	}
	fm := knowledge.ParseFrontmatter(data)
	name, _ := fm.Get("name")
	if !fm.Present || name.IsList || name.Scalar != id {
		c.problem(line, "%s: %s frontmatter name must be %q", p, rel, id)
	}
	if d, _ := fm.Get("description"); d.IsList || strings.TrimSpace(d.Scalar) == "" {
		c.problem(line, "%s: %s frontmatter needs a non-empty description", p, rel)
	}
}

// mcpFields reads command, args and url, refusing references there.
func (c *layerCtx) mcpFields(it *Item, p string, r rawItem) {
	line := c.pos.at(p+".command", it.Line)
	switch cmd := r.Command.(type) {
	case nil:
	case string:
		if it.Ref.Kind == KindMCP {
			it.Command = cmd
		} else {
			c.problem(line, "%s: command is not used by %s items (hooks take an array)", p, it.Ref.Kind)
		}
	case []any:
		if it.Ref.Kind != KindHook {
			c.problem(line, "%s: command must be a string", p)
			break
		}
		for _, a := range cmd {
			s, ok := a.(string)
			if !ok {
				c.problem(line, "%s: command must be an array of strings", p)
				it.Argv = nil
				break
			}
			it.Argv = append(it.Argv, s)
		}
	case map[string]any:
		c.problem(line, "%s: command cannot be a reference; references are allowed only in env and headers", p)
	default:
		c.problem(line, "%s: command has an unsupported type", p)
	}
	it.Args, it.URL = r.Args, r.URL
	if it.Ref.Kind != KindMCP {
		if len(r.Args) > 0 || r.URL != "" {
			c.problem(it.Line, "%s: args and url belong to mcp items", p)
		}
		return
	}
	switch {
	case it.Command != "" && r.URL != "":
		c.problem(it.Line, "%s: url and command are exclusive; set one", p)
	case it.Command == "" && r.URL == "" && !r.Disabled && r.Command == nil:
		c.problem(it.Line, "%s: needs a command or a url", p)
	}
}

// values converts an env or headers table into Values.
func (c *layerCtx) values(p, field string, m map[string]any, line int) map[string]Value {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]Value, len(m))
	for _, k := range sortedKeys(m) {
		l := c.pos.at(p+"."+field, line)
		who := fmt.Sprintf("%s: %s %s", p, field, k)
		switch v := m[k].(type) {
		case string:
			out[k] = Value{Literal: v}
		case map[string]any:
			val, msg := parseRef(v)
			if msg != "" {
				c.problem(l, "%s: %s", who, msg)
				continue
			}
			out[k] = val
		default:
			c.problem(l, "%s must be a string or a reference table", who)
		}
	}
	return out
}

func parseRef(v map[string]any) (Value, string) {
	var out Value
	for k := range v {
		if k != "env" && k != "secret_cmd" && k != "prefix" {
			return out, fmt.Sprintf("unknown reference key %q (use env, secret_cmd, prefix)", k)
		}
	}
	envName, hasEnv := v["env"]
	if _, onlyPrefix := v["prefix"]; onlyPrefix && len(v) == 1 {
		return out, "prefix is only allowed with a reference (env or secret_cmd)"
	}
	cmd, hasCmd := v["secret_cmd"]
	if hasEnv == hasCmd {
		return out, "a reference needs exactly one of env and secret_cmd"
	}
	if hasEnv {
		s, ok := envName.(string)
		if !ok || !envNameRe.MatchString(s) {
			return out, "env must name an environment variable"
		}
		out.Env = s
	} else {
		arr, ok := cmd.([]any)
		if !ok || len(arr) == 0 {
			return out, "secret_cmd must be a non-empty array of strings"
		}
		for _, a := range arr {
			s, ok := a.(string)
			if !ok || s == "" {
				return out, "secret_cmd must be a non-empty array of strings"
			}
			out.SecretCmd = append(out.SecretCmd, s)
		}
	}
	if pre, ok := v["prefix"]; ok {
		s, ok := pre.(string)
		if !ok {
			return out, "prefix must be a string"
		}
		out.Prefix = s
	}
	return out, ""
}

// buildSetting makes the item for one top-level key of [setting.<tool>].
func (c *layerCtx) buildSetting(tool, key string, val any) (Item, bool) {
	p := itemPath(KindSetting, tool, key)
	line := c.pos.at(p, c.pos.at(KindSetting+"."+tool, 0))
	nBefore := len(c.ps)
	if !keyRe.MatchString(key) {
		c.problem(line, "%s: key %q must match [A-Za-z0-9_-]+", p, key)
	}
	c.checkTool(tool, line, p)
	it := Item{
		Ref: Ref{Kind: KindSetting, Tool: tool, ID: key}, Layer: c.l.Name, File: c.label, Line: line,
		Scope: c.l.scope(), Tools: []string{tool}, Setting: val,
	}
	if m, ok := val.(map[string]any); ok && hasRefShape(m) {
		c.problem(line, "%s: references are allowed only in env and headers", p)
	}
	if why, ok := c.reservedSettings()[tool][key]; ok {
		c.problem(line, "%s: %s cannot be a setting: %s", p, key, why)
	}
	for _, pr := range CheckSettingSecrets(it) {
		c.problem(line, "%s", pr.Msg)
	}
	return it, len(c.ps) == nBefore
}

// hasRefShape spots a { env = "X" } or { secret_cmd = [...] } table.
func hasRefShape(m map[string]any) bool {
	_, e := m["env"]
	_, c := m["secret_cmd"]
	if len(m) == 1 {
		return e || c
	}
	_, pre := m["prefix"]
	return len(m) == 2 && pre && c
}

// reservedSettings is ReservedSettings of the layer's descriptors,
// computed once per layer.
func (c *layerCtx) reservedSettings() map[string]map[string]string {
	if c.reserved == nil {
		ds, _ := LoadDescriptors(c.e)
		c.reserved = ReservedSettings(ds)
	}
	return c.reserved
}
