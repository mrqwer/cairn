package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/fsx"
)

const (
	claudeUser    = `{"type":"user","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"fix it"}}`
	claudeAsst    = `{"type":"assistant","timestamp":"2026-12-01T10:00:05Z","message":{"id":"m1","model":"claude-opus-4-5","usage":{"input_tokens":10,"cache_read_input_tokens":150000,"cache_creation_input_tokens":20000,"output_tokens":300}}}`
	claudeSide    = `{"type":"assistant","isSidechain":true,"timestamp":"2026-12-01T10:00:06Z","message":{"id":"m2","model":"claude-haiku","usage":{"input_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`
	claudeSynth   = `{"type":"assistant","timestamp":"2026-12-01T10:00:07Z","message":{"id":"m3","model":"<synthetic>","usage":{"input_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`
	claudeBound   = `{"type":"system","subtype":"compact_boundary","timestamp":"2026-12-01T11:00:00Z","compactMetadata":{"trigger":"auto","preTokens":190000}}`
	claudeSummary = `{"type":"user","isCompactSummary":true,"timestamp":"2026-12-01T11:00:01Z","message":{"role":"user","content":"This session is being continued from a previous conversation that ran out of context.\nKey: token=sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}}`
	claudeOldSum  = `{"type":"user","timestamp":"2026-12-02T09:00:00Z","message":{"role":"user","content":"This session is being continued from a previous conversation. Old style."}}`
	codexTurn     = `{"timestamp":"2026-12-01T10:00:00Z","type":"turn_context","payload":{"cwd":"/x","model":"gpt-5-codex"}}`
	codexTokens   = `{"timestamp":"2026-12-01T10:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":900000},"last_token_usage":{"input_tokens":136000,"cached_input_tokens":100000,"output_tokens":500},"model_context_window":272000}}}`
	codexNull     = `{"timestamp":"2026-12-01T10:00:06Z","type":"event_msg","payload":{"type":"token_count","info":null}}`
	codexCompact  = `{"timestamp":"2026-12-01T12:00:00Z","type":"compacted","payload":{"message":"summary of the work so far","replacement_history":[]}}`
)

func writeLines(t *testing.T, p string, lines ...string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendLines(t *testing.T, p string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}

func TestCtxClaude(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.jsonl")
	writeLines(t, p, claudeUser, claudeAsst, claudeSide, claudeSynth)
	cc := CtxCache{File: filepath.Join(dir, "cache", "ctx.json"), Root: fsx.Root{Dir: "/"}}
	f := []CtxFile{{Key: "c1", Path: p, Parser: "claude-jsonl@1"}}
	got := cc.Read(f)["c1"]
	if got.Model != "claude-opus-4-5" || got.Tokens != 170010 || got.Compactions != 0 || got.SummaryAt != 0 {
		t.Fatalf("first read: %+v", got)
	}

	// A compaction: counted once (boundary + summary), tokens unknown
	// until the next turn.
	appendLines(t, p, claudeBound, claudeSummary)
	got = cc.Read(f)["c1"]
	want := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	if got.Compactions != 1 || got.Tokens != 0 || !got.LastCompact.Equal(want) || got.SummaryAt == 0 {
		t.Fatalf("after compaction: %+v", got)
	}
	sum, err := CtxSummary(p, "claude-jsonl@1", got.SummaryAt, nil)
	if err != nil || !strings.HasPrefix(sum, "This session is being continued") || strings.Contains(sum, "AAAAAAAAAAAAAAAAAAAA") {
		t.Fatalf("summary %q %v (want it redacted)", sum, err)
	}

	// An old-style summary alone counts too; a new turn brings tokens back.
	appendLines(t, p, claudeOldSum, claudeAsst)
	got = cc.Read(f)["c1"]
	if got.Compactions != 2 || got.Tokens != 170010 {
		t.Fatalf("after old summary: %+v", got)
	}

	// The same result from a fresh cache (one read of the whole file).
	fresh := CtxCache{File: filepath.Join(dir, "other.json"), Root: fsx.Root{Dir: "/"}}
	if g2 := fresh.Read(f)["c1"]; g2 != got {
		t.Fatalf("incremental %+v != whole %+v", got, g2)
	}

	// A file that shrank is read again from the start.
	writeLines(t, p, claudeUser)
	if got = cc.Read(f)["c1"]; got != (Ctx{}) {
		t.Fatalf("after shrink: %+v", got)
	}
}

func TestCtxIncompleteLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.jsonl")
	half := claudeAsst[:40]
	if err := os.WriteFile(p, []byte(claudeUser+"\n"+half), 0o600); err != nil {
		t.Fatal(err)
	}
	cc := CtxCache{File: filepath.Join(dir, "ctx.json"), Root: fsx.Root{Dir: "/"}}
	f := []CtxFile{{Key: "c", Path: p, Parser: "claude-jsonl@1"}}
	if got := cc.Read(f)["c"]; got.Tokens != 0 {
		t.Fatalf("half a line read: %+v", got)
	}
	if err := os.WriteFile(p, []byte(claudeUser+"\n"+claudeAsst+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := cc.Read(f)["c"]; got.Tokens != 170010 {
		t.Fatalf("completed line not read: %+v", got)
	}
}

func TestCtxCodex(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "rollout-x.jsonl")
	writeLines(t, p, codexTurn, codexTokens, codexNull)
	cc := CtxCache{File: filepath.Join(dir, "ctx.json"), Root: fsx.Root{Dir: "/"}}
	f := []CtxFile{{Key: "x", Path: p, Parser: "codex-jsonl@1"}}
	got := cc.Read(f)["x"]
	// The null info line is the last token_count: it keeps nothing new,
	// and the earlier counts stay.
	if got.Model != "gpt-5-codex" || got.Window != 272000 {
		t.Fatalf("codex: %+v", got)
	}
	appendLines(t, p, codexTokens)
	if got = cc.Read(f)["x"]; got.Tokens != 136000 || Pct(got.Tokens, got.Window) != 50 {
		t.Fatalf("codex tokens: %+v", got)
	}
	appendLines(t, p, codexCompact)
	got = cc.Read(f)["x"]
	if got.Compactions != 1 || got.Tokens != 0 || got.LastCompact.Hour() != 12 {
		t.Fatalf("codex compaction: %+v", got)
	}
	if s, _ := CtxSummary(p, "codex-jsonl@1", got.SummaryAt, nil); s != "summary of the work so far" {
		t.Fatalf("codex summary %q", s)
	}
}

func TestCtxOtherParserAndMissing(t *testing.T) {
	dir := t.TempDir()
	cc := CtxCache{File: filepath.Join(dir, "ctx.json"), Root: fsx.Root{Dir: "/"}}
	got := cc.Read([]CtxFile{{Key: "a", Path: filepath.Join(dir, "x"), Parser: "agy@1"}, {Key: "b", Path: filepath.Join(dir, "gone.jsonl"), Parser: "claude-jsonl@1"}})
	if len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
	if Pct(0, 100) != -1 || Pct(5, 0) != -1 || Pct(95, 100) != 95 || Pct(150, 100) != 100 {
		t.Fatal("Pct")
	}
}

func TestCtxSkipsUnchangedMTime(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.jsonl")
	writeLines(t, p, claudeUser, claudeAsst)
	cc := CtxCache{File: filepath.Join(dir, "ctx.json"), Root: fsx.Root{Dir: "/"}}
	fi, _ := os.Stat(p)
	f := []CtxFile{{Key: "c", Path: p, Parser: "claude-jsonl@1", MTime: fi.ModTime()}}
	if got := cc.Read(f)["c"]; got.Tokens != 170010 {
		t.Fatalf("first: %+v", got)
	}
	// Same time given: the cached result, without opening the file.
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	if got := cc.Read(f)["c"]; got.Tokens != 170010 {
		t.Fatalf("cached: %+v", got)
	}
}

// A read of a few transcripts keeps the cache entries of the others.
func TestCtxKeepsOthers(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "b.jsonl")
	writeLines(t, a, claudeAsst)
	writeLines(t, b, claudeAsst)
	cc := CtxCache{File: filepath.Join(dir, "ctx.json"), Root: fsx.Root{Dir: "/"}}
	cc.Read([]CtxFile{{Key: "a", Path: a, Parser: "claude-jsonl@1"}, {Key: "b", Path: b, Parser: "claude-jsonl@1"}})
	cc.Read([]CtxFile{{Key: "a", Path: a, Parser: "claude-jsonl@1"}})
	fi, _ := os.Stat(b)
	if err := os.Chmod(b, 0); err != nil {
		t.Fatal(err)
	}
	// b is not opened again: its entry stayed.
	if got := cc.Read([]CtxFile{{Key: "b", Path: b, Parser: "claude-jsonl@1", MTime: fi.ModTime()}})["b"]; got.Tokens != 170010 {
		t.Fatalf("b dropped: %+v", got)
	}
	// One that is gone is dropped.
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	if got := cc.Read([]CtxFile{{Key: "a", Path: a, Parser: "claude-jsonl@1"}}); len(got) != 0 {
		t.Fatalf("gone: %+v", got)
	}
}

// A compaction read in the same pass as the turn before it leaves the
// use unknown: the old turn's tokens do not come back (review M1).
func TestCtxCompactionClearsUsageInOneRead(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.jsonl")
	writeLines(t, p, claudeUser, claudeAsst, claudeBound)
	cc := CtxCache{File: filepath.Join(dir, "ctx.json"), Root: fsx.Root{Dir: "/"}}
	if got := cc.Read([]CtxFile{{Key: "c", Path: p, Parser: "claude-jsonl@1"}})["c"]; got.Tokens != 0 || got.Compactions != 1 {
		t.Fatalf("claude: %+v", got)
	}
	q := filepath.Join(dir, "rollout.jsonl")
	writeLines(t, q, codexTurn, codexTokens, codexCompact)
	if got := cc.Read([]CtxFile{{Key: "x", Path: q, Parser: "codex-jsonl@1"}})["x"]; got.Tokens != 0 || got.Compactions != 1 {
		t.Fatalf("codex: %+v", got)
	}
}

func boundary(uuid, at string) string {
	return `{"type":"system","subtype":"compact_boundary","uuid":"` + uuid + `","timestamp":"` + at + `","compactMetadata":{"trigger":"auto"}}`
}

// A conversation the tool continued under a new id counts the
// compactions of all its transcripts: the earlier ones (Prior) and the
// current one, a boundary the continuation copied counted once (by its
// uuid). Use and model come from the current transcript (review I2).
func TestCtxCompactionsAcrossTranscripts(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old.jsonl")
	cur := filepath.Join(dir, "cur.jsonl")
	writeLines(t, old, claudeUser, boundary("b1", "2026-12-01T10:00:00Z"), claudeAsst,
		boundary("b2", "2026-12-01T11:00:00Z"), claudeAsst, boundary("b3", "2026-12-01T12:00:00Z"), claudeAsst)
	asst := strings.Replace(claudeAsst, `"cache_read_input_tokens":150000`, `"cache_read_input_tokens":50000`, 1)
	writeLines(t, cur, boundary("b3", "2026-12-01T12:00:00Z"), claudeAsst, boundary("b4", "2026-12-02T09:00:00Z"), asst)
	cc := CtxCache{File: filepath.Join(dir, "ctx.json"), Root: fsx.Root{Dir: "/"}}
	for _, fs := range [][]CtxFile{
		{{Key: "c", Path: cur, Parser: parserClaude}, {Key: "c", Path: old, Parser: parserClaude, Prior: true}},
		{{Key: "c", Path: old, Parser: parserClaude, Prior: true}, {Key: "c", Path: cur, Parser: parserClaude}},
	} {
		got := cc.Read(fs)["c"]
		if got.Compactions != 4 || got.Tokens != 70010 || !got.LastCompact.Equal(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)) {
			t.Fatalf("%+v", got)
		}
	}
	// The current file alone still counts its own two.
	if got := cc.Read([]CtxFile{{Key: "c", Path: cur, Parser: parserClaude}})["c"]; got.Compactions != 2 {
		t.Fatalf("current alone: %+v", got)
	}
}

// With a Budget, one Read reads at most about that many bytes: a
// transcript not read to its end gives no result yet (and keeps its
// progress), so the first refresh never reads every transcript at once.
func TestCtxBudget(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "b.jsonl")
	writeLines(t, a, claudeUser, claudeAsst)
	var many []string
	for range 50 {
		many = append(many, claudeUser, claudeAsst)
	}
	writeLines(t, b, many...)
	fa, _ := os.Stat(a)
	fb, _ := os.Stat(b)
	cc := CtxCache{File: filepath.Join(dir, "ctx.json"), Root: fsx.Root{Dir: "/"}, Budget: fa.Size() + 1000}
	fs := []CtxFile{{Key: "a", Path: a, Parser: parserClaude, MTime: fa.ModTime()},
		{Key: "b", Path: b, Parser: parserClaude, MTime: fb.ModTime()}}
	got := cc.Read(fs)
	if _, ok := got["b"]; ok || got["a"].Tokens != 170010 {
		t.Fatalf("first read: %+v", got)
	}
	for i := 0; i < 50; i++ {
		if got = cc.Read(fs); got["b"].Tokens == 170010 {
			break
		}
	}
	if got["b"].Tokens != 170010 || got["a"].Tokens != 170010 {
		t.Fatalf("never finished: %+v", got)
	}
}
