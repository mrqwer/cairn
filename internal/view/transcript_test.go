package view

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
)

var tailT0 = time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC)

func tailAdapter() adapter.Adapter {
	return adapter.Adapter{Name: "claude", History: adapter.History{Locator: "~/t/{native_id}.jsonl", Parser: "claude-jsonl@1",
		SecretFields: []string{"session_blob"}}}
}

// writeTail writes a Claude transcript of native id with one message per
// text, alternating user and assistant.
func writeTail(t *testing.T, e Env, native string, texts ...string) {
	t.Helper()
	var b strings.Builder
	for i, tx := range texts {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		line, _ := json.Marshal(map[string]any{"type": role, "sessionId": native, "cwd": "/w",
			"timestamp": tailT0.Add(time.Duration(i) * time.Second).Format(time.RFC3339),
			"message":   map[string]any{"role": role, "content": tx}})
		b.Write(line)
		b.WriteByte('\n')
	}
	writeTestFile(t, filepath.Join(e.Dirs.Home, "t", native+".jsonl"), b.String())
}

func tailConv(native string) conv.Conversation {
	return conv.Conversation{ID: "01TAIL", Name: "tail me", Tool: "claude", NativeID: native, Project: "demo", State: conv.StateIdle}
}

func TestTranscriptTailRedactsAndStrips(t *testing.T) {
	e := testEnv(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	blob := strings.Repeat("Zq9", 4)
	writeTail(t, e, "n1",
		"use "+tok+" please\nsecond \x1b[31mred\x1b[0m line",
		"clip \x1b]52;c;"+"aGVsbG8="+"\x07done\nsession_blob="+blob)
	got, err := TranscriptTail(e, tailAdapter(), tailConv("n1"), 20)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	s := string(b)
	for _, bad := range []string{tok, "\x1b", "\\u001b", "52;", blob, "\x07", "\\u0007"} {
		if strings.Contains(s, bad) {
			t.Fatalf("%q leaked: %s", bad, s)
		}
	}
	want := []string{"use [redacted] please", "second red line", "clip done", "session_blob=[redacted]"}
	if len(got.Lines) != len(want) {
		t.Fatalf("lines %+v", got.Lines)
	}
	for i, w := range want {
		if got.Lines[i].Text != w {
			t.Fatalf("line %d %q, want %q", i, got.Lines[i].Text, w)
		}
	}
	if got.Lines[0].Role != "user" || got.Lines[3].Role != "assistant" || !got.Lines[3].At.Equal(tailT0.Add(time.Second)) {
		t.Fatalf("roles/times %+v", got.Lines)
	}
	if got.Truncated || got.Note != "" || got.Name != "tail me" || got.State != conv.StateIdle {
		t.Fatalf("tail %+v", got)
	}
}

func TestTranscriptTailBounds(t *testing.T) {
	e := testEnv(t)
	var lines []string
	for i := range 300 {
		lines = append(lines, fmt.Sprintf("line %03d", i))
	}
	writeTail(t, e, "n2", strings.Join(lines, "\n"))
	got, err := TranscriptTail(e, tailAdapter(), tailConv("n2"), 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 200 || got.Lines[0].Text != "line 100" || got.Lines[199].Text != "line 299" || got.Truncated {
		t.Fatalf("%d lines, first %+v, truncated %v", len(got.Lines), got.Lines[0], got.Truncated)
	}

	// 100 KiB of text in 200 lines: the oldest go until 64 KiB remain.
	long := strings.Repeat("w ", 256) // 512 bytes a line
	lines = lines[:0]
	for i := range 200 {
		lines = append(lines, fmt.Sprintf("%03d %s", i, long))
	}
	writeTail(t, e, "n3", strings.Join(lines, "\n"))
	got, err = TranscriptTail(e, tailAdapter(), tailConv("n3"), 200)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, l := range got.Lines {
		total += len(l.Text)
	}
	if total > MaxTailBytes || !got.Truncated || len(got.Lines) == 200 || !strings.HasPrefix(got.Lines[len(got.Lines)-1].Text, "199 ") {
		t.Fatalf("total %d, truncated %v, %d lines", total, got.Truncated, len(got.Lines))
	}

	// One line over the bound alone is cut.
	writeTail(t, e, "n4", strings.Repeat("é", MaxTailBytes))
	got, err = TranscriptTail(e, tailAdapter(), tailConv("n4"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 1 || len(got.Lines[0].Text) > MaxTailBytes || !got.Truncated {
		t.Fatalf("%d lines, %d bytes", len(got.Lines), len(got.Lines[0].Text))
	}

	for _, n := range []int{0, 201, -1} {
		if _, err := TranscriptTail(e, tailAdapter(), tailConv("n2"), n); err == nil || err.Error() != "--tail must be 1..200" {
			t.Fatalf("n %d: %v", n, err)
		}
	}
}

func TestTranscriptTailNoTranscript(t *testing.T) {
	e := testEnv(t)
	for _, c := range []conv.Conversation{
		{ID: "01NONE", Name: "none", Tool: "claude"},                // no native id
		{ID: "01GONE", Name: "gone", Tool: "claude", NativeID: "x"}, // no file
		{ID: "01REF", Tool: "claude", TranscriptRef: filepath.Join(e.Dirs.Home, "missing.jsonl")},
	} {
		got, err := TranscriptTail(e, tailAdapter(), c, 20)
		if err != nil {
			t.Fatal(err)
		}
		if got.Lines == nil || len(got.Lines) != 0 || got.Note != "no transcript known for "+ConvTitle(c) {
			t.Fatalf("%s: %+v", c.ID, got)
		}
		b, _ := json.Marshal(got)
		if !strings.Contains(string(b), `"lines":[]`) {
			t.Fatalf("%s", b)
		}
	}
}

func TestTranscriptTailRefusesSymlink(t *testing.T) {
	e := testEnv(t)
	writeTail(t, e, "real")
	link := filepath.Join(e.Dirs.Home, "t", "link.jsonl")
	if err := os.Symlink(filepath.Join(e.Dirs.Home, "t", "real.jsonl"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := TranscriptTail(e, tailAdapter(), conv.Conversation{ID: "01L", Tool: "claude", TranscriptRef: link}, 20); err == nil {
		t.Fatal("a symlinked transcript was read")
	}
}

// bigMessage is about size bytes of multi-line text starting with tag.
func bigMessage(tag string, size int) string {
	line := tag + " " + strings.Repeat("lorem ipsum ", 8) + "\n"
	return strings.Repeat(line, size/len(line))
}

// A transcript longer than what the index keeps in memory (8 MiB of
// text): the tail is still its true end, and reading it costs the tail.
func TestTranscriptTailLongTranscriptShowsLast(t *testing.T) {
	e := testEnv(t)
	var msgs []string
	for i := range 10 {
		msgs = append(msgs, bigMessage(fmt.Sprintf("m%d", i), 1<<20))
	}
	msgs = append(msgs, "THE LAST MESSAGE")
	writeTail(t, e, "long", msgs...)
	start := time.Now()
	got, err := TranscriptTail(e, tailAdapter(), tailConv("long"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("tail of a 10 MiB transcript took %s", d)
	}
	if len(got.Lines) != 1 || got.Lines[0].Text != "THE LAST MESSAGE" || got.Truncated {
		t.Fatalf("%+v", got)
	}
	got, err = TranscriptTail(e, tailAdapter(), tailConv("long"), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 3 || !strings.HasPrefix(got.Lines[0].Text, "m9 ") || got.Lines[2].Text != "THE LAST MESSAGE" || got.Truncated {
		t.Fatalf("%+v", got.Lines)
	}
}

// Truncated says that older text exists that is not shown although fewer
// than n lines are: here the read window ends inside text that holds no
// line at all.
func TestTranscriptTailTruncatedWhenWindowEnds(t *testing.T) {
	e := testEnv(t)
	blank := strings.Repeat(" \n", 3<<19) // 3 MiB of empty lines
	writeTail(t, e, "blank", "early words", blank, blank, blank)
	got, err := TranscriptTail(e, tailAdapter(), tailConv("blank"), 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 0 || !got.Truncated {
		t.Fatalf("%+v", got)
	}
	// A short transcript read whole is not truncated though it has fewer
	// lines than asked for.
	writeTail(t, e, "short", "one", "two")
	if got, _ = TranscriptTail(e, tailAdapter(), tailConv("short"), 5); len(got.Lines) != 2 || got.Truncated {
		t.Fatalf("%+v", got)
	}
}

// TestTranscriptTailPerf: the tail of a 10 MiB transcript in under
// 100 ms (spec §9 at 2× slack is the 64 KiB read, not the file size).
func TestTranscriptTailPerf(t *testing.T) {
	if os.Getenv("CAIRN_PERF") != "1" {
		t.Skip("timed performance test: set CAIRN_PERF=1 (just perf)")
	}
	if raceEnabled {
		t.Skip("timed test under -race")
	}
	e := testEnv(t)
	var msgs []string
	for i := range 10 {
		msgs = append(msgs, bigMessage(fmt.Sprintf("m%d", i), 1<<20))
	}
	writeTail(t, e, "perf", msgs...)
	start := time.Now()
	got, err := TranscriptTail(e, tailAdapter(), tailConv("perf"), MaxTailLines)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 100*time.Millisecond || len(got.Lines) != MaxTailLines {
		t.Fatalf("%s, %d lines", d, len(got.Lines))
	}
}

// A long message is redacted in pieces from its end: a secret in the
// newest piece is masked, and its lines come out in order.
func TestTranscriptTailLongMessagePieces(t *testing.T) {
	e := testEnv(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	// Lines of ~300 bytes: 200 of them span more than one piece.
	writeTail(t, e, "piece", bigMessage("old"+strings.Repeat(" word", 40), 200<<10)+"key "+tok+"\nlast line")
	got, err := TranscriptTail(e, tailAdapter(), tailConv("piece"), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 2 || got.Lines[0].Text != "key [redacted]" || got.Lines[1].Text != "last line" {
		t.Fatalf("%+v", got.Lines)
	}
	// Lines across a piece boundary keep their order and none is lost.
	got, err = TranscriptTail(e, tailAdapter(), tailConv("piece"), MaxTailLines)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, l := range got.Lines {
		total += len(l.Text)
	}
	if len(got.Lines) != MaxTailLines || got.Lines[MaxTailLines-1].Text != "last line" || !strings.HasPrefix(got.Lines[0].Text, "old ") ||
		total <= tailChunk || got.Truncated {
		t.Fatalf("%d lines, %d bytes", len(got.Lines), total)
	}
	for _, l := range got.Lines[:MaxTailLines-2] {
		if l.Text != got.Lines[0].Text {
			t.Fatalf("line %q differs from %q", l.Text, got.Lines[0].Text)
		}
	}
}

// keyBlock is a private key block of lines body lines of 24 base64
// characters (short enough that no line alone looks random to Redact).
func keyBlock(lines int) (block string, body []string) {
	const b64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	x := uint32(7)
	for range lines {
		var l []byte
		for range 24 {
			x = x*1103515245 + 12345
			l = append(l, b64[(x>>16)%64])
		}
		body = append(body, string(l))
	}
	kind := "OPENSSH " + "PRIVATE KEY"
	return "-----BEGIN " + kind + "-----\n" + strings.Join(body, "\n") + "\n-----END " + kind + "-----\n", body
}

// A key block that straddles a piece boundary of a long message is never
// shown, small (the piece is extended to the block's start) or large (the
// part of it in the piece is masked).
func TestTranscriptTailKeyBlockAcrossPieces(t *testing.T) {
	for _, c := range []struct {
		name  string
		lines int
	}{{"small", 200}, {"large", 50000}} {
		t.Run(c.name, func(t *testing.T) {
			e := testEnv(t)
			block, body := keyBlock(c.lines)
			// The newest 31 KiB: ten long lines, so the 32 KiB cut falls
			// about 1 KiB inside the key block.
			tail := strings.Repeat("tail "+strings.Repeat("word ", 634)+"\n", 10)
			writeTail(t, e, "key", bigMessage("old", 100<<10)+block+tail)
			got, err := TranscriptTail(e, tailAdapter(), tailConv("key"), MaxTailLines)
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			for _, l := range got.Lines {
				seen[l.Text] = true
			}
			for _, b := range body {
				if seen[b] {
					t.Fatalf("key body line %q shown", b)
				}
			}
			if !seen["[redacted]"] || !strings.HasPrefix(got.Lines[len(got.Lines)-1].Text, "tail ") {
				t.Fatalf("%d lines, last %q", len(got.Lines), got.Lines[len(got.Lines)-1].Text)
			}
		})
	}
}

func codexTailAdapter() adapter.Adapter {
	return adapter.Adapter{Name: "codex", History: adapter.History{Locator: "~/.codex/sessions/*/*/*/*-{native_id}.jsonl", Parser: "codex-jsonl@1"}}
}

func codexLine(typ string, at time.Time, payload map[string]any) string {
	b, _ := json.Marshal(map[string]any{"timestamp": at.Format(time.RFC3339Nano), "type": typ, "payload": payload})
	return string(b) + "\n"
}

func codexMsg(role string, at time.Time, text string) string {
	part := "input_text"
	if role == "assistant" {
		part = "output_text"
	}
	return codexLine("response_item", at, map[string]any{"type": "message", "role": role,
		"content": []any{map[string]any{"type": part, "text": text}}})
}

// agents show --tail reads a Codex rollout found through the locator: only
// user and assistant text, redacted, even when the read window starts
// after the session metadata.
func TestTranscriptTailCodex(t *testing.T) {
	e := testEnv(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	var b strings.Builder
	b.WriteString(codexLine("session_meta", tailT0, map[string]any{"id": "c0dec0de-0000-4000-8000-000000000001", "cwd": "/w"}))
	b.WriteString(codexMsg("user", tailT0, "<environment_context>\n<cwd>/w</cwd>\n</environment_context>"))
	b.WriteString(codexMsg("user", tailT0, "early question"))
	for i := 0; i < 400; i++ { // ~400 KiB of tool output: past the first read window
		b.WriteString(codexLine("response_item", tailT0, map[string]any{"type": "function_call_output", "output": strings.Repeat("tool output ", 85)}))
	}
	b.WriteString(codexLine("response_item", tailT0, map[string]any{"type": "reasoning", "summary": []any{map[string]any{"type": "summary_text", "text": "thinking"}}}))
	b.WriteString(codexMsg("user", tailT0.Add(time.Minute), "use "+tok+" please"))
	b.WriteString(codexLine("event_msg", tailT0.Add(time.Minute), map[string]any{"type": "user_message", "message": "use " + tok + " please"}))
	b.WriteString(codexMsg("assistant", tailT0.Add(2*time.Minute), "done \x1b[31mred\x1b[0m"))
	writeTestFile(t, filepath.Join(e.Dirs.Home, ".codex/sessions/2026/11/02/rollout-2026-11-02T09-30-00-c0dec0de-0000-4000-8000-000000000001.jsonl"), b.String())
	c := conv.Conversation{ID: "01CODEX", Tool: "codex", NativeID: "c0dec0de-0000-4000-8000-000000000001", State: conv.StateStopped}
	got, err := TranscriptTail(e, codexTailAdapter(), c, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 2 || got.Lines[0].Role != "user" || got.Lines[0].Text != "use [redacted] please" ||
		got.Lines[1].Role != "assistant" || got.Lines[1].Text != "done red" || !got.Lines[1].At.Equal(tailT0.Add(2*time.Minute)) {
		t.Fatalf("lines %+v", got.Lines)
	}
	got, err = TranscriptTail(e, codexTailAdapter(), c, 20)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, l := range got.Lines {
		texts = append(texts, l.Role+": "+l.Text)
	}
	if strings.Join(texts, "|") != "user: early question|user: use [redacted] please|assistant: done red" {
		t.Fatalf("lines %q", texts)
	}
}

func agyStep(i int, typ string, at time.Time, extra map[string]any) string {
	m := map[string]any{"step_index": i, "source": "MODEL", "type": typ, "status": "DONE", "created_at": at.UTC().Format(time.RFC3339)}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b) + "\n"
}

// agents show --tail (and the conversations screen's preview) reads an agy
// transcript found through the locator's directory: only the user's
// request and the responses, redacted, even past the first read window.
func TestTranscriptTailAgy(t *testing.T) {
	e := testEnv(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	const id = "a9a9a9a9-0000-4000-8000-000000000001"
	var b strings.Builder
	b.WriteString(agyStep(0, "USER_INPUT", tailT0, map[string]any{"content": "<USER_REQUEST>\nearly question\n</USER_REQUEST>"}))
	for i := 1; i < 400; i++ {
		b.WriteString(agyStep(i, "VIEW_FILE", tailT0, map[string]any{"content": strings.Repeat("tool output ", 85)}))
	}
	b.WriteString(agyStep(400, "PLANNER_RESPONSE", tailT0, map[string]any{"thinking": "thinking", "tool_calls": []any{}}))
	b.WriteString(agyStep(401, "USER_INPUT", tailT0.Add(time.Minute), map[string]any{"content": "<USER_REQUEST>\nuse " + tok + " please\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nlocal time\n</ADDITIONAL_METADATA>"}))
	b.WriteString(agyStep(402, "PLANNER_RESPONSE", tailT0.Add(2*time.Minute), map[string]any{"content": "done \x1b[31mred\x1b[0m"}))
	writeTestFile(t, filepath.Join(e.Dirs.Home, ".gemini/antigravity-cli/brain", id, ".system_generated/logs/transcript.jsonl"), b.String())
	a := adapter.Adapter{Name: "agy", History: adapter.History{Locator: "~/.gemini/antigravity-cli/brain/{native_id}/.system_generated/logs/transcript.jsonl", Parser: "agy-history@1"}}
	c := conv.Conversation{ID: "01AGY", Tool: "agy", NativeID: id, State: conv.StateStopped}
	got, err := TranscriptTail(e, a, c, 20)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, l := range got.Lines {
		texts = append(texts, l.Role+": "+l.Text)
	}
	if strings.Join(texts, "|") != "user: early question|user: use [redacted] please|assistant: done red" {
		t.Fatalf("lines %q", texts)
	}
}

// The tail merges transcript_full.jsonl as the index does: steps only in
// it are shown, a step in both files once (its uncut copy).
func TestTranscriptTailAgyMergesFull(t *testing.T) {
	e := testEnv(t)
	const id = "a9a9a9a9-0000-4000-8000-000000000002"
	logs := filepath.Join(e.Dirs.Home, ".gemini/antigravity-cli/brain", id, ".system_generated/logs")
	u0 := agyStep(0, "USER_INPUT", tailT0, map[string]any{"content": "<USER_REQUEST>\nonly in full\n</USER_REQUEST>"})
	r1 := agyStep(1, "PLANNER_RESPONSE", tailT0.Add(time.Second), map[string]any{"content": "answer in both, uncut"})
	r1cut := agyStep(1, "PLANNER_RESPONSE", tailT0.Add(time.Second), map[string]any{"content": "answer in", "truncated_fields": []string{"content"}})
	u2 := agyStep(2, "USER_INPUT", tailT0.Add(2*time.Second), map[string]any{"content": "<USER_REQUEST>\nonly in main\n</USER_REQUEST>"})
	writeTestFile(t, filepath.Join(logs, "transcript_full.jsonl"), u0+r1)
	writeTestFile(t, filepath.Join(logs, "transcript.jsonl"), r1cut+u2)
	a := adapter.Adapter{Name: "agy", History: adapter.History{Locator: "~/.gemini/antigravity-cli/brain/{native_id}/.system_generated/logs/transcript.jsonl", Parser: "agy-history@1"}}
	got, err := TranscriptTail(e, a, conv.Conversation{ID: "01AGY2", Tool: "agy", NativeID: id}, 20)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, l := range got.Lines {
		texts = append(texts, l.Role+": "+l.Text)
	}
	if strings.Join(texts, "|") != "user: only in full|assistant: answer in both, uncut|user: only in main" {
		t.Fatalf("lines %q", texts)
	}
}
