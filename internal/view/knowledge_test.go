package view

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/task"
	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/workspace"
)

func anchors(states ...string) []knowledge.AnchorState {
	var out []knowledge.AnchorState
	for _, s := range states {
		out = append(out, knowledge.AnchorState{Target: "demo:main.go", State: s})
	}
	return out
}

func TestCountStatusStaleUnknown(t *testing.T) {
	sums := []knowledge.Summary{
		{Ref: "fresh", Anchors: anchors(knowledge.StateFresh)},
		{Ref: "changed", Anchors: anchors(knowledge.StateChanged)},
		{Ref: "moved", Anchors: anchors(knowledge.StateMoved, knowledge.StateFresh)},
		{Ref: "unknown", Anchors: anchors(knowledge.StateUnknown)},
		{Ref: "both", Anchors: anchors(knowledge.StateDeleted, knowledge.StateUnknown)},
		{Ref: "none"},
	}
	if got, want := CountStatus(sums), (StatusCounts{Notes: 6, Stale: 3, Unknown: 2}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got := CountStatus(nil); got != (StatusCounts{}) {
		t.Fatalf("empty %+v", got)
	}
}

func TestFixCommandEditForUnreadableAnchor(t *testing.T) {
	s := knowledge.Summary{Ref: "demo/pool.md", Anchors: anchors(knowledge.StateChanged)}
	if got := FixCommand(s); got != "cairn knowledge confirm demo/pool.md" {
		t.Fatalf("changed anchor: %q", got)
	}
	for _, why := range []string{"unreadable anchor", "unknown project gone", "no project"} {
		s.Anchors = []knowledge.AnchorState{{Target: "x", State: knowledge.StateUnknown, Why: why}}
		if got := FixCommand(s); got != "cairn knowledge edit demo/pool.md" {
			t.Fatalf("why %q: %q", why, got)
		}
	}
	// A fresh anchor never asks for an edit, whatever its note says.
	s.Anchors = []knowledge.AnchorState{{Target: "x", State: knowledge.StateFresh, Why: "unreadable anchor"},
		{Target: "y", State: knowledge.StateMoved}}
	if got := FixCommand(s); got != "cairn knowledge confirm demo/pool.md" {
		t.Fatalf("fresh unreadable: %q", got)
	}
	if got := FixCommand(knowledge.Summary{Ref: "a b.md"}); got != `cairn knowledge confirm "a b.md"` {
		t.Fatalf("quoting: %q", got)
	}
}

func TestKnowledgeStatusJSONOfOnlyStaleItems(t *testing.T) {
	sums := []knowledge.Summary{
		{Ref: "fresh", Anchors: anchors(knowledge.StateFresh)},
		{Ref: "changed", Anchors: anchors(knowledge.StateChanged)},
	}
	got := KnowledgeStatusJSONOf(sums, nil)
	if got.Notes != 2 || got.Stale != 1 || got.Count != 0 || got.Skipped == nil || len(got.Items) != 1 || got.Items[0].Ref != "changed" {
		t.Fatalf("%+v", got)
	}
	if got := KnowledgeStatusJSONOf(nil, nil); got.Items == nil || got.Skipped == nil {
		t.Fatalf("arrays must be [] not null: %+v", got)
	}
	if got := KnowledgeJSONOf(nil, nil); got.Hits == nil {
		t.Fatalf("hits must be [] not null: %+v", got)
	}
}

func TestKnowledgeProjectsWithTaskWorktrees(t *testing.T) {
	e := testEnv(t)
	wt := filepath.Join(e.Dirs.Home, "worktrees/demo/fix")
	tk := task.Task{ID: "01JT0000000000000000000FIX", Title: "Fix", Slug: "fix", Project: "demo", Isolation: task.IsolationWorktree,
		Status: task.StatusOpen, CreatedAt: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), Repos: []task.Repo{{Repo: filepath.Join(e.Dirs.Home, "src/demo"),
			Base: "main", BaseCommit: strings.Repeat("a", 40), Branch: "task/fix", Worktree: wt}}}
	b, err := tk.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, task.Path(e.Dirs, tk.ID), string(b))
	w := &Workspace{Dirs: e.Dirs, Projects: []workspace.Project{{ID: "demo", Root: filepath.Join(e.Dirs.Home, "src/demo")}, {ID: "other", Root: "/o"}}}
	ps := KnowledgeProjects(w, e.Root)
	if len(ps) != 2 || ps[0].ID != "demo" || len(ps[0].Worktrees) != 1 || ps[0].Worktrees[0] != wt || len(ps[1].Worktrees) != 0 {
		t.Fatalf("%+v", ps)
	}
}

func TestLoadKnowledgeFindsNote(t *testing.T) {
	e := testEnv(t)
	cfg, _, err := config.Load(e.Root, e.Dirs, e.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	kb := filepath.Join(e.Dirs.Data, "knowledge")
	writeTestFile(t, filepath.Join(kb, "note.md"), "# A note\nneedle text\n")
	k, err := LoadKnowledge(e, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if k.Dirs != e.Dirs || k.WS == nil {
		t.Fatalf("%+v", k)
	}
	hits, _, err := k.Store.Search(context.Background(), knowledge.Query{Words: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Ref != "note.md" {
		t.Fatalf("hits %+v", hits)
	}
}
