package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
)

// writeCodexRollout writes a synthetic Codex rollout under the test HOME
// (dir) for the built-in codex adapter's locator: session metadata,
// injected context, a tool call with output, then texts alternating user
// and assistant.
func writeCodexRollout(t *testing.T, dir, native, cwd string, at time.Time, texts ...string) string {
	t.Helper()
	rec := func(typ string, at time.Time, payload map[string]any) string {
		b, _ := json.Marshal(map[string]any{"timestamp": at.UTC().Format(time.RFC3339Nano), "type": typ, "payload": payload})
		return string(b) + "\n"
	}
	var b strings.Builder
	b.WriteString(rec("session_meta", at, map[string]any{"id": native, "cwd": cwd}))
	b.WriteString(rec("response_item", at, map[string]any{"type": "message", "role": "user",
		"content": []any{map[string]any{"type": "input_text", "text": "<environment_context>injected</environment_context>"}}}))
	b.WriteString(rec("response_item", at, map[string]any{"type": "function_call_output", "output": "zebra output from a tool"}))
	for i, tx := range texts {
		role, part := "user", "input_text"
		if i%2 == 1 {
			role, part = "assistant", "output_text"
		}
		b.WriteString(rec("response_item", at.Add(time.Duration(i)*time.Second), map[string]any{"type": "message", "role": role,
			"content": []any{map[string]any{"type": part, "text": tx}}}))
	}
	p := filepath.Join(dir, ".codex/sessions", at.Format("2006/01/02"), "rollout-"+at.Format("2006-01-02T15-04-05")+"-"+native+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Codex conversations are imported under the project of their directory,
// found by their text (not tool output) and shown with --tail.
func TestAgentsCodexImportFindShow(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	writeCodexRollout(t, dir, nativeUUID(1), filepath.Join(dir, "sub"), findT0, "untangle the billing retry with "+tok, "billing retry untangled")

	out := mustRun(t, "", "agents", "import", "--tool", "codex")
	if !strings.Contains(out, "imported 1") || strings.Contains(out, "unsupported") {
		t.Fatalf("import:\n%s", out)
	}
	c := onlyConv(t, dir)
	if c.Tool != "codex" || c.NativeID != nativeUUID(1) || c.Project != "demo" || c.State != conv.StateStopped || c.TranscriptParser != "codex-jsonl@1" {
		t.Fatalf("record %+v", c)
	}
	if out := mustRun(t, "", "agents", "import"); !strings.Contains(out, "1 already recorded") || strings.Contains(out, "unsupported") {
		t.Fatalf("second import:\n%s", out)
	}

	out = mustRun(t, "", "agents", "find", "billing", "untangle")
	if !strings.Contains(out, "billing retry") || !strings.Contains(out, c.ID) || strings.Contains(out, tok) || strings.Contains(out, "skipped") {
		t.Fatalf("find:\n%s", out)
	}
	if out := mustRun(t, "", "agents", "find", "zebra"); !strings.Contains(out, "no matches") {
		t.Fatalf("tool output indexed:\n%s", out)
	}
	if out := mustRun(t, "", "agents", "find", "injected"); !strings.Contains(out, "no matches") {
		t.Fatalf("injected context indexed:\n%s", out)
	}

	out = mustRun(t, "", "agents", "show", c.ID, "--tail", "5")
	if out != "user  untangle the billing retry with [redacted]\nassistant  billing retry untangled\n" {
		t.Fatalf("show:\n%q", out)
	}
}
