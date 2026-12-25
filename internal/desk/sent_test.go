package desk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSentState(t *testing.T) {
	f := filepath.Join(t.TempDir(), "c.jsonl")
	user := func(content any) any {
		return map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}}
	}
	op := func(o string) any { return map[string]any{"type": "queue-operation", "operation": o} }
	writeLines(t, f, user("yes")) // the same text, sent earlier
	fi, err := os.Stat(f)
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	m := sentMark{After: fi.Size(), Sum: textSum("yes\r\n")}
	big := user(strings.Repeat("x", maxSentLine+10))
	parts := []any{map[string]any{"type": "image"}, map[string]any{"type": "text", "text": " yes "}}
	for name, c := range map[string]struct {
		lines []any
		want  string
	}{
		"nothing yet":   {nil, ""},
		"other text":    {[]any{user("yes and no")}, ""},
		"queued":        {[]any{op("enqueue")}, "queued"},
		"left the line": {[]any{op("enqueue"), op("dequeue")}, ""},
		"after compact": {[]any{op("enqueue"), big, op("dequeue"), user("yes")}, "seen"},
		"parts":         {[]any{user(parts)}, "seen"},
		"mid turn": {[]any{op("enqueue"), map[string]any{"type": "attachment",
			"attachment": map[string]any{"type": "queued_command", "prompt": "yes"}}, op("remove")}, "seen"},
	} {
		writeLines(t, f, c.lines...)
		added, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, append(append([]byte{}, old...), added...), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := sentState(f, m); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
