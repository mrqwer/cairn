package agents_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents"
)

func TestSuggestName(t *testing.T) {
	cases := []struct{ prompt, name, purpose string }{
		{"Please fix the login redirect loop on Safari. It started yesterday.", "fix login redirect loop safari", "fix the login redirect loop on Safari"},
		{"can you add a --json flag to ls?\nmore text", "add json flag ls", "add a --json flag to ls?"},
		{"   ", "", ""},
		{"Рефакторинг модуля оплаты", "рефакторинг модуля оплаты", "Рефакторинг модуля оплаты"},
	}
	for _, c := range cases {
		n, p := agents.SuggestName(c.prompt)
		if n != c.name || p != c.purpose {
			t.Errorf("SuggestName(%q) = %q, %q; want %q, %q", c.prompt, n, p, c.name, c.purpose)
		}
	}
}

func TestFirstPromptTolerant(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	data := "garbage\n" +
		`{"type":"user","message":{"role":"user","content":"<command-name>/clear</command-name>"}}` + "\n" +
		`{"role":"user","content":"first real prompt"}` + "\n" +
		`{"role":"user","content":"second"}` + "\n"
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := agents.FirstPrompt(p)
	if err != nil || got != "first real prompt" {
		t.Fatalf("%q %v", got, err)
	}
	codex := filepath.Join(t.TempDir(), "rollout.jsonl")
	data = `{"type":"session_meta","payload":{"id":"x"}}` + "\n" +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /p\n\n<INSTRUCTIONS>"}]}}` + "\n" +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>"}]}}` + "\n" +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"finish the gateway"}]}}` + "\n"
	if err := os.WriteFile(codex, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := agents.FirstPrompt(codex); err != nil || got != "finish the gateway" {
		t.Fatalf("codex: %q %v", got, err)
	}
	if _, err := agents.FirstPrompt(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestRealPrompt(t *testing.T) {
	for in, want := range map[string]string{
		"This session is being continued from a previous conversation that ran out of context.": "",
		"<pasted_content>log</pasted_content>":                                                  "",
		"<artifact-content-authored-by-others/> do it":                                          "do it",
		"<pasted_content a=\"b\">x\ny</pasted_content>\n\nreal one":                             "real one",
		"<div>broken</div> fix":                                                                 "<div>broken</div> fix",
		"plain":                                                                                 "plain",
	} {
		if got := agents.RealPrompt(in); got != want {
			t.Errorf("RealPrompt(%q) = %q, want %q", in, got, want)
		}
	}
}
