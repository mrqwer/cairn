package index_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
)

func codexParser(t *testing.T) index.Parser {
	t.Helper()
	p, err := index.ParserFor(index.Parsers(), "codex-jsonl@1")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "codex-jsonl@1" {
		t.Fatalf("name %q", p.Name())
	}
	return p
}

func messageLines(tr index.Transcript) string {
	var texts []string
	for _, m := range tr.Messages {
		texts = append(texts, m.Role+": "+m.Text)
	}
	return strings.Join(texts, "\n")
}

// The fixture is synthetic, shaped like Codex CLI rollout files: session
// metadata, injected context, tool calls and outputs, reasoning, events
// that repeat the messages, an image with its tags, unknown records.
func TestParseCodexFixture(t *testing.T) {
	f, err := os.Open("testdata/codex/basic.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	tr, err := codexParser(t).Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	if tr.NativeID != "7a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d" || tr.Cwd != "/home/u/projects/demo" {
		t.Fatalf("ids: %q %q", tr.NativeID, tr.Cwd)
	}
	if tr.FirstPrompt != "Fix the flaky login test in the auth module" {
		t.Fatalf("first prompt %q", tr.FirstPrompt)
	}
	if want := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC); !tr.StartedAt.Equal(want) {
		t.Fatalf("started %v", tr.StartedAt)
	}
	if want := time.Date(2026, 10, 1, 9, 10, 0, 0, time.UTC); !tr.EndedAt.Equal(want) {
		t.Fatalf("ended %v", tr.EndedAt)
	}
	want := strings.Join([]string{
		"user: Fix the flaky login test in the auth module",
		"assistant: I will look at the retry logic.",
		"user: why does this screen still say retry?",
		"assistant: The retry window was too short; fixed.",
	}, "\n")
	if got := messageLines(tr); got != want {
		t.Fatalf("messages:\n%s", got)
	}
	if tr.Skipped != 0 || tr.Truncated {
		t.Fatalf("skipped %d truncated %v", tr.Skipped, tr.Truncated)
	}
	for _, m := range tr.Messages {
		if strings.Contains(m.Text, "not indexed") || strings.Contains(m.Text, "base64") {
			t.Fatalf("indexed non-conversation text: %q", m.Text)
		}
	}
}

// A file of the first rollout layout (no session_meta wrapper: a header
// object, then response items at the top level, no per-line times) still
// gives its id, start time and messages.
func TestParseCodexLegacyLayout(t *testing.T) {
	in := `{"id":"0f0f0f0f-1111-4222-8333-444455556666","timestamp":"2025-04-01T10:00:00.000Z","instructions":null}
{"record_type":"state"}
{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>\n</environment_context>"}]}
{"type":"message","role":"user","content":[{"type":"input_text","text":"rename the config loader"}]}
{"type":"reasoning","id":"r1","summary":[{"type":"summary_text","text":"hidden"}]}
{"type":"function_call","name":"shell","arguments":"{}","call_id":"c1"}
{"type":"function_call_output","call_id":"c1","output":"hidden"}
{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Renamed."}]}
`
	tr, err := codexParser(t).Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if tr.NativeID != "0f0f0f0f-1111-4222-8333-444455556666" || tr.Cwd != "" || tr.FirstPrompt != "rename the config loader" {
		t.Fatalf("transcript %+v", tr)
	}
	if want := time.Date(2025, 4, 1, 10, 0, 0, 0, time.UTC); !tr.StartedAt.Equal(want) {
		t.Fatalf("started %v", tr.StartedAt)
	}
	if got := messageLines(tr); got != "user: rename the config loader\nassistant: Renamed." || tr.Skipped != 0 {
		t.Fatalf("messages %q skipped %d", got, tr.Skipped)
	}
}

// A file can hold more than one session_meta (a fork carries its
// parent's); the first names the conversation. turn_context gives the
// directory when session_meta has none.
func TestParseCodexFirstMetaWinsAndTurnContextCwd(t *testing.T) {
	in := `{"timestamp":"2026-10-01T09:00:00Z","type":"session_meta","payload":{"id":"aaaa","timestamp":"2026-10-01T09:00:00Z"}}
{"timestamp":"2026-10-01T09:00:01Z","type":"session_meta","payload":{"id":"bbbb","cwd":"/parent"}}
{"timestamp":"2026-10-01T09:00:02Z","type":"turn_context","payload":{"cwd":"/w/sub"}}
`
	tr, err := codexParser(t).Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if tr.NativeID != "aaaa" || tr.Cwd != "/parent" {
		t.Fatalf("ids %q %q", tr.NativeID, tr.Cwd)
	}
	in = `{"timestamp":"2026-10-01T09:00:00Z","type":"session_meta","payload":{"id":"aaaa"}}
{"timestamp":"2026-10-01T09:00:02Z","type":"turn_context","payload":{"cwd":"/w/sub"}}
`
	tr, err = codexParser(t).Parse(strings.NewReader(in))
	if err != nil || tr.NativeID != "aaaa" || tr.Cwd != "/w/sub" {
		t.Fatalf("turn_context cwd: %+v %v", tr, err)
	}
}

// codexGarbage is a rollout with a truncated line, an unknown record,
// binary junk and one huge line, streamed without holding it.
func codexGarbage(huge int) io.Reader {
	meta := `{"timestamp":"2026-10-01T09:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":"/w"}}` + "\n"
	good := `{"timestamp":"2026-10-01T09:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello there"}]}}` + "\n"
	return io.MultiReader(
		strings.NewReader(meta),
		strings.NewReader(good),
		strings.NewReader(`{"timestamp":"2026-10-01T09:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_te`+"\n"),
		strings.NewReader(`{"timestamp":"2026-10-01T09:00:02Z","type":"future_record","payload":{"x":1}}`+"\n"),
		bytes.NewReader([]byte{0, 1, 2, 0xff, 0xfe, '\n'}),
		strings.NewReader(`{"timestamp":"2026-10-01T09:00:03Z","type":"response_item","payload":{"type":"function_call_output","output":"`),
		&repeatReader{b: 'a', n: huge},
		strings.NewReader("\"}}\n"),
		strings.NewReader(`{"timestamp":"2026-10-01T09:00:04Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"still parsed"}]}}`),
	)
}

func codexAlloc(t *testing.T, huge int) (index.Transcript, uint64) {
	t.Helper()
	p := codexParser(t)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	tr, err := p.Parse(codexGarbage(huge))
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	return tr, after.TotalAlloc - before.TotalAlloc
}

func TestParseCodexTolerantGarbage(t *testing.T) {
	tr, alloc10 := codexAlloc(t, 10<<20)
	if got := messageLines(tr); got != "user: hello there\nassistant: still parsed" {
		t.Fatalf("messages %q", got)
	}
	if tr.Skipped != 3 {
		t.Fatalf("skipped %d, want 3", tr.Skipped)
	}
	if want := time.Date(2026, 10, 1, 9, 0, 4, 0, time.UTC); !tr.EndedAt.Equal(want) {
		t.Fatalf("ended %v", tr.EndedAt)
	}
	_, alloc40 := codexAlloc(t, 40<<20)
	if alloc10 > 4*index.MaxLine || alloc40 > alloc10+(1<<20) {
		t.Fatalf("allocated %d bytes for 10 MB and %d for 40 MB: not bounded by MaxLine %d", alloc10, alloc40, index.MaxLine)
	}
}

func TestParseCodexNotATranscript(t *testing.T) {
	for name, in := range map[string]string{
		"garbage": "not json\n\x00\x01\n",
		"empty":   "",
		"claude":  `{"type":"user","sessionId":"s1","cwd":"/w","timestamp":"2026-10-01T09:00:00Z","message":{"role":"user","content":"hi"}}` + "\n",
		"unknown": `{"timestamp":"2026-10-01T09:00:00Z","type":"future_record","payload":{}}` + "\n",
	} {
		if _, err := codexParser(t).Parse(strings.NewReader(in)); !errors.Is(err, index.ErrNoTranscript) {
			t.Errorf("%s: err %v", name, err)
		}
	}
}

// A pasted screenshot is a data URL; its base64 is dropped while reading,
// so the line stays under MaxLine and its text is kept.
func TestParseCodexLongImageLine(t *testing.T) {
	meta := `{"timestamp":"2026-10-01T09:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":"/w"}}` + "\n"
	head := `{"timestamp":"2026-10-01T09:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<image name=[Image #1]>"},{"type":"input_image","image_url":"data:image/png;base64,`
	mid := `","detail":"auto"},{"type":"input_text","text":"</image>"},{"type":"input_text","text":"what is wrong in this screenshot"}]}}` + "\n"
	ev := `{"timestamp":"2026-10-01T09:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"what is wrong in this screenshot","images":["data:image/png;base64,`
	r := io.MultiReader(strings.NewReader(meta), strings.NewReader(head), &repeatReader{b: 'Q', n: 6 << 20}, strings.NewReader(mid),
		strings.NewReader(ev), &repeatReader{b: 'Q', n: 6 << 20}, strings.NewReader(`"]}}`+"\n"))
	tr, err := codexParser(t).Parse(r)
	if err != nil {
		t.Fatal(err)
	}
	if tr.FirstPrompt != "what is wrong in this screenshot" || tr.Skipped != 0 || len(tr.Messages) != 1 {
		t.Fatalf("transcript %+v", tr)
	}
}

// A session_meta line over MaxLine still gives the id, directory and time
// from its head; it is not ErrNoTranscript.
func TestParseCodexOverlongMetaKeepsMetadata(t *testing.T) {
	head := `{"timestamp":"2026-10-01T09:00:00Z","type":"session_meta","payload":{"session_id":"root","id":"s1","timestamp":"2026-10-01T09:00:00Z","cwd":"/w","base_instructions":{"text":"`
	r := io.MultiReader(strings.NewReader(head), &repeatReader{b: 'a', n: 6 << 20}, strings.NewReader("\"}}}\n"))
	tr, err := codexParser(t).Parse(r)
	if err != nil {
		t.Fatal(err)
	}
	if tr.NativeID != "s1" || tr.Cwd != "/w" || tr.StartedAt.IsZero() || tr.Skipped != 1 || len(tr.Messages) != 0 {
		t.Fatalf("transcript %+v", tr)
	}
	// An over-long tool output says nothing about the session's identity.
	head = `{"timestamp":"2026-10-01T09:00:00Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","id":"zz","cwd":"/x","output":"`
	r = io.MultiReader(strings.NewReader(head), &repeatReader{b: 'a', n: 6 << 20}, strings.NewReader("\"}}\n"))
	tr, err = codexParser(t).Parse(r)
	if err != nil || tr.NativeID != "" || tr.Cwd != "" || tr.StartedAt.IsZero() || tr.Skipped != 1 {
		t.Fatalf("tool output: %+v %v", tr, err)
	}
}

// Only the known injected wrappers are dropped; a prompt that starts with
// '<' or '#' is the user's.
func TestParseCodexKeepsAngleBracketPrompts(t *testing.T) {
	msg := func(text string) string {
		return `{"timestamp":"2026-10-01T09:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":` + jsonString(text) + `}]}}` + "\n"
	}
	in := msg("<user_instructions>x</user_instructions>") + msg("<turn_aborted>x</turn_aborted>") +
		msg("<subagent_notification>x</subagent_notification>") + msg("<skill>x</skill>") +
		msg("<div>layout broken</div> please fix") + msg("# Heading in my prompt")
	tr, err := codexParser(t).Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got := messageLines(tr); got != "user: <div>layout broken</div> please fix\nuser: # Heading in my prompt" {
		t.Fatalf("messages %q", got)
	}
}

func TestParseCodexTextBoundedByMaxText(t *testing.T) {
	msg := strings.Repeat("x", 1000)
	parts := []io.Reader{strings.NewReader(`{"timestamp":"2026-10-01T09:00:00Z","type":"session_meta","payload":{"id":"s1"}}` + "\n")}
	for i := 0; i < index.MaxText/1000+2000; i++ {
		parts = append(parts, strings.NewReader(`{"timestamp":"2026-10-01T09:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"`+msg+`"}]}}`+"\n"))
	}
	parts = append(parts, strings.NewReader(`{"timestamp":"2026-10-02T09:00:00Z","type":"event_msg","payload":{"type":"task_complete"}}`+"\n"))
	tr, err := codexParser(t).Parse(io.MultiReader(parts...))
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, m := range tr.Messages {
		total += len(m.Text)
	}
	if total > index.MaxText+1000 || !tr.Truncated {
		t.Fatalf("kept %d bytes of text, truncated %v", total, tr.Truncated)
	}
	if want := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC); !tr.EndedAt.Equal(want) {
		t.Fatalf("ended %v", tr.EndedAt)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Injected context is recognised per content part and only as a whole
// part: a wrapper part beside real text drops only the wrapper, and a
// prompt that merely starts like a wrapper is the user's.
func TestParseCodexWrappersWholePartOnly(t *testing.T) {
	msg := func(parts ...string) string {
		var ps []string
		for _, p := range parts {
			ps = append(ps, `{"type":"input_text","text":`+jsonString(p)+`}`)
		}
		return `{"timestamp":"2026-10-01T09:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[` + strings.Join(ps, ",") + `]}}` + "\n"
	}
	agents := "# AGENTS.md instructions for /w\n\n<INSTRUCTIONS>\nrules\n</INSTRUCTIONS>"
	in := msg("<environment_context>\n  <cwd>/w</cwd>\n</environment_context>", "real text beside context") +
		msg("<skill> tags confuse me, explain them") +
		msg("<skill>\n<name>x</name>\nbody\n</skill>") +
		msg("# AGENTS.md instructions are confusing, help") +
		msg(agents) +
		msg(agents, "after the rules") +
		msg("<turn_aborted>\ninterrupted\n</turn_aborted>")
	tr, err := codexParser(t).Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"user: real text beside context",
		"user: <skill> tags confuse me, explain them",
		"user: # AGENTS.md instructions are confusing, help",
		"user: after the rules",
	}, "\n")
	if got := messageLines(tr); got != want {
		t.Fatalf("messages:\n%s", got)
	}
	if tr.FirstPrompt != "real text beside context" {
		t.Fatalf("first prompt %q", tr.FirstPrompt)
	}
}
