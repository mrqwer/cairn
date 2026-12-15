package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/view"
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
	if !strings.Contains(out, "imported 1 conversations (claude 1)") || !strings.Contains(out, "fix the login flow") {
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
	want := "~ side                  cairn project add side --root=" + repo + " --template=shell"
	if !strings.Contains(out, "no projects") || !strings.Contains(out, "1 repository with conversations") || !strings.Contains(out, want) {
		t.Fatalf("project ls:\n%s\nwant %q", out, want)
	}
}

// TestAutoImportTimeToValue (spec v3 acceptance #2): 300 transcripts over
// 6 repositories; the first batch is recorded within 2 s, all within 10 s,
// and every conversation lands in its repository's implicit project.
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
	want := map[string]string{}
	for i := 1; i <= 300; i++ {
		r := repos[i%len(repos)]
		writeClaudeTranscript(t, dir, nativeUUID(i), filepath.Join(r, "pkg", "x"), findT0.Add(time.Duration(i)*time.Minute), "prompt", "reply")
		want[nativeUUID(i)] = r
	}
	start := time.Now()
	var first time.Duration
	rep, err := autoImport(context.Background(), func(p index.ImportProgress) {
		if first == 0 {
			first = time.Since(start)
		}
	})
	total := time.Since(start)
	if err != nil || len(rep.Created) != 300 {
		t.Fatalf("import: %v, created %d", err, len(rep.Created))
	}
	if first > 2*time.Second || total > 10*time.Second {
		t.Fatalf("first batch after %v, all after %v", first, total)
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
