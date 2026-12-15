package harness

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
)

// MemoryWarnLines: a memory file longer than this is flagged (spec §8.3).
const MemoryWarnLines = 200

// driftShare: CLAUDE.md and AGENTS.md of one directory differing in more
// than this share of lines is drift (spec §8.3).
const driftShare = 0.30

// MemoryFile is one memory file a tool loads into every conversation of
// the project.
type MemoryFile struct {
	Path   string   `json:"path"`
	Tools  []string `json:"tools"`
	Lines  int      `json:"lines"`
	Tokens int      `json:"approx_tok"` // ≈ chars/4 (not "tokens": redaction)
	Warn   string   `json:"warn,omitempty"`
}

// Memory is config memory: the chain from the user's own files through
// every directory from home (or /) down to the project root, the total
// each tool loads, and drift between CLAUDE.md and AGENTS.md of a level.
type Memory struct {
	Root   string         `json:"root"`
	Files  []MemoryFile   `json:"files"`
	Totals map[string]int `json:"approx_tok"`
	Drift  []string       `json:"drift"`
}

// memoryNames are the per-directory memory files and the tools reading
// them.
var memoryNames = []struct {
	name  string
	tools []string
}{{"CLAUDE.md", []string{"claude"}}, {"CLAUDE.local.md", []string{"claude"}}, {"AGENTS.md", []string{"codex", "agy"}}}

// BuildMemory reads the memory chain of root for the main columns: their
// user files first, then each directory from home down to root (from /
// when root is not below home). It reads only; nothing is run.
func BuildMemory(home string, mains []Source, root string) Memory {
	m := Memory{Root: root, Files: []MemoryFile{}, Totals: map[string]int{}, Drift: []string{}}
	add := func(p string, tools []string) []byte {
		b, ok := readSmall(p)
		if !ok {
			return nil
		}
		f := MemoryFile{Path: p, Tools: tools, Lines: bytes.Count(b, []byte("\n")), Tokens: len([]rune(string(b))) / 4}
		if len(b) > 0 && b[len(b)-1] != '\n' {
			f.Lines++
		}
		if f.Lines > MemoryWarnLines {
			f.Warn = fmt.Sprintf("%d lines (over %d): every conversation loads it", f.Lines, MemoryWarnLines)
		}
		for _, t := range tools {
			m.Totals[t] += f.Tokens
		}
		m.Files = append(m.Files, f)
		return b
	}
	names := map[string]string{"claude": "CLAUDE.md", "codex": "AGENTS.md", "agy": "GEMINI.md"}
	for _, s := range mains {
		add(filepath.Join(s.Dir, names[s.Tool]), []string{s.Tool})
	}
	have := map[string]bool{}
	for _, s := range mains {
		have[s.Tool] = true
	}
	for _, dir := range chain(home, root) {
		var claude, agents []byte
		for _, n := range memoryNames {
			var tools []string
			for _, t := range n.tools {
				if have[t] {
					tools = append(tools, t)
				}
			}
			if len(tools) == 0 {
				continue
			}
			b := add(filepath.Join(dir, n.name), tools)
			switch n.name {
			case "CLAUDE.md":
				claude = b
			case "AGENTS.md":
				agents = b
			}
		}
		if claude != nil && agents != nil {
			if d := lineDrift(claude, agents); d > driftShare {
				m.Drift = append(m.Drift, fmt.Sprintf("%s: CLAUDE.md and AGENTS.md differ in %d%% of lines", dir, int(d*100+0.5)))
			}
		}
	}
	return m
}

// chain is every directory from home (or / when root is not below it)
// down to root, root last.
func chain(home, root string) []string {
	root = filepath.Clean(root)
	start := "/"
	if home != "" && (root == filepath.Clean(home) || strings.HasPrefix(root, filepath.Clean(home)+"/")) {
		start = filepath.Clean(home)
	}
	var out []string
	for d := root; ; d = filepath.Dir(d) {
		out = append([]string{d}, out...)
		if d == start || d == filepath.Dir(d) {
			break
		}
	}
	return out
}
