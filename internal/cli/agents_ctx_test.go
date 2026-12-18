package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// ctxConv records claude conversation "ctx me" whose transcript used
// 85 % of a 200k window after one compaction.
func ctxConv(t *testing.T, dir string) {
	t.Helper()
	p := filepath.Join(dir, ".claude/projects/-w", nativeUUID(9)+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	lines := []string{
		`{"type":"user","timestamp":"2026-10-01T09:00:00Z","message":{"role":"user","content":"fix the build"}}`,
		`{"type":"system","subtype":"compact_boundary","timestamp":"2026-10-01T10:00:00Z"}`,
		`{"type":"user","isCompactSummary":true,"timestamp":"2026-10-01T10:00:01Z","message":{"role":"user","content":"This session is being continued from a previous conversation.\nThe build uses ` + tok + ` \u001b[31mnow"}}`,
		`{"type":"assistant","timestamp":"2026-10-01T10:01:00Z","message":{"id":"m","model":"claude-opus-4-5","usage":{"input_tokens":10,"cache_read_input_tokens":169990,"cache_creation_input_tokens":0}}}`,
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	putLive(t, testStore(dir), conv.Conversation{ID: "01JS0000000000000000000CT1", Tool: "claude", NativeID: nativeUUID(9),
		Name: "ctx me", Project: "demo", State: conv.StateStopped}, false)
}

func TestAgentLsCtx(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	ctxConv(t, dir)
	out := mustRun(t, "", "agent", "ls", "--ctx")
	if !strings.Contains(out, "CTX  ⟲") || !strings.Contains(out, "85%  ⟲1") {
		t.Fatalf("ls --ctx:\n%s", out)
	}
	if plain := mustRun(t, "", "agent", "ls"); strings.Contains(plain, "CTX") || strings.Contains(plain, "85%") {
		t.Fatalf("ls without --ctx:\n%s", plain)
	}
	var rows []view.ConvJSON
	if err := json.Unmarshal([]byte(mustRun(t, "", "agent", "ls", "--ctx", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Ctx == nil || rows[0].Ctx.Pct == nil || *rows[0].Ctx.Pct != 85 || rows[0].Ctx.Window != 200000 ||
		rows[0].Ctx.Compactions != 1 || rows[0].Ctx.LastCompact == nil {
		t.Fatalf("json %+v", rows)
	}
	var plainRows []view.ConvJSON
	if err := json.Unmarshal([]byte(mustRun(t, "", "agent", "ls", "--json")), &plainRows); err != nil || plainRows[0].Ctx != nil {
		t.Fatalf("json without --ctx %+v %v", plainRows, err)
	}
}

func TestAgentShowCompaction(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	ctxConv(t, dir)
	out := mustRun(t, "", "agent", "show", "ctx me", "--compaction")
	if !strings.HasPrefix(out, "compaction 1 of ctx me, ") || !strings.Contains(out, "The build uses [redacted]") ||
		strings.Contains(out, "\x1b") || strings.Contains(out, "Ab1Ab1") {
		t.Fatalf("show --compaction:\n%q", out)
	}
	var j compactionJSON
	if err := json.Unmarshal([]byte(mustRun(t, "", "agent", "show", "ctx me", "--compaction", "--json")), &j); err != nil ||
		j.Compactions != 1 || !strings.Contains(j.Summary, "[redacted]") || j.LastCompact == nil {
		t.Fatalf("json %+v %v", j, err)
	}
	showConv(t, dir, nativeUUID(8))
	if out := mustRun(t, "", "agent", "show", "show me", "--compaction"); out != "no compaction summary for show me (0 compactions)\n" {
		t.Fatalf("none: %q", out)
	}
}
