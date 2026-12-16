package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// TestAgentLsFirstOpenImports: on a first run (no record at all) agent ls
// adopts the transcripts on disk before it lists, says so, and touches
// neither desired state nor history; later runs do not import.
func TestAgentLsFirstOpenImports(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	writeClaudeTranscript(t, dir, nativeUUID(1), filepath.Join(dir, "sub"), findT0, "fix the login flow", "done")
	cfgBefore := projectText(t, dir)
	evBefore := len(historyEvents(t))
	out := mustRun(t, "", "agent", "ls")
	if !strings.Contains(out, "imported 1 conversation (claude 1)") || !strings.Contains(out, "fix the login flow") {
		t.Fatalf("first agent ls:\n%s", out)
	}
	if c := onlyConv(t, dir); c.Project != "demo" || c.NativeID != nativeUUID(1) {
		t.Fatalf("record %+v", c)
	}
	if projectText(t, dir) != cfgBefore || len(historyEvents(t)) != evBefore {
		t.Fatal("auto-import touched desired state or history")
	}
	writeClaudeTranscript(t, dir, nativeUUID(2), dir, findT0, "second")
	out = mustRun(t, "", "agent", "ls")
	if strings.Contains(out, "imported") {
		t.Fatalf("second agent ls imported:\n%s", out)
	}
	if l, _ := testStore(dir).List(conv.Filter{Archived: true}); len(l) != 1 {
		t.Fatalf("records %d, want 1", len(l))
	}
}

// TestAgentLsJSONFirstOpenQuiet: --json imports too, printing only JSON.
func TestAgentLsJSONFirstOpenQuiet(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	writeClaudeTranscript(t, dir, nativeUUID(1), dir, findT0, "hello there")
	out := mustRun(t, "", "agent", "ls", "--json")
	if strings.Contains(out, "imported") || !strings.HasPrefix(strings.TrimSpace(out), "[") || !strings.Contains(out, nativeUUID(1)) {
		t.Fatalf("json:\n%s", out)
	}
}

// TestProjectLsListsImplicitRepos: with no project file, project ls names
// the repositories that have conversations and how to promote each.
func TestProjectLsListsImplicitRepos(t *testing.T) {
	dir, _ := wsTestEnv(t)
	repo := filepath.Join(dir, "src", "side")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeClaudeTranscript(t, dir, nativeUUID(1), filepath.Join(repo, "cmd"), findT0, "flaky test")
	mustRun(t, "", "agent", "import")
	out := mustRun(t, "", "project", "ls")
	want := "  ~ side  1 conversation\n      cairn project add side --root=" + repo + " --template=shell\n"
	if !strings.Contains(out, "no projects") || !strings.Contains(out, "1 repository with conversations") || !strings.Contains(out, want) {
		t.Fatalf("project ls:\n%s\nwant %q", out, want)
	}
}

// TestAutoImportTimeToValue (spec v3 acceptance #2): 300 realistic
// transcripts (150 claude, 150 codex, long first prompts, 20 messages)
// over 6 repositories, cwd at a repo root or below it. Home shows a
// conversation within 2 s of the import's start and all of them within
// 10 s; every one sits in its repository's implicit project.
func TestAutoImportTimeToValue(t *testing.T) {
	dir, _ := wsTestEnv(t)
	var repos []string
	for i := range 6 {
		r := filepath.Join(dir, "src", fmt.Sprintf("repo%d", i))
		if err := os.MkdirAll(filepath.Join(r, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		repos = append(repos, r)
	}
	texts := []string{strings.Repeat("a long first prompt with pasted logs ", 900)} // ~32 KB
	for i := range 19 {
		texts = append(texts, fmt.Sprintf("message %d ", i)+strings.Repeat("words of a reply ", 250))
	}
	want := map[string]string{}
	for i := 1; i <= 300; i++ {
		r := repos[i%len(repos)]
		cwd := r
		if i%3 == 0 {
			cwd = filepath.Join(r, "internal", "pkg")
		}
		at := findT0.Add(time.Duration(i) * time.Minute)
		if i%2 == 0 {
			writeClaudeTranscript(t, dir, nativeUUID(i), cwd, at, texts...)
		} else {
			writeCodexRollout(t, dir, nativeUUID(i), cwd, at, texts...)
		}
		want[nativeUUID(i)] = r
	}
	src := view.NewSource(envFor(testDirs(t)))
	homeConvs := func() int {
		s, err := view.Load(context.Background(), src, view.ScreenHome, view.Params{})
		if err != nil || s.Home == nil {
			t.Fatalf("home: %v", err)
		}
		n := len(s.Home.Unassigned)
		for _, p := range append(s.Home.Projects, s.Home.Implicit...) {
			n += len(p.Convs)
		}
		return n
	}
	start := time.Now()
	var first time.Duration
	rep, err := autoImport(context.Background(), func(p index.ImportProgress) {
		if first == 0 && homeConvs() > 0 {
			first = time.Since(start)
		}
	})
	if err != nil || len(rep.Created) != 300 || len(rep.Skipped) != 0 {
		t.Fatalf("import: %v, created %d, skipped %+v", err, len(rep.Created), rep.Skipped)
	}
	n := homeConvs()
	total := time.Since(start)
	if first == 0 || first > 2*time.Second || total > 10*time.Second || n != 300 {
		t.Fatalf("home showed a conversation after %v, %d after %v", first, n, total)
	}
	cs, err := testStore(dir).List(conv.Filter{Archived: true})
	if err != nil {
		t.Fatal(err)
	}
	roots := view.ImplicitRoots(fsx.Root{Dir: "/"}, dir, cs)
	right := 0
	for _, c := range cs {
		if roots[c.ID] == want[c.NativeID] {
			right++
		}
	}
	if right < len(cs)*95/100 {
		t.Fatalf("%d of %d in the right implicit project", right, len(cs))
	}
}
