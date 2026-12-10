package view_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/task"
	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/tmux"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/viewtest"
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
	if _, err := src.Regrants(ctx, "000001"); err == nil {
		t.Fatal("regrants of no event")
	}
	if ss, err := src.Settings(ctx); err != nil || len(ss) == 0 {
		t.Fatalf("settings %d %v", len(ss), err)
	}
	if !src.Now().Equal(time.Date(2026, 12, 9, 12, 4, 31, 0, time.UTC)) {
		t.Fatalf("now %v", src.Now())
	}

	// And through the screens.
	for _, id := range []view.ScreenID{view.ScreenWorkspaces, view.ScreenTasks} {
		s, err := view.Load(ctx, src, id, view.Params{})
		if err != nil || len(s.Rows) == 0 {
			t.Fatalf("%s: %+v %v", id, s, err)
		}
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
