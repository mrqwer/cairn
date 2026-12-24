package index_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/fsx"
)

const (
	agyA = "aaaa1111-0000-4000-8000-000000000001"
	agyB = "bbbb2222-0000-4000-8000-000000000002"
)

// agyAdapter matches the built-in agy adapter's [history].
func agyAdapter() adapter.Adapter {
	return adapter.Adapter{Name: "agy", Binary: "agy", History: adapter.History{
		Locator: "~/.gemini/antigravity-cli/brain/{native_id}/.system_generated/logs/transcript.jsonl", Parser: "agy-history@1"}}
}

func agyParser(t *testing.T) index.Parser {
	t.Helper()
	p, err := index.ParserFor(index.Parsers(), "agy-history@1")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "agy-history@1" {
		t.Fatalf("name %q", p.Name())
	}
	return p
}

func agyTranscript(id string) string {
	return filepath.Join("testdata/agy/antigravity-cli/brain", id, ".system_generated/logs/transcript.jsonl")
}

func parseAgyFile(t *testing.T, path string) index.Transcript {
	t.Helper()
	fp, ok := agyParser(t).(index.FileParser)
	if !ok {
		t.Fatal("agy parser reads no sibling files")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	tr, err := fp.ParseFile(f, path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func noZebra(t *testing.T, tr index.Transcript) {
	t.Helper()
	for _, m := range tr.Messages {
		if strings.Contains(m.Text, "zebra") || strings.Contains(m.Text, "ADDITIONAL_METADATA") || strings.Contains(m.Text, "USER_REQUEST") {
			t.Errorf("not conversation text: %s %q", m.Role, m.Text)
		}
	}
}

// The fixture is synthetic, shaped like agy's brain/<id> transcripts: the
// two files hold overlapping windows of the steps; thinking, tool calls,
// tool output, ephemeral and system messages, settings changes, injected
// subagent messages and unknown steps are left out.
func TestParseAgyMergesBothTranscriptFiles(t *testing.T) {
	tr := parseAgyFile(t, agyTranscript(agyA))
	want := "user: Fix the flaky login test\n" +
		"assistant: The login test waits on a real timer.\n" +
		"user: use a fake clock\n" +
		"assistant: Switched the test to a fake clock; it passes 100 runs.\n" +
		"user: thanks, commit it"
	if got := messageLines(tr); got != want {
		t.Fatalf("messages:\n%s", got)
	}
	noZebra(t, tr)
	if tr.Cwd != "/home/u/projects/demo" || tr.FirstPrompt != "Fix the flaky login test" {
		t.Fatalf("cwd %q first %q", tr.Cwd, tr.FirstPrompt)
	}
	if !tr.StartedAt.Equal(time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)) || !tr.EndedAt.Equal(time.Date(2026, 10, 1, 9, 2, 3, 0, time.UTC)) {
		t.Fatalf("times %v %v", tr.StartedAt, tr.EndedAt)
	}
	if tr.Skipped != 1 {
		t.Fatalf("skipped %d", tr.Skipped)
	}
}

// Parse reads one file (a tail window, say): the truncated text it holds
// is kept, and no working directory is known.
func TestParseAgySingleFile(t *testing.T) {
	f, err := os.Open(agyTranscript(agyA))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	tr, err := agyParser(t).Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	want := "user: use a fake clock\nassistant: Switched the test\nuser: thanks, commit it"
	if got := messageLines(tr); got != want {
		t.Fatalf("messages:\n%s", got)
	}
	noZebra(t, tr)
	if tr.Cwd != "" {
		t.Fatalf("cwd %q", tr.Cwd)
	}
}

// Without a history.jsonl row the directory comes from the last
// conversations cache.
func TestParseAgyCwdFromLastConversations(t *testing.T) {
	tr := parseAgyFile(t, agyTranscript(agyB))
	if tr.Cwd != "/home/u/projects/other" || messageLines(tr) != "user: sketch the import tool\nassistant: Here is a sketch." {
		t.Fatalf("cwd %q messages %q", tr.Cwd, messageLines(tr))
	}
}

func TestParseAgyRejectsOtherFiles(t *testing.T) {
	for _, in := range []string{"", "\x00garbage\n", `{"timestamp":"2026-10-01T09:00:00Z","type":"session_meta","payload":{}}` + "\n"} {
		if _, err := agyParser(t).Parse(strings.NewReader(in)); !errors.Is(err, index.ErrNoTranscript) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

// copyAgy copies the fixture tree into home's ~/.gemini.
func copyAgy(t *testing.T, home string) {
	t.Helper()
	src := "testdata/agy/antigravity-cli"
	err := filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		dst := filepath.Join(home, ".gemini/antigravity-cli", rel)
		if fi.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestImportAgyConversations(t *testing.T) {
	unixPaths(t)
	e, st, opt := importEnv(t)
	copyAgy(t, e.home)
	ad := []adapter.Adapter{agyAdapter()}
	rep, err := index.Import(context.Background(), fsx.Root{Dir: "/"}, ad, st, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Created) != 2 || len(rep.Skipped) != 0 {
		t.Fatalf("report %+v", rep)
	}
	cs := all(t, st)
	byID := map[string]conv.Conversation{}
	for _, c := range cs {
		byID[c.NativeID] = c
	}
	a := byID[agyA]
	if a.Tool != "agy" || a.Name != "" || a.State != conv.StateStopped || a.Project != "demo" || a.Cwd != "/home/u/projects/demo" ||
		a.TranscriptParser != "agy-history@1" || !strings.HasSuffix(a.TranscriptRef, agyA+"/.system_generated/logs/transcript.jsonl") {
		t.Fatalf("record %+v", a)
	}
	if !a.CreatedAt.Equal(time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("created %v", a.CreatedAt)
	}
	if b := byID[agyB]; b.Cwd != "/home/u/projects/other" || b.Project != "" {
		t.Fatalf("second %+v", b)
	}
	rep, err = index.Import(context.Background(), fsx.Root{Dir: "/"}, ad, st, opt)
	if err != nil || len(rep.Created) != 0 || rep.Existing != 2 {
		t.Fatalf("second import %+v %v", rep, err)
	}
}

func TestIndexAgyFindsTextNotToolOutputOrSecrets(t *testing.T) {
	e := newEnv(t)
	copyAgy(t, e.home)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	p := filepath.Join(e.home, ".gemini/antigravity-cli/brain", agyB, ".system_generated/logs/transcript.jsonl")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-10-01T09:06:00Z","content":"<USER_REQUEST>\nrotate ` + tok + ` please\n</USER_REQUEST>"}` + "\n")
	_ = f.Close()
	convs := []conv.Conversation{convFor("C1", "agy", agyA, "demo"), convFor("C2", "agy", agyB, "")}
	rep, err := e.ix.Update(context.Background(), convs, index.Parsers(), []adapter.Adapter{agyAdapter()})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Indexed != 2 || len(rep.Skipped) != 0 {
		t.Fatalf("report %+v", rep)
	}
	files := indexFiles(t, e.ix.Dir)
	// The earlier steps live only in transcript_full.jsonl.
	if !strings.Contains(files["C1.txt"], "flaky login") || !strings.Contains(files["C1.txt"], "passes 100 runs") {
		t.Fatalf("index text: %q", files["C1.txt"])
	}
	for name, body := range files {
		for _, s := range []string{tok, "zebra", "ADDITIONAL_METADATA"} {
			if strings.Contains(body, s) {
				t.Errorf("%s contains %q", name, s)
			}
		}
	}
	if hits, err := e.ix.Search("flaky", conv.Filter{}, 10); err != nil || len(hits) != 1 || hits[0].ID != "C1" {
		t.Fatalf("hits %+v err %v", hits, err)
	}
	if hits, _ := e.ix.Search("rotate", conv.Filter{}, 10); len(hits) != 1 || hits[0].ID != "C2" {
		t.Fatalf("hits %+v", hits)
	}
}

// A change to transcript_full.jsonl alone is noticed.
func TestIndexAgyNoticesFullTranscriptChange(t *testing.T) {
	e := newEnv(t)
	copyAgy(t, e.home)
	convs := []conv.Conversation{convFor("C1", "agy", agyA, "demo")}
	up := func() index.Report {
		t.Helper()
		rep, err := e.ix.Update(context.Background(), convs, index.Parsers(), []adapter.Adapter{agyAdapter()})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	if rep := up(); rep.Indexed != 1 {
		t.Fatalf("first %+v", rep)
	}
	if rep := up(); rep.Indexed != 0 || rep.Unchanged != 1 {
		t.Fatalf("unchanged %+v", rep)
	}
	full := filepath.Join(e.home, ".gemini/antigravity-cli/brain", agyA, ".system_generated/logs/transcript_full.jsonl")
	f, err := os.OpenFile(full, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"step_index":3,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-10-01T09:00:03Z","content":"<USER_REQUEST>\nquokka question\n</USER_REQUEST>"}` + "\n")
	_ = f.Close()
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(full, later, later)
	if rep := up(); rep.Indexed != 1 {
		t.Fatalf("after full changed %+v", rep)
	}
	if hits, _ := e.ix.Search("quokka", conv.Filter{}, 10); len(hits) != 1 {
		t.Fatalf("hits %+v", hits)
	}
}

// Steps with one created_at (second resolution) keep their step order
// whichever file they come from.
func TestParseAgyTiesOrderedByStep(t *testing.T) {
	logs := filepath.Join(t.TempDir(), "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	step := func(i int, text string) string {
		return `{"step_index":` + strconv.Itoa(i) + `,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-10-01T09:00:00Z","content":"<USER_REQUEST>` + text + `</USER_REQUEST>"}` + "\n"
	}
	if err := os.WriteFile(filepath.Join(logs, "transcript_full.jsonl"), []byte(step(3, "third")), 0o644); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(logs, "transcript.jsonl")
	if err := os.WriteFile(main, []byte(step(2, "second")+step(1, "first")), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := messageLines(parseAgyFile(t, main)); got != "user: first\nuser: second\nuser: third" {
		t.Fatalf("order:\n%s", got)
	}
}
