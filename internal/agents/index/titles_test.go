package index_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/fsx"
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
	if got := index.Title("use key sk-ant-api03-"+strings.Repeat("x", 40)+"\tnow", nil); strings.Contains(got, "xxxx") || strings.ContainsAny(got, "\t\n") {
		t.Fatalf("title %q", got)
	}
}

func TestTitleRedactsAdapterSecretFields(t *testing.T) {
	if got := index.Title("vault_otp: declared-field-value please", []string{"vault_otp"}); strings.Contains(got, "declared-field-value") {
		t.Fatalf("title %q", got)
	}
	e := newEnv(t)
	p := e.writeClaude(t, uuid(1), "/w", t0, "vault_otp: declared-field-value", "ok")
	a := claudeAdapter()
	a.History.SecretFields = []string{"vault_otp"}
	tt := index.Titles{File: filepath.Join(e.home, "cache/titles.json"), Root: fsx.Root{Dir: "/"}, Home: e.home}
	got := tt.Lookup([]adapter.Adapter{a}, []conv.Conversation{{ID: "A", Tool: "claude", NativeID: uuid(1), TranscriptRef: p}})
	if strings.Contains(got["A"].Title, "declared-field-value") || got["A"].Title == "" {
		t.Fatalf("title %q", got["A"].Title)
	}
}

// A transcript that fails to read (here a symlink, refused) is not "no
// prompt" and is not cached: it is read again once it is readable.
func TestTitlesUnreadableTranscriptIsNotNoPrompt(t *testing.T) {
	e := newEnv(t)
	real := e.writeClaude(t, uuid(1), "/w", t0, "the real prompt", "ok")
	link := filepath.Join(e.home, "link.jsonl")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	tt := index.Titles{File: filepath.Join(e.home, "cache/titles.json"), Root: fsx.Root{Dir: "/"}, Home: e.home}
	as := []adapter.Adapter{claudeAdapter()}
	c := conv.Conversation{ID: "A", Tool: "claude", NativeID: uuid(1), TranscriptRef: link}
	got := tt.Lookup(as, []conv.Conversation{c})
	if a, ok := got["A"]; !ok || a.NoPrompt || a.Title != "" || a.LastActive.IsZero() {
		t.Fatalf("unreadable: %+v %v", a, ok)
	}
	c.TranscriptRef = real
	if a := tt.Lookup(as, []conv.Conversation{c})["A"]; a.Title != "the real prompt" {
		t.Fatalf("readable again: %+v", a)
	}
}

// A conversation without a transcript is looked for again only after an
// hour or when its record shows newer activity.
func TestTitlesMissingTranscriptIsCachedForAWhile(t *testing.T) {
	e := newEnv(t)
	now := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	tt := index.Titles{File: filepath.Join(e.home, "cache/titles.json"), Root: fsx.Root{Dir: "/"}, Home: e.home,
		Now: func() time.Time { return now }}
	as := []adapter.Adapter{claudeAdapter()}
	c := conv.Conversation{ID: "A", Tool: "claude", NativeID: uuid(1), LastActivityAt: now.Add(-time.Hour)}
	if got := tt.Lookup(as, []conv.Conversation{c}); len(got) != 0 {
		t.Fatalf("no transcript yet: %+v", got)
	}
	e.writeClaude(t, uuid(1), "/w", t0, "late prompt", "ok")
	now = now.Add(10 * time.Minute)
	if got := tt.Lookup(as, []conv.Conversation{c}); len(got) != 0 {
		t.Fatalf("looked for again within the hour: %+v", got)
	}
	c.LastActivityAt = now.Add(-time.Minute) // the record moved
	if got := tt.Lookup(as, []conv.Conversation{c}); got["A"].Title != "late prompt" {
		t.Fatalf("activity: %+v", got)
	}
	c2 := conv.Conversation{ID: "B", Tool: "claude", NativeID: uuid(2)}
	tt.Lookup(as, []conv.Conversation{c2})
	e.writeClaude(t, uuid(2), "/w", t0, "second", "ok")
	now = now.Add(2 * time.Hour)
	if got := tt.Lookup(as, []conv.Conversation{c2}); got["B"].Title != "second" {
		t.Fatalf("after an hour: %+v", got)
	}
}

// A title cached by an older rule (no version) is derived again once, so
// a compaction summary cached as a title gives way to the real prompt.
func TestTitlesOldCacheIsReread(t *testing.T) {
	e := newEnv(t)
	p := e.writeClaude(t, uuid(1), "/w", t0, "This session is being continued from a previous conversation that ran out of context.", "ok", "the real ask")
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(e.home, "cache/titles.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"A":{"native":"` + uuid(1) + `","path":"` + p + `","size":` + strconv.FormatInt(fi.Size(), 10) +
		`,"mtime":"` + fi.ModTime().UTC().Format(time.RFC3339Nano) + `","title":"This session is being continued"}}`
	if err := os.WriteFile(file, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	tt := index.Titles{File: file, Root: fsx.Root{Dir: "/"}, Home: e.home}
	got := tt.Lookup([]adapter.Adapter{claudeAdapter()}, []conv.Conversation{{ID: "A", Tool: "claude", NativeID: uuid(1), TranscriptRef: p}})
	if got["A"].Title != "the real ask" {
		t.Fatalf("old cached title kept: %+v", got["A"])
	}
}

// A conversation continued after compaction (its first user message the
// summary, no prompt after it) is not empty and is titled from the
// summary; one whose only user message is pasted text is not empty either.
func TestTitlesContinuedIsNotEmpty(t *testing.T) {
	e := newEnv(t)
	p1 := e.writeClaude(t, uuid(1), "/w", t0, "This session is being continued from a previous conversation that ran out of context.\nSummary:\nPort the retry loop to the new client.", "on it")
	p2 := e.writeClaude(t, uuid(2), "/w", t0, "<pasted_content>a log</pasted_content>", "ok")
	tt := index.Titles{File: filepath.Join(e.home, "cache/titles.json"), Root: fsx.Root{Dir: "/"}, Home: e.home}
	got := tt.Lookup([]adapter.Adapter{claudeAdapter()}, []conv.Conversation{
		{ID: "A", Tool: "claude", NativeID: uuid(1), TranscriptRef: p1},
		{ID: "B", Tool: "claude", NativeID: uuid(2), TranscriptRef: p2}})
	if a := got["A"]; a.NoPrompt || a.Title != "Port the retry loop to the new client." {
		t.Fatalf("continued: %+v", a)
	}
	if b := got["B"]; b.NoPrompt || b.Title != "" {
		t.Fatalf("pasted only: %+v", b)
	}
}
