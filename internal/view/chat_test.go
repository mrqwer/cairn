package view

import (
	"os"

	"encoding/json"
	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func claudeToolLine(i int, tok string) string {
	b, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": tailT0.Add(time.Duration(i) * time.Second).Format(time.RFC3339),
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "t", "name": "Bash",
			"input": map[string]any{"command": "echo " + tok + " \x1b[31m"}}}}})
	return string(b) + "\n"
}

func TestChatRedacts(t *testing.T) {
	e := testEnv(t)
	key := "sk-ant-api03-" + strings.Repeat("Ab1_", 10)
	blob := strings.Repeat("Zq9", 4)
	writeTail(t, e, "n1", "use "+key+"\nand \x1b[31mred\x1b[0m session_blob="+blob)
	p := filepath.Join(e.Dirs.Home, "t", "n1.jsonl")
	writeTestFile(t, p, readFile(t, p)+claudeToolLine(5, key))
	got, err := ConvChat(e, tailAdapter(), tailConv("n1"), 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	// A tool input is JSON text, so its escape shows as the six characters \u001b: no control byte.
	for _, bad := range []string{key, blob} {
		if strings.Contains(string(b), bad) {
			t.Fatalf("%q leaked: %s", bad, b)
		}
	}
	for _, m := range got.Msgs {
		if strings.ContainsAny(m.Text+m.Summary, "\x1b\x07") {
			t.Fatalf("control byte: %q", m)
		}
	}
	if !got.Full || len(got.Msgs) != 2 || got.Msgs[1].Kind != "tool_use" || !strings.Contains(got.Msgs[1].Summary, "Bash") ||
		!strings.Contains(got.Msgs[0].Text, "[redacted]") || !strings.Contains(got.Msgs[0].Text, "\nand red") {
		t.Fatalf("chat %s", b)
	}
}

func TestChatFallbackAgy(t *testing.T) {
	e := testEnv(t)
	const id = "a9a9a9a9-0000-4000-8000-000000000002"
	body := agyStep(0, "USER_INPUT", tailT0, map[string]any{"content": "<USER_REQUEST>\nhello\n</USER_REQUEST>"}) +
		agyStep(1, "PLANNER_RESPONSE", tailT0.Add(time.Second), map[string]any{"content": "hi there"})
	writeTestFile(t, filepath.Join(e.Dirs.Home, ".gemini/antigravity-cli/brain", id, ".system_generated/logs/transcript.jsonl"), body)
	a := agyAdapter()
	c := agyConv(id)
	got, err := ConvChat(e, a, c, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if got.Full || got.Prev != 0 || len(got.Msgs) != 2 || got.Msgs[0].Role != "user" || got.Msgs[0].Text != "hello" ||
		got.Msgs[1].Text != "hi there" || got.Msgs[1].Kind != "text" {
		t.Fatalf("chat %+v", got)
	}
}

func TestChatPagesAndNoTranscript(t *testing.T) {
	e := testEnv(t)
	var texts []string
	for i := 0; i < 30; i++ {
		texts = append(texts, "m"+string(rune('A'+i%26))+strings.Repeat("x", i))
	}
	writeTail(t, e, "n2", texts...)
	var all []string
	before := int64(0)
	for pages := 0; pages < 10; pages++ {
		got, err := ConvChat(e, tailAdapter(), tailConv("n2"), before, 7)
		if err != nil {
			t.Fatal(err)
		}
		var ts []string
		for _, m := range got.Msgs {
			ts = append(ts, m.Text)
		}
		all = append(ts, all...)
		if got.Prev == 0 {
			break
		}
		before = got.Prev
	}
	if strings.Join(all, "|") != strings.Join(texts, "|") {
		t.Fatalf("pages %q", all)
	}
	got, err := ConvChat(e, tailAdapter(), tailConv("missing"), 0, 5)
	if err != nil || !got.Full || len(got.Msgs) != 0 {
		t.Fatalf("no transcript: %+v %v", got, err)
	}
	if _, err := ConvChat(e, tailAdapter(), tailConv("n2"), -1, 5); err == nil {
		t.Fatal("before -1")
	}
	if _, err := ConvChat(e, tailAdapter(), tailConv("n2"), 0, 201); err == nil {
		t.Fatal("n 201")
	}
}

func agyAdapter() adapter.Adapter {
	return adapter.Adapter{Name: "agy", History: adapter.History{Locator: "~/.gemini/antigravity-cli/brain/{native_id}/.system_generated/logs/transcript.jsonl", Parser: "agy-history@1"}}
}

func agyConv(id string) conv.Conversation {
	return conv.Conversation{ID: "01AGY", Tool: "agy", NativeID: id, State: conv.StateStopped}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestChatRedactsBeforeCap (ruling L): a token across the EntryTextMax
// cut is masked whole, not cut into a fragment the redaction no longer
// knows; the shown text still fits EntryTextMax.
func TestChatRedactsBeforeCap(t *testing.T) {
	e := testEnv(t)
	tok := "ghp_" + strings.Repeat("aB3", 12)
	pad := strings.Repeat("lorem ipsum ", index.EntryTextMax/12)
	pad = pad[:index.EntryTextMax-12] + " "
	writeTail(t, e, "n1", pad+tok+" tail")
	got, err := ConvChat(e, tailAdapter(), tailConv("n1"), 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Msgs) != 1 {
		t.Fatalf("msgs %d", len(got.Msgs))
	}
	txt := got.Msgs[0].Text
	if strings.Contains(txt, "ghp_aB3") || len(txt) > index.EntryTextMax {
		t.Fatalf("len %d, end %q", len(txt), txt[len(txt)-40:])
	}
}
