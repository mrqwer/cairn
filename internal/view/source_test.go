package view_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

// TestSourceReadsStartNoProcess: every read of the real Source over a temp
// home answers without starting a process (the runners fail the test);
// only Usage and Doctor may, and they are not called here.
func TestSourceReadsStartNoProcess(t *testing.T) {
	h := viewtest.NewHome(t)
	p := activeProject("demo")
	p.Root = h.Dir
	h.AddProject(p)
	h.WriteFile(h.Env.Dirs.Config+"/projects/broken.toml", "id = [\n")
	h.Tmux.Snap = tmux.Snapshot{Sessions: []tmux.Session{{ID: "$1", Name: "demo", Key: "demo"}, {ID: "$2", Name: "scratch"}}}
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	h.PutTask(task.Task{ID: "01T1", Title: "Fix", Slug: "fix", Project: "demo", Isolation: task.IsolationHere, Status: task.StatusOpen,
		CreatedAt: at, Repos: []task.Repo{{Repo: h.Dir, Base: "main", BaseCommit: strings.Repeat("a", 40), Branch: "task/fix"}}})
	h.PutConv(conv.Conversation{ID: "01C1", Tool: "claude", Name: "c", Project: "demo", Task: "01T1", State: conv.StateWorking, LastActivityAt: at})
	h.AddNote("first.md", "# First note\nneedle\n")
	src := h.Source()
	ctx := context.Background()

	wd, err := src.Workspace(ctx)
	if err != nil || wd.SnapErr != nil || len(wd.WS.Projects) != 1 || len(wd.WS.LoadErrs) != 1 || len(wd.Unmanaged) != 1 {
		t.Fatalf("workspace %+v %v", wd, err)
	}
	if path, b, err := src.ProjectFile(ctx, "demo"); err != nil || !strings.HasSuffix(path, "/projects/demo.toml") || !strings.Contains(string(b), "demo") {
		t.Fatalf("project file %q %q %v", path, b, err)
	}
	if _, _, err := src.ProjectFile(ctx, "../x"); err == nil {
		t.Fatal("a bad id reached the file system")
	}
	td, err := src.Tasks(ctx)
	if err != nil || len(td.Tasks) != 1 || len(td.Convs) != 1 || !td.Sessions["demo"] || td.SnapErr != nil {
		t.Fatalf("tasks %+v %v", td, err)
	}
	if td.States["01C1"] != conv.StateStopped {
		t.Fatalf("a working record without a live lock is stopped: %q", td.States["01C1"])
	}
	if tail, err := src.Transcript(ctx, "01C1", 20); err != nil || tail.Note == "" {
		t.Fatalf("transcript %+v %v", tail, err)
	}
	if sums, _, err := src.Notes(ctx, knowledge.Filter{}); err != nil || len(sums) != 1 {
		t.Fatalf("notes %+v %v", sums, err)
	}
	if st, err := src.Staleness(ctx, knowledge.Filter{}); err != nil || st.Notes != 1 {
		t.Fatalf("staleness %+v %v", st, err)
	}
	if kj, err := src.FindNotes(ctx, "needle"); err != nil || len(kj.Hits) != 1 {
		t.Fatalf("find %+v %v", kj, err)
	}
	if n, err := src.Note(ctx, "first.md"); err != nil || !strings.Contains(n.Body, "needle") {
		t.Fatalf("note %+v %v", n, err)
	}
	if _, err := src.Hub(ctx, true); err != nil {
		t.Fatalf("hub %v", err)
	}
	if _, err := src.HostPlan(ctx); err != nil {
		t.Fatalf("host plan %v", err)
	}
	if hj, err := src.History(ctx, 200); err != nil || hj.Events == nil {
		t.Fatalf("history %+v %v", hj, err)
	}
	if _, err := src.HistoryShow(ctx, "000001"); err == nil {
		t.Fatal("history show of no event")
	}
	if m, err := src.Regrants(ctx, []string{"000001"}); err != nil || len(m) != 0 {
		t.Fatalf("regrants of no event: %v %v", m, err)
	}
	if ss, err := src.Settings(ctx); err != nil || len(ss) == 0 {
		t.Fatalf("settings %d %v", len(ss), err)
	}
	if !src.Now().Equal(time.Date(2026, 12, 9, 12, 4, 31, 0, time.UTC)) {
		t.Fatalf("now %v", src.Now())
	}

	if root, err := src.NotesRoot(ctx); err != nil || root != h.Env.Dirs.Data+"/knowledge" {
		t.Fatalf("notes root %q %v", root, err)
	}

	// And through the screens.
	for _, id := range []view.ScreenID{view.ScreenWorkspaces, view.ScreenTasks, view.ScreenKnowledge, view.ScreenSettings} {
		s, err := view.Load(ctx, src, id, view.Params{})
		if err != nil || len(s.Rows) == 0 {
			t.Fatalf("%s: %+v %v", id, s, err)
		}
	}
	for _, id := range []view.ScreenID{view.ScreenConfig, view.ScreenHost, view.ScreenHistory, view.ScreenDoctor} {
		s, err := view.Load(ctx, src, id, view.Params{})
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		for _, pr := range s.Problems {
			if pr.Crit {
				t.Fatalf("%s: %+v", id, pr)
			}
		}
	}
	if s, err := view.Load(ctx, src, view.ScreenKnowledge, view.Params{ID: "first.md"}); err != nil || s.Detail == nil {
		t.Fatalf("note detail %+v %v", s, err)
	}
}

// TestSourceChangedFilesReadOnlyGit: a task detail's changed files are the
// branch's changes since its base and what is uncommitted, read by git that
// never refreshes the index.
func TestSourceChangedFilesReadOnlyGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	h.WriteFile(filepath.Join(repo, "a.txt"), "a\n")
	git("init", "-q", "-b", "main")
	git("add", "a.txt")
	git("commit", "-q", "-m", "a")
	base := git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "task/fix")
	h.WriteFile(filepath.Join(repo, "b.txt"), "b\n")
	git("add", "b.txt")
	git("commit", "-q", "-m", "b")
	h.WriteFile(filepath.Join(repo, "c.txt"), "c\n")
	// A tracked file with a new mtime: git status would refresh the index
	// if it took its optional lock.
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(repo, "a.txt"), future, future); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(repo, ".git", "index")
	before, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	h.Env.GitRunner = view.ReadGitRunner()
	tk := task.Task{ID: "01T1", Repos: []task.Repo{{Repo: repo, Base: "main", BaseCommit: base, Branch: "task/fix"}}}
	files, err := h.Source().ChangedFiles(context.Background(), tk)
	if err != nil || strings.Join(files, ",") != "b.txt,c.txt" {
		t.Fatalf("changed files %v %v", files, err)
	}
	after, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Fatalf("the index was rewritten: %v -> %v", before.ModTime(), after.ModTime())
	}
	if _, err := os.Stat(index + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("index lock left: %v", err)
	}
	// No repo, no git.
	if fs, err := h.Source().ChangedFiles(context.Background(), task.Task{ID: "x"}); err != nil || len(fs) != 0 {
		t.Fatalf("no repo %v %v", fs, err)
	}
}

func TestReadGitRunnerEnv(t *testing.T) {
	t.Setenv("GIT_DIR", "/elsewhere/.git")
	t.Setenv("GIT_INDEX_FILE", "/elsewhere/index")
	t.Setenv("GIT_OPTIONAL_LOCKS", "1")
	g := view.ReadGitRunner()
	env := strings.Join(g.OS.Env, "\n")
	for _, bad := range []string{"GIT_DIR=", "GIT_INDEX_FILE=", "GIT_OPTIONAL_LOCKS=1"} {
		if strings.Contains(env, bad) {
			t.Errorf("env keeps %s", bad)
		}
	}
	for _, want := range []string{"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
	if g.Timeout != view.GitReadTimeout || g.OS.Interrupt == nil {
		t.Fatalf("runner %+v", g)
	}
}

func TestSourceTmuxMissing(t *testing.T) {
	h := viewtest.NewHome(t)
	h.AddProject(activeProject("demo"))
	h.Env.NewTmux = func(string) (view.Tmux, error) { return nil, errNoTmux }
	s, err := view.Load(context.Background(), h.Source(), view.ScreenWorkspaces, view.Params{})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Rows) != 1 || len(s.Problems) != 1 || s.Problems[0].Msg != "tmux not found" {
		t.Fatalf("screen %+v", s)
	}
}

type noTmuxErr struct{}

func (noTmuxErr) Error() string { return "tmux not found in PATH" }

var errNoTmux error = noTmuxErr{}
