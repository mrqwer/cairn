package index_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/fsx"
)

func TestTitlesFromFirstPromptAndMtime(t *testing.T) {
	e := newEnv(t)
	long := "please\nfix   the login flow " + strings.Repeat("and more words ", 10)
	p1 := e.writeClaude(t, uuid(1), "/w", t0, long, "ok")
	e.writeClaude(t, uuid(2), "/w", t0) // no user prompt: an empty file
	if err := os.WriteFile(filepath.Join(e.home, ".claude/projects/-home-u-demo", uuid(2)+".jsonl"),
		[]byte(line("assistant", "assistant", uuid(2), "/w", t0, "hello")), 0o600); err != nil {
		t.Fatal(err)
	}
	mt := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p1, mt, mt); err != nil {
		t.Fatal(err)
	}
	cs := []conv.Conversation{
		{ID: "A", Tool: "claude", NativeID: uuid(1), TranscriptRef: p1},
		{ID: "B", Tool: "claude", NativeID: uuid(2)}, // located through the adapter
		{ID: "C", Tool: "claude", NativeID: uuid(3)}, // no transcript
	}
	tt := index.Titles{File: filepath.Join(e.home, "cache/cairn/agents/titles.json"), Root: fsx.Root{Dir: "/"}, Home: e.home}
	as := []adapter.Adapter{claudeAdapter()}
	got := tt.Lookup(as, cs)
	a := got["A"]
	if want := "please fix the login flow and more words and more words and…"; a.Title != want || len([]rune(a.Title)) != index.TitleMax {
		t.Fatalf("title %q (%d), want %q", a.Title, len([]rune(a.Title)), want)
	}
	if !a.LastActive.Equal(mt) || a.NoPrompt {
		t.Fatalf("A %+v", a)
	}
	if b := got["B"]; b.Title != "" || !b.NoPrompt || b.LastActive.IsZero() {
		t.Fatalf("B %+v", b)
	}
	if c, ok := got["C"]; ok {
		t.Fatalf("C has no transcript: %+v", c)
	}
	if _, err := os.Stat(tt.File); err != nil {
		t.Fatalf("no cache: %v", err)
	}

	// A known title is kept from the cache (the transcript is not read
	// again); the last activity follows the file.
	writeLines(t, p1, uuid(1), "/w", t0, "another first prompt")
	mt2 := mt.Add(time.Hour)
	if err := os.Chtimes(p1, mt2, mt2); err != nil {
		t.Fatal(err)
	}
	// B gets its first prompt: read again because the file changed.
	writeLines(t, filepath.Join(e.home, ".claude/projects/-home-u-demo", uuid(2)+".jsonl"), uuid(2), "/w", t0, "now a prompt")
	got = tt.Lookup(as, cs)
	if a := got["A"]; !strings.HasPrefix(a.Title, "please fix") || !a.LastActive.Equal(mt2) {
		t.Fatalf("A again %+v", a)
	}
	if b := got["B"]; b.Title != "now a prompt" || b.NoPrompt {
		t.Fatalf("B again %+v", b)
	}
}

func TestTitleIsRedactedAndOneLine(t *testing.T) {
	if got := index.Title("use key sk-ant-api03-" + strings.Repeat("x", 40) + "\tnow"); strings.Contains(got, "xxxx") || strings.ContainsAny(got, "\t\n") {
		t.Fatalf("title %q", got)
	}
}
