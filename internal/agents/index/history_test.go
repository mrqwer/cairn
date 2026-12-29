package index_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
)

func history(t *testing.T, parser string) index.HistoryReader {
	t.Helper()
	h, ok := index.HistoryFor(parser)
	if !ok {
		t.Fatalf("no history reader for %q", parser)
	}
	return h
}

func kinds(es []index.HistoryEntry) string {
	var out []string
	for _, e := range es {
		out = append(out, e.Role+"/"+e.Kind)
	}
	return strings.Join(out, ",")
}

func TestHistoryForUnknown(t *testing.T) {
	if _, ok := index.HistoryFor("agy-history@1"); ok {
		t.Fatal("agy has no history reader")
	}
	if _, ok := index.HistoryFor("nope"); ok {
		t.Fatal("unknown parser accepted")
	}
}

func TestClaudeHistoryKinds(t *testing.T) {
	es, prev, err := history(t, "claude-jsonl@1").Page("testdata/history/claude.jsonl", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if prev != 0 {
		t.Fatalf("prev %d, want 0", prev)
	}
	if got, want := kinds(es), "user/text,assistant/text,assistant/tool_use,tool/tool_result"; got != want {
		t.Fatalf("kinds %s, want %s", got, want)
	}
	if es[0].Text != "Run the tests please" || es[1].Text != "Running them now." {
		t.Fatalf("texts %q %q", es[0].Text, es[1].Text)
	}
	if es[2].Summary != "Bash · go test ./..." {
		t.Fatalf("tool_use summary %q", es[2].Summary)
	}
	if es[3].Summary != "ok  \tdemo/pkg\t0.01s" {
		t.Fatalf("tool_result summary %q", es[3].Summary)
	}
	if !strings.Contains(es[3].Text, "demo/cmd") {
		t.Fatalf("tool_result text %q", es[3].Text)
	}
	want := time.Date(2026, 10, 1, 9, 0, 3, 0, time.UTC)
	if !es[2].At.Equal(want) || es[1].Off != es[2].Off || es[1].Off <= es[0].Off {
		t.Fatalf("at %v off %d %d %d", es[2].At, es[0].Off, es[1].Off, es[2].Off)
	}
	b, _ := os.ReadFile("testdata/history/claude.jsonl")
	if !bytes.HasPrefix(b[es[0].Off:], []byte(`{"type":"user"`)) || b[es[0].Off-1] != '\n' {
		t.Fatalf("offset %d is not the start of its line", es[0].Off)
	}
}

func TestCodexHistoryKinds(t *testing.T) {
	es, prev, err := history(t, "codex-jsonl@1").Page("testdata/history/codex.jsonl", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if prev != 0 {
		t.Fatalf("prev %d, want 0", prev)
	}
	if got, want := kinds(es), "user/text,assistant/text,assistant/tool_use,tool/tool_result"; got != want {
		t.Fatalf("kinds %s, want %s", got, want)
	}
	if es[0].Text != "Run the tests please" {
		t.Fatalf("user text %q", es[0].Text)
	}
	if es[2].Summary != "shell · go test ./..." {
		t.Fatalf("tool_use summary %q", es[2].Summary)
	}
	if es[3].Summary != "ok  \tdemo/pkg\t0.01s" {
		t.Fatalf("tool_result summary %q", es[3].Summary)
	}
}

func TestToolSummaries(t *testing.T) {
	long := strings.Repeat("é", 100)
	in := func(m map[string]any) json.RawMessage { b, _ := json.Marshal(m); return b }
	cases := []struct {
		line string
		want string
	}{
		{claudeTool("Read", `{"file_path":"/a/b.go","limit":5}`), "Read · /a/b.go"},
		{claudeTool("Grep", `{"path":"x","pattern":"foo.*bar"}`), "Grep · foo.*bar"},
		{claudeTool("WebFetch", `{"prompt":"p","url":"https://e.invalid"}`), "WebFetch · https://e.invalid"},
		{claudeTool("Task", `{"n":1,"description":"look\naround","prompt":"x"}`), "Task · look around"},
		{claudeTool("Bash", string(in(map[string]any{"command": long}))), "Bash · " + strings.Repeat("é", 80)},
		{claudeTool("TodoWrite", `{"todos":[]}`), "TodoWrite"},
	}
	dir := t.TempDir()
	for i, c := range cases {
		p := filepath.Join(dir, fmt.Sprint(i))
		if err := os.WriteFile(p, []byte(c.line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		es, _, err := history(t, "claude-jsonl@1").Page(p, 0, 5)
		if err != nil || len(es) != 1 {
			t.Fatalf("%d: %v %+v", i, err, es)
		}
		if es[0].Summary != c.want {
			t.Errorf("%d: summary %q, want %q", i, es[0].Summary, c.want)
		}
	}
	codex := []struct{ line, want string }{
		{`{"timestamp":"2026-10-01T09:00:04.000Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"cat a.go\"}"}}`, "exec_command · cat a.go"},
		{`{"timestamp":"2026-10-01T09:00:04.000Z","type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{\"n\":2,\"explanation\":\"step\"}"}}`, "update_plan · step"},
		{`{"timestamp":"2026-10-01T09:00:04.000Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch\n*** Update File: a.go"}}`, "apply_patch · *** Begin Patch *** Update File: a.go"},
	}
	for i, c := range codex {
		p := filepath.Join(dir, fmt.Sprint("c", i))
		if err := os.WriteFile(p, []byte(c.line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		es, _, err := history(t, "codex-jsonl@1").Page(p, 0, 5)
		if err != nil || len(es) != 1 || es[0].Kind != "tool_use" {
			t.Fatalf("codex %d: %v %+v", i, err, es)
		}
		if es[0].Summary != c.want {
			t.Errorf("codex %d: summary %q, want %q", i, es[0].Summary, c.want)
		}
	}
}

func claudeTool(name, input string) string {
	return `{"type":"assistant","timestamp":"2026-10-01T09:00:03.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"` +
		name + `","input":` + input + `}]}}`
}

func claudeText(text string) string {
	b, _ := json.Marshal(map[string]any{
		"type": "user", "timestamp": "2026-10-01T09:00:00.000Z",
		"message": map[string]any{"role": "user", "content": text},
	})
	return string(b)
}

func TestHistoryPagesBackward(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 120; i++ {
		b.WriteString(claudeText(fmt.Sprintf("message %d", i)) + "\n")
		if i%7 == 0 {
			b.WriteString(`{"type":"file-history-snapshot","snapshot":{}}` + "\n")
		}
	}
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	h := history(t, "claude-jsonl@1")
	check := func(before int64, from, to int, wantPrevZero bool) int64 {
		t.Helper()
		es, prev, err := h.Page(p, before, 50)
		if err != nil {
			t.Fatal(err)
		}
		if len(es) != to-from+1 {
			t.Fatalf("before %d: %d entries, want %d", before, len(es), to-from+1)
		}
		for i, e := range es {
			if want := fmt.Sprintf("message %d", from+i); e.Text != want {
				t.Fatalf("before %d: entry %d is %q, want %q", before, i, e.Text, want)
			}
		}
		if (prev == 0) != wantPrevZero {
			t.Fatalf("before %d: prev %d", before, prev)
		}
		return prev
	}
	prev := check(0, 71, 120, false)
	prev = check(prev, 21, 70, false)
	check(prev, 1, 20, true)
}

// A line holding several entries is never split across pages.
func TestHistoryKeepsLineWhole(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 3; i++ {
		b.WriteString(claudeText(fmt.Sprintf("message %d", i)) + "\n")
	}
	b.WriteString(`{"type":"assistant","timestamp":"2026-10-01T09:00:03.000Z","message":{"role":"assistant","content":[{"type":"text","text":"a"},{"type":"tool_use","id":"t","name":"Bash","input":{"command":"ls"}}]}}` + "\n")
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	h := history(t, "claude-jsonl@1")
	es, prev, err := h.Page(p, 0, 3)
	if err != nil || len(es) != 3 || es[0].Text != "message 3" || es[2].Kind != "tool_use" {
		t.Fatalf("%v %s %+v", err, kinds(es), es)
	}
	es, prev, err = h.Page(p, prev, 3)
	if err != nil || len(es) != 2 || es[0].Text != "message 1" || prev != 0 {
		t.Fatalf("%v %d %+v", err, prev, es)
	}
}

func TestHistoryHugeAndOversize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "huge.jsonl")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	line := claudeText(strings.Repeat("filler ", 140)) + "\n"
	var size int64
	for size < 50<<20 {
		n, err := f.WriteString(line)
		if err != nil {
			t.Fatal(err)
		}
		size += int64(n)
	}
	big := claudeText(strings.Repeat("x", 3<<20))
	for _, s := range []string{big + "\n", claudeText("after the big one") + "\n"} {
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	es, prev, err := history(t, "claude-jsonl@1").Page(p, 0, 50)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Page took %v", d)
	}
	if err != nil || len(es) != 50 || prev == 0 {
		t.Fatalf("%v %d entries prev %d", err, len(es), prev)
	}
	o := es[48]
	if o.Kind != "text" || o.Role != "user" || o.Text != "(message too large to show)" || o.At.IsZero() {
		t.Fatalf("oversize entry %+v", o)
	}
	if es[49].Text != "after the big one" || len(es[47].Text) > index.EntryReadMax {
		t.Fatalf("last %q", es[49].Text)
	}
}

func TestHistoryTextCapped(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(claudeText(strings.Repeat("ж", index.EntryReadMax))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	es, _, err := history(t, "claude-jsonl@1").Page(p, 0, 5)
	if err != nil || len(es) != 1 {
		t.Fatal(err)
	}
	if len(es[0].Text) > index.EntryReadMax || len(es[0].Text) < index.EntryReadMax-1 || !strings.HasPrefix(es[0].Text, "жж") || strings.ContainsRune(es[0].Text, '\uFFFD') {
		t.Fatalf("text not capped on a rune: %d bytes", len(es[0].Text))
	}
	if c := index.CapText(es[0].Text); len(c) > index.EntryTextMax || len(c) < index.EntryTextMax-1 || strings.ContainsRune(c, '\uFFFD') {
		t.Fatalf("shown text not capped on a rune: %d bytes", len(c))
	}
}

// Lines over MaxLine are never held; their edges still give a placeholder
// with role and time, and a non-conversation line is left out.
func TestHistoryOverMaxLine(t *testing.T) {
	huge := strings.Repeat("y", index.MaxLine+1)
	dir := t.TempDir()
	cl := filepath.Join(dir, "c.jsonl")
	claude := claudeText("first") + "\n" +
		`{"type":"file-history-snapshot","snapshot":{"x":"` + huge + `"}}` + "\n" +
		`{"message":{"role":"user","content":[{"type":"tool_result","content":"` + huge + `"}]},"timestamp":"2026-10-01T09:00:07.000Z","type":"user"}` + "\n"
	if err := os.WriteFile(cl, []byte(claude), 0o600); err != nil {
		t.Fatal(err)
	}
	es, prev, err := history(t, "claude-jsonl@1").Page(cl, 0, 10)
	if err != nil || prev != 0 || kinds(es) != "user/text,tool/text" || es[1].Text != "(message too large to show)" || es[1].At.Second() != 7 {
		t.Fatalf("%v %d %+v", err, prev, es)
	}
	cx := filepath.Join(dir, "x.jsonl")
	codex := `{"timestamp":"2026-10-01T09:00:04.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"` + huge + `"}}` + "\n" +
		`{"timestamp":"2026-10-01T09:00:05.000Z","type":"response_item","payload":{"type":"reasoning","encrypted_content":"` + huge + `"}}` + "\n"
	if err := os.WriteFile(cx, []byte(codex), 0o600); err != nil {
		t.Fatal(err)
	}
	es, _, err = history(t, "codex-jsonl@1").Page(cx, 0, 10)
	if err != nil || kinds(es) != "tool/text" || es[0].Text != "(message too large to show)" {
		t.Fatalf("%v %+v", err, es)
	}
}

func TestClaudeHistoryQueuedAndCompact(t *testing.T) {
	queued := func(mode, prompt string) string {
		return `{"type":"attachment","timestamp":"2026-12-01T09:00:00Z","attachment":{"type":"queued_command","commandMode":"` + mode + `","prompt":` + prompt + `}}`
	}
	p := filepath.Join(t.TempDir(), "s.jsonl")
	lines := []string{
		claudeText("before"),
		queued("prompt", `"sent mid turn"`),
		queued("prompt", `[{"type":"text","text":"with an image"},{"type":"image"}]`),
		queued("task-notification", `"<task-notification>done</task-notification>"`),
		`{"type":"attachment","attachment":{"type":"date","prompt":"no"}}`,
		`{"type":"user","isCompactSummary":true,"message":{"role":"user","content":"This session is being continued"}}`,
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	es, _, err := history(t, "claude-jsonl@1").Page(p, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := kinds(es[1:]), "user/text,user/text,user/compact"; got != want {
		t.Fatalf("kinds %s, want %s", got, want)
	}
	if es[1].Text != "sent mid turn" || es[1].At.IsZero() || es[2].Text != "with an image" {
		t.Errorf("queued: %+v", es[1:3])
	}
}
