package harness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
)

// Item kinds of the inventory (spec §8.3).
const (
	KindMemory  = "memory"
	KindSkill   = "skill"
	KindPlugin  = "plugin"
	KindCommand = "command"
	KindMCP     = "mcp"
	KindHook    = "hook"
)

// Cell marks: present, absent, present with other content than the
// same item of another column.
const (
	Present = "✓"
	Absent  = "✗"
	Differs = "≠"
)

// Source is one column: a tool's directory (an account's for claude and
// codex) and, for main, the home its user-level files sit in.
type Source struct {
	Key     string `json:"key"` // claude, codex, agy, claude@work
	Tool    string `json:"tool"`
	Account string `json:"account,omitempty"`
	Dir     string `json:"dir"`
	// MCP is the file holding claude's user MCP servers (~/.claude.json
	// for main, <account>/.claude.json for an account).
	MCP string `json:"-"`
}

// Cell is one tool's copy of an item.
type Cell struct {
	State  string `json:"state"`
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail,omitempty"`
	hash   string
}

// Row is one item: kind, id ("user" or "project" for memory), scope
// (user or project) and a cell per column.
type Row struct {
	Kind  string          `json:"kind"`
	ID    string          `json:"id"`
	Scope string          `json:"scope"`
	Cells map[string]Cell `json:"cells"`
	Drift string          `json:"drift,omitempty"`
}

// Inventory is config ls: the columns, the rows sorted by scope, kind and
// id, and the drift found.
type Inventory struct {
	Columns []Source `json:"columns"`
	Rows    []Row    `json:"rows"`
	Drift   []string `json:"drift"`
}

// maxRead bounds every file read (a memory file, a settings file).
const maxRead = 4 << 20

func readSmall(p string) ([]byte, bool) {
	f, err := os.Open(p)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRead))
	return b, err == nil
}

func hashOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:8])
}

// found is one item found in one column.
type found struct {
	kind, id, scope string
	cell            Cell
}

func file(kind, id, scope, p string) []found {
	b, ok := readSmall(p)
	if !ok {
		return nil
	}
	return []found{{kind, id, scope, Cell{State: Present, Path: p, hash: hashOf(b)}}}
}

// entries lists dir's entries matching: skill directories holding
// SKILL.md, or *.md commands.
func entries(kind, scope, dir string) []found {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []found
	for _, de := range des {
		n := de.Name()
		if strings.HasPrefix(n, ".") {
			continue
		}
		p := filepath.Join(dir, n)
		switch kind {
		case KindSkill:
			if b, ok := readSmall(filepath.Join(p, "SKILL.md")); ok {
				out = append(out, found{kind, n, scope, Cell{State: Present, Path: p, hash: hashOf(b)}})
			}
		case KindCommand:
			if id, ok := strings.CutSuffix(n, ".md"); ok {
				out = append(out, file(kind, id, scope, p)...)
			}
		}
	}
	return out
}

// mcpServer is what an MCP entry shows: its program and transport; the
// names of its environment variables, never their values. The hash
// covers command, args, url and type, so two tools differ (≠) when one of
// these does.
func mcpCell(p string, raw any) Cell {
	m, _ := raw.(map[string]any)
	str := func(k string) string { s, _ := m[k].(string); return s }
	transport := str("type")
	if transport == "" {
		transport = str("transport")
	}
	if transport == "" {
		transport = "stdio"
		if str("url") != "" {
			transport = "http"
		}
	}
	shown := str("command")
	if shown == "" {
		shown = transport
	} else {
		shown = filepath.Base(shown) + " · " + transport
	}
	var env []string
	for _, k := range []string{"env", "headers", "http_headers"} {
		if e, ok := m[k].(map[string]any); ok {
			for n := range e {
				env = append(env, n)
			}
		}
	}
	if len(env) > 0 {
		sort.Strings(env)
		shown += " · env " + strings.Join(env, ",")
	}
	key := map[string]any{"command": str("command"), "args": m["args"], "url": str("url"), "type": transport}
	return Cell{State: Present, Path: p, Detail: shown, hash: jsonedit.ValueHash(key)}
}

// jsonServers reads the mcpServers object of a JSON file.
func jsonServers(scope, p string) []found {
	b, ok := readSmall(p)
	if !ok {
		return nil
	}
	var v struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	var out []found
	for id, s := range v.MCPServers {
		out = append(out, found{KindMCP, id, scope, mcpCell(p, s)})
	}
	return out
}

// localServers are claude's local-scope MCP servers of the project at
// root: projects[root].mcpServers of ~/.claude.json (claude mcp add).
func localServers(p, root string) []found {
	if p == "" {
		return nil
	}
	b, ok := readSmall(p)
	if !ok {
		return nil
	}
	var v struct {
		Projects map[string]struct {
			MCPServers map[string]any `json:"mcpServers"`
		} `json:"projects"`
	}
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	var out []found
	for id, s := range v.Projects[root].MCPServers {
		out = append(out, found{KindMCP, id, "project", mcpCell(p, s)})
	}
	return out
}

// codexConfig reads a codex config.toml: MCP servers, plugins and
// cairn's notify hook.
func codexConfig(p string) []found {
	b, ok := readSmall(p)
	if !ok {
		return nil
	}
	var v struct {
		MCP     map[string]any `toml:"mcp_servers"`
		Plugins map[string]any `toml:"plugins"`
	}
	if toml.Unmarshal(b, &v) != nil {
		return nil
	}
	var out []found
	for id, s := range v.MCP {
		out = append(out, found{KindMCP, id, "user", mcpCell(p, s)})
	}
	for id := range v.Plugins {
		out = append(out, found{KindPlugin, id, "user", Cell{State: Present, Path: p, hash: id}})
	}
	if _, _, mine, err := codexNotify(b); err == nil && mine {
		out = append(out, found{KindHook, "cairn", "user", Cell{State: Present, Path: p, Detail: "notify", hash: "cairn"}})
	}
	return out
}

// claudeHooks is the cairn hook row of a claude settings.json.
func claudeHooks(p string) []found {
	b, ok := readSmall(p)
	if !ok {
		return nil
	}
	ms, err := claudeMarked(b)
	if err != nil || len(ms) == 0 {
		return nil
	}
	var evs []string
	for _, m := range ms {
		evs = append(evs, m.event)
	}
	return []found{{KindHook, "cairn", "user", Cell{State: Present, Path: p, Detail: strings.Join(slices.Compact(evs), ","), hash: "cairn"}}}
}

// claudePlugins are the plugins of installed_plugins.json.
func claudePlugins(p string) []found {
	b, ok := readSmall(p)
	if !ok {
		return nil
	}
	var v struct {
		Plugins map[string]any `json:"plugins"`
	}
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	var out []found
	for id := range v.Plugins {
		out = append(out, found{KindPlugin, id, "user", Cell{State: Present, Path: p, hash: id}})
	}
	return out
}

// userItems are the user-level items of a column.
func userItems(s Source) []found {
	d := s.Dir
	var out []found
	switch s.Tool {
	case "claude":
		out = append(out, file(KindMemory, "user", "user", filepath.Join(d, "CLAUDE.md"))...)
		out = append(out, entries(KindSkill, "user", filepath.Join(d, "skills"))...)
		out = append(out, entries(KindCommand, "user", filepath.Join(d, "commands"))...)
		out = append(out, claudePlugins(filepath.Join(d, "plugins", "installed_plugins.json"))...)
		out = append(out, jsonServers("user", s.MCP)...)
		out = append(out, claudeHooks(filepath.Join(d, "settings.json"))...)
	case "codex":
		out = append(out, file(KindMemory, "user", "user", filepath.Join(d, "AGENTS.md"))...)
		out = append(out, entries(KindSkill, "user", filepath.Join(d, "skills"))...)
		out = append(out, entries(KindCommand, "user", filepath.Join(d, "prompts"))...)
		out = append(out, codexConfig(filepath.Join(d, "config.toml"))...)
	case "agy":
		out = append(out, file(KindMemory, "user", "user", filepath.Join(d, "GEMINI.md"))...)
		out = append(out, entries(KindSkill, "user", filepath.Join(d, "skills"))...)
		out = append(out, jsonServers("user", filepath.Join(d, "mcp_config.json"))...)
	}
	return out
}

// projectItems are a project's own items for tool (root: its directory).
func projectItems(src Source, root string) []found {
	var out []found
	switch src.Tool {
	case "claude":
		out = append(out, file(KindMemory, "project", "project", filepath.Join(root, "CLAUDE.md"))...)
		out = append(out, entries(KindSkill, "project", filepath.Join(root, ".claude", "skills"))...)
		out = append(out, entries(KindCommand, "project", filepath.Join(root, ".claude", "commands"))...)
		out = append(out, jsonServers("project", filepath.Join(root, ".mcp.json"))...)
		out = append(out, localServers(src.MCP, root)...)
	case "codex":
		out = append(out, file(KindMemory, "project", "project", filepath.Join(root, "AGENTS.md"))...)
	case "agy":
		out = append(out, file(KindMemory, "project", "project", filepath.Join(root, "AGENTS.md"))...)
		out = append(out, entries(KindSkill, "project", filepath.Join(root, ".agents", "skills"))...)
		out = append(out, jsonServers("project", filepath.Join(root, ".agents", "mcp_config.json"))...)
	}
	return out
}

// projectKinds are the kinds each tool has a project location for: drift
// is flagged only where both tools could have the item.
var projectKinds = map[string][]string{
	"claude": {KindMemory, KindSkill, KindCommand, KindMCP},
	"codex":  {KindMemory},
	"agy":    {KindMemory, KindSkill, KindMCP},
}

// Build reads, never writes or runs anything, the items of main columns
// (one per tool) and of accounts, and of the project at root ("" none).
// An account gets its own column only when it has an item of its own: one
// its tool's main column lacks or has with other content (accounts share
// main's entries by symlink; a fresh account lacks them, and has none).
func Build(mains []Source, accounts []Source, root string) Inventory {
	type col struct {
		s     Source
		items []found
	}
	var cols []col
	byTool := map[string][]found{}
	for _, s := range mains {
		items := userItems(s)
		if root != "" {
			items = append(items, projectItems(s, root)...)
		}
		byTool[s.Tool] = items
		cols = append(cols, col{s, items})
	}
	for _, s := range accounts {
		items := userItems(s)
		if root != "" {
			items = append(items, projectItems(s, root)...)
		}
		if ownItems(items, byTool[s.Tool]) {
			cols = append(cols, col{s, items})
		}
	}
	inv := Inventory{Columns: []Source{}, Rows: []Row{}, Drift: []string{}}
	rows := map[[3]string]*Row{}
	for _, c := range cols {
		inv.Columns = append(inv.Columns, c.s)
		for _, f := range c.items {
			k := [3]string{f.scope, f.kind, f.id}
			r := rows[k]
			if r == nil {
				r = &Row{Kind: f.kind, ID: f.id, Scope: f.scope, Cells: map[string]Cell{}}
				rows[k] = r
			}
			r.Cells[c.s.Key] = f.cell
		}
	}
	for _, r := range rows {
		hashes := map[string]bool{}
		for _, c := range r.Cells {
			hashes[c.hash] = true
		}
		for _, c := range inv.Columns {
			cell, ok := r.Cells[c.Key]
			switch {
			case !ok:
				r.Cells[c.Key] = Cell{State: Absent}
			case len(hashes) > 1:
				cell.State = Differs
				r.Cells[c.Key] = cell
			}
		}
		if r.Scope == "project" {
			var have, miss []string
			for _, c := range mains {
				if !slices.Contains(projectKinds[c.Tool], r.Kind) {
					continue
				}
				if r.Cells[c.Key].State == Absent {
					miss = append(miss, c.Tool)
				} else {
					have = append(have, c.Tool)
				}
			}
			if len(have) > 0 && len(miss) > 0 {
				r.Drift = "present for " + strings.Join(have, ",") + " but not " + strings.Join(miss, ",")
				inv.Drift = append(inv.Drift, "project "+r.Kind+" "+r.ID+": "+r.Drift)
			}
		}
		inv.Rows = append(inv.Rows, *r)
	}
	if root != "" {
		a, okA := readSmall(filepath.Join(root, "CLAUDE.md"))
		b, okB := readSmall(filepath.Join(root, "AGENTS.md"))
		if d := lineDrift(a, b); okA && okB && d > driftShare {
			inv.Drift = append(inv.Drift, fmt.Sprintf("project CLAUDE.md and AGENTS.md differ in %d%% of lines", int(d*100+0.5)))
		}
	}
	sort.Slice(inv.Rows, func(i, j int) bool {
		a, b := inv.Rows[i], inv.Rows[j]
		if a.Scope != b.Scope {
			return a.Scope > b.Scope // user, then project
		}
		if ka, kb := kindOrder(a.Kind), kindOrder(b.Kind); ka != kb {
			return ka < kb
		}
		return a.ID < b.ID
	})
	sort.Strings(inv.Drift)
	return inv
}

func kindOrder(k string) int {
	return slices.Index([]string{KindMemory, KindSkill, KindCommand, KindPlugin, KindMCP, KindHook}, k)
}

// ownItems: the account has an item of its own, one main lacks or has
// with other content. An item it lacks is not one (a fresh account).
func ownItems(acct, main []found) bool {
	have := map[string]bool{}
	for _, f := range main {
		have[f.scope+"\x00"+f.kind+"\x00"+f.id+"\x00"+f.cell.hash] = true
	}
	for _, f := range acct {
		if !have[f.scope+"\x00"+f.kind+"\x00"+f.id+"\x00"+f.cell.hash] {
			return true
		}
	}
	return false
}

// lineDrift is the share of lines of the longer of a and b that the
// other lacks (as a multiset of trimmed, non-blank lines).
func lineDrift(a, b []byte) float64 {
	count := func(d []byte) map[string]int {
		m := map[string]int{}
		for _, l := range bytes.Split(d, []byte("\n")) {
			if t := strings.TrimSpace(string(l)); t != "" {
				m[t]++
			}
		}
		return m
	}
	ma, mb := count(a), count(b)
	total := func(m map[string]int) (n int) {
		for _, v := range m {
			n += v
		}
		return n
	}
	ta, tb := total(ma), total(mb)
	if ta == 0 && tb == 0 {
		return 0
	}
	common := 0
	for l, n := range ma {
		common += min(n, mb[l])
	}
	return 1 - float64(common)/float64(max(ta, tb))
}
