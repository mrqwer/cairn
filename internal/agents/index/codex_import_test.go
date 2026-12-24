package index_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// codexAdapter matches the built-in codex adapter's [history].
func codexAdapter() adapter.Adapter {
	return adapter.Adapter{Name: "codex", Binary: "codex", History: adapter.History{
		Locator: "~/.codex/sessions/*/*/*/*-{native_id}.jsonl", Parser: "codex-jsonl@1"}}
}

func codexRecord(typ string, at time.Time, payload map[string]any) string {
	b, _ := json.Marshal(map[string]any{"timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"), "type": typ, "payload": payload})
	return string(b) + "\n"
}

// writeCodex writes a synthetic rollout file where Codex keeps them
// (sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl): session metadata, a
// tool call and output, then texts alternating user and assistant.
func (e env) writeCodex(t *testing.T, native, cwd string, at time.Time, texts ...string) string {
	t.Helper()
	dir := filepath.Join(e.home, ".codex/sessions", at.Format("2006"), at.Format("01"), at.Format("02"))
	p := filepath.Join(dir, "rollout-"+at.Format("2006-01-02T15-04-05")+"-"+native+".jsonl")
	var b strings.Builder
	b.WriteString(codexRecord("session_meta", at, map[string]any{"id": native, "cwd": cwd, "timestamp": at.Format(time.RFC3339)}))
	b.WriteString(codexRecord("response_item", at, map[string]any{"type": "function_call", "name": "exec_command", "arguments": `{"cmd":"cat secret.txt"}`}))
	b.WriteString(codexRecord("response_item", at, map[string]any{"type": "function_call_output", "output": "tool output stays out"}))
	for i, tx := range texts {
		role, part := "user", "input_text"
		if i%2 == 1 {
			role, part = "assistant", "output_text"
		}
		b.WriteString(codexRecord("response_item", at.Add(time.Duration(i)*time.Second), map[string]any{"type": "message", "role": role,
			"content": []any{map[string]any{"type": part, "text": tx}}}))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestImportCodexConversations(t *testing.T) {
	unixPaths(t)
	e, st, opt := importEnv(t)
	p1 := e.writeCodex(t, uuid(1), "/home/u/projects/demo/sub", t0, "first prompt", "reply")
	e.writeCodex(t, uuid(2), "/elsewhere", t0.Add(time.Hour), "other prompt")
	// Not a rollout, and a link to one: skipped, not fatal.
	bad := filepath.Join(e.home, ".codex/sessions/2026/10/01/rollout-x-"+uuid(3)+".jsonl")
	if err := os.WriteFile(bad, []byte("\x00garbage\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p1, filepath.Join(e.home, ".codex/sessions/2026/10/01/rollout-y-"+uuid(4)+".jsonl")); err != nil {
		t.Fatal(err)
	}
	ad := []adapter.Adapter{claudeAdapter(), codexAdapter()}
	rep, err := index.Import(context.Background(), fsx.Root{Dir: "/"}, ad, st, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Created) != 2 || rep.Existing != 0 || len(rep.Skipped) != 2 {
		t.Fatalf("report %+v", rep)
	}
	cs := all(t, st)
	c := cs[0]
	if c.Name != "" || c.State != conv.StateStopped || c.Tool != "codex" || c.NativeID != uuid(1) ||
		c.Project != "demo" || c.Cwd != "/home/u/projects/demo/sub" || c.TranscriptRef != p1 ||
		c.TranscriptParser != "codex-jsonl@1" || !conv.ValidID(c.ID) {
		t.Fatalf("record %+v", c)
	}
	if !c.CreatedAt.Equal(t0) || !c.LastActivityAt.Equal(t0.Add(time.Second)) {
		t.Fatalf("times %v %v", c.CreatedAt, c.LastActivityAt)
	}
	if cs[1].Project != "" || cs[1].Cwd != "/elsewhere" {
		t.Fatalf("second %+v", cs[1])
	}
	// Idempotent: a second import creates nothing.
	rep, err = index.Import(context.Background(), fsx.Root{Dir: "/"}, ad, st, opt)
	if err != nil || len(rep.Created) != 0 || rep.Existing != 2 {
		t.Fatalf("second import %+v %v", rep, err)
	}
	if n := len(all(t, st)); n != 2 {
		t.Fatalf("records %d", n)
	}
}

func TestIndexCodexFindsTextNotToolOutputOrSecrets(t *testing.T) {
	e := newEnv(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	pw := "hunter" + "2hunter2"
	e.writeCodex(t, uuid(1), "/home/u/projects/demo", t0, "please rotate "+tok+" today", "set DB_PASSWORD="+pw+" in the env")
	rep, err := e.ix.Update(context.Background(), []conv.Conversation{convFor("C1", "codex", uuid(1), "demo")}, index.Parsers(), []adapter.Adapter{codexAdapter()})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Indexed != 1 || len(rep.Skipped) != 0 {
		t.Fatalf("report %+v", rep)
	}
	files := indexFiles(t, e.ix.Dir)
	if !strings.Contains(files["C1.txt"], "please rotate") {
		t.Fatalf("index text missing: %q", files["C1.txt"])
	}
	for name, body := range files {
		for _, s := range []string{tok, pw, "tool output stays out", "secret.txt"} {
			if strings.Contains(body, s) {
				t.Errorf("%s contains %q", name, s)
			}
		}
	}
	hits, err := e.ix.Search("rotate", conv.Filter{}, 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits %+v err %v", hits, err)
	}
	if hits, _ := e.ix.Search("stays out", conv.Filter{}, 10); len(hits) != 0 {
		t.Fatalf("tool output found: %+v", hits)
	}
}

// Every parser a built-in adapter names is one cairn ships.
func TestBuiltinAdaptersParsersKnown(t *testing.T) {
	as, _, err := adapter.Load(fsx.Root{Dir: t.TempDir()}, xdgDirs())
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, a := range as {
		if a.History.Parser == "" {
			continue
		}
		seen++
		if _, err := index.ParserFor(index.Parsers(), a.History.Parser); err != nil {
			t.Errorf("adapter %s: %v", a.Name, err)
		}
	}
	if seen < 2 {
		t.Fatalf("only %d adapters name a parser", seen)
	}
}

func xdgDirs() xdg.Dirs { return xdg.Dirs{Config: "/cfg"} }
