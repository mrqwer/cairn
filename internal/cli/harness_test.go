package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/harness"
)

func TestConfigLsAndMemory(t *testing.T) {
	dir, _, _ := hooksHome(t)
	writeFile(t, filepath.Join(dir, ".claude", "CLAUDE.md"), "terse\n")
	writeFile(t, filepath.Join(dir, ".codex", "AGENTS.md"), "terse\n")
	writeFile(t, filepath.Join(dir, ".claude", "skills", "review", "SKILL.md"), "x\n")
	writeFile(t, filepath.Join(dir, ".claude.json"), `{"mcpServers":{"gh":{"command":"gh-mcp","env":{"GH_TOKEN":"s3cret"}}}}`)
	// The account links main's entries, as cairn account add makes it, and
	// has its copy of the MCP servers: no column of its own.
	work := filepath.Join(dir, "data", "cairn", "accounts", "claude", "work")
	for _, n := range []string{"CLAUDE.md", "skills"} {
		if err := os.Symlink(filepath.Join(dir, ".claude", n), filepath.Join(work, n)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(work, ".claude.json"), `{"mcpServers":{"gh":{"command":"gh-mcp","env":{"GH_TOKEN":"other"}}}}`)
	proj := filepath.Join(dir, "src", "api")
	writeFile(t, filepath.Join(proj, "CLAUDE.md"), strings.Repeat("rule\n", 201))
	writeFile(t, filepath.Join(proj, "AGENTS.md"), "other\n")
	mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--yes")

	out := mustRun(t, "", "config", "ls", "--project", proj)
	for _, want := range []string{"ITEM", "claude codex", "skill review", "mcp gh", "env GH_TOKEN", "hook cairn", "differ in"} {
		if !strings.Contains(out, want) {
			t.Errorf("config ls lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "s3cret") || strings.Contains(out, "claude@work") {
		t.Errorf("config ls shows a secret or a linked account:\n%s", out)
	}
	var inv harness.Inventory
	if err := json.Unmarshal([]byte(mustRun(t, "", "config", "ls", "--json")), &inv); err != nil || len(inv.Columns) != 2 {
		t.Fatalf("--json: %v %+v", err, inv.Columns)
	}
	mem := mustRun(t, "", "config", "memory", proj)
	if !strings.Contains(mem, "201 lines") || !strings.Contains(mem, "warn:") || !strings.Contains(mem, "loaded per conversation: claude ≈") {
		t.Errorf("config memory:\n%s", mem)
	}
	if _, err := runHost(t, "", "config", "memory", "no-such-project"); err == nil {
		t.Error("an unknown project was accepted")
	}
}
