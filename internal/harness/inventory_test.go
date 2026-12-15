package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func cellOf(inv Inventory, scope, kind, id, col string) string {
	for _, r := range inv.Rows {
		if r.Scope == scope && r.Kind == kind && r.ID == id {
			return r.Cells[col].State
		}
	}
	return "missing row"
}

func TestBuildInventory(t *testing.T) {
	home := t.TempDir()
	cl, cx := filepath.Join(home, ".claude"), filepath.Join(home, ".codex")
	put(t, filepath.Join(cl, "CLAUDE.md"), "be terse\n")
	put(t, filepath.Join(cx, "AGENTS.md"), "be terse\n")
	put(t, filepath.Join(cl, "skills/review/SKILL.md"), "a\n")
	put(t, filepath.Join(cx, "skills/review/SKILL.md"), "b\n")
	put(t, filepath.Join(cl, "commands/fix.md"), "fix\n")
	put(t, filepath.Join(home, ".claude.json"), `{"oauthAccount":{"x":1},"mcpServers":{"gh":{"command":"/usr/bin/gh-mcp","args":["stdio"],"env":{"GH_TOKEN":"s3cret"}}}}`)
	put(t, filepath.Join(cx, "config.toml"), "[mcp_servers.gh]\ncommand = \"/usr/bin/gh-mcp\"\nargs = [\"stdio\"]\nenv = { GH_TOKEN = \"s3cret\" }\n")
	self := selfBin(t)
	doc, _ := ClaudeInstall(nil, self, claudeEvents)
	put(t, filepath.Join(cl, "settings.json"), string(doc))
	// An account sharing everything by link gets no column, nor does a
	// fresh one with nothing at all; one with a private CLAUDE.md does.
	same, own, fresh := t.TempDir(), t.TempDir(), t.TempDir()
	for _, n := range []string{"skills", "commands", "settings.json"} {
		for _, acct := range []string{same, own} {
			if err := os.Symlink(filepath.Join(cl, n), filepath.Join(acct, n)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Symlink(filepath.Join(cl, "CLAUDE.md"), filepath.Join(same, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(own, "CLAUDE.md"), "my own\n")
	put(t, filepath.Join(same, ".claude.json"), `{"mcpServers":{"gh":{"command":"/usr/bin/gh-mcp","args":["stdio"]}}}`)
	put(t, filepath.Join(own, ".claude.json"), `{"mcpServers":{"gh":{"command":"/usr/bin/gh-mcp","args":["stdio"]}}}`)
	proj := filepath.Join(home, "src", "app")
	put(t, filepath.Join(proj, "CLAUDE.md"), "one\ntwo\nthree\n")
	put(t, filepath.Join(home, ".claude.json"), `{"oauthAccount":{"x":1},"mcpServers":{"gh":{"command":"/usr/bin/gh-mcp","args":["stdio"],"env":{"GH_TOKEN":"s3cret"}}},`+
		`"projects":{"`+proj+`":{"mcpServers":{"pg":{"command":"/usr/bin/pg-mcp"}}},"/elsewhere":{"mcpServers":{"other":{}}}}}`)

	mains := []Source{{Key: "claude", Tool: "claude", Dir: cl, MCP: filepath.Join(home, ".claude.json")}, {Key: "codex", Tool: "codex", Dir: cx}}
	accts := []Source{{Key: "claude@same", Tool: "claude", Account: "same", Dir: same, MCP: filepath.Join(same, ".claude.json")},
		{Key: "claude@own", Tool: "claude", Account: "own", Dir: own, MCP: filepath.Join(own, ".claude.json")},
		{Key: "claude@fresh", Tool: "claude", Account: "fresh", Dir: fresh, MCP: filepath.Join(fresh, ".claude.json")}}
	inv := Build(mains, accts, proj)
	if got := cellOf(inv, "project", "mcp", "pg", "claude"); got != "✓" {
		t.Errorf("claude's local-scope MCP server of the project: %s", got)
	}
	if got := cellOf(inv, "project", "mcp", "other", "claude"); got != "missing row" {
		t.Errorf("another project's server: %s", got)
	}
	var keys []string
	for _, c := range inv.Columns {
		keys = append(keys, c.Key)
	}
	if strings.Join(keys, " ") != "claude codex claude@own" {
		t.Fatalf("columns %v", keys)
	}
	for _, c := range []struct{ scope, kind, id, col, want string }{
		{"user", KindMemory, "user", "claude", Differs}, // claude@own differs
		{"user", KindSkill, "review", "codex", Differs},
		{"user", KindCommand, "fix", "codex", Absent},
		{"user", KindMCP, "gh", "codex", Present},
		{"user", KindHook, "cairn", "claude", Present},
		{"user", KindHook, "cairn", "codex", Absent},
		{"project", KindMemory, "project", "claude", Present},
		{"project", KindMemory, "project", "codex", Absent},
	} {
		if got := cellOf(inv, c.scope, c.kind, c.id, c.col); got != c.want {
			t.Errorf("%s %s %s @%s = %s, want %s", c.scope, c.kind, c.id, c.col, got, c.want)
		}
	}
	if len(inv.Drift) != 1 || !strings.Contains(inv.Drift[0], "present for claude but not codex") {
		t.Errorf("drift %v", inv.Drift)
	}
	for _, r := range inv.Rows {
		for _, c := range r.Cells {
			if strings.Contains(c.Detail, "s3cret") || strings.Contains(c.Detail, "stdio\"") {
				t.Errorf("a value shown: %+v", c)
			}
		}
		if r.Kind == KindMCP && r.ID == "gh" && !strings.Contains(r.Cells["claude"].Detail, "env GH_TOKEN") {
			t.Errorf("env names not shown: %+v", r.Cells["claude"])
		}
	}
}

func TestBuildMemory(t *testing.T) {
	home := t.TempDir()
	cl := filepath.Join(home, ".claude")
	put(t, filepath.Join(cl, "CLAUDE.md"), strings.Repeat("rule\n", 250))
	put(t, filepath.Join(home, "CLAUDE.md"), "home\n")
	proj := filepath.Join(home, "src", "app")
	put(t, filepath.Join(proj, "CLAUDE.md"), "a\nb\nc\nd\n")
	put(t, filepath.Join(proj, "AGENTS.md"), "a\nx\ny\nz\n")
	m := BuildMemory(home, []Source{{Key: "claude", Tool: "claude", Dir: cl}, {Key: "codex", Tool: "codex", Dir: filepath.Join(home, ".codex")}}, proj)
	if len(m.Files) != 4 || m.Files[0].Warn == "" || m.Files[0].Lines != 250 || m.Files[1].Path != filepath.Join(home, "CLAUDE.md") {
		t.Fatalf("files %+v", m.Files)
	}
	if m.Totals["claude"] != 1250/4+5/4+8/4 {
		t.Errorf("claude tokens %d", m.Totals["claude"])
	}
	if len(m.Drift) != 1 || !strings.Contains(m.Drift[0], "75%") {
		t.Errorf("drift %v", m.Drift)
	}
	if got := chain("/home/u", "/srv/x"); strings.Join(got, " ") != "/ /srv /srv/x" {
		t.Errorf("chain outside home %v", got)
	}
}
