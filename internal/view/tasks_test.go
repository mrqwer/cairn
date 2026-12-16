package view

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/execx"
)

func putTask(t *testing.T, e Env, tk task.Task) {
	t.Helper()
	b, err := tk.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, task.Path(e.Dirs, tk.ID), string(b))
}

func testTask(e Env, id, slug, status string) task.Task {
	return task.Task{ID: id, Title: strings.ToUpper(slug), Slug: slug, Project: "demo", Isolation: task.IsolationHere,
		Status: status, CreatedAt: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), Repos: []task.Repo{{
			Repo: filepath.Join(e.Dirs.Home, "src/demo"), Base: "main", BaseCommit: strings.Repeat("a", 40), Branch: "task/" + slug}}}
}

func TestLoadTasksAndTaskRows(t *testing.T) {
	e := testEnv(t)
	putTask(t, e, testTask(e, "01JTA", "alpha", task.StatusOpen))
	putTask(t, e, testTask(e, "01JTB", "beta", task.StatusReview))
	writeTestFile(t, filepath.Join(task.Dir(e.Dirs), "01JTC.toml"), "id = [\n")
	var warn strings.Builder
	ts, err := LoadTasks(e, &warn)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || ts[0].ID != "01JTA" || ts[1].ID != "01JTB" {
		t.Fatalf("tasks %+v", ts)
	}
	if !strings.HasPrefix(warn.String(), "skipped ") || !strings.Contains(warn.String(), "01JTC.toml") {
		t.Fatalf("warn %q", warn.String())
	}
	convs := []conv.Conversation{{ID: "c1", Task: "01JTA"}, {ID: "c2", Task: "01JTA"}, {ID: "c3"}}
	rows := TaskRows(e, ts, convs, "", "")
	if len(rows) != 2 || rows[0].Conversations != 2 || rows[1].Conversations != 0 || rows[0].Branch != "task/alpha" || rows[0].Title != "ALPHA" {
		t.Fatalf("rows %+v", rows)
	}
	if rows := TaskRows(e, ts, convs, "", task.StatusReview); len(rows) != 1 || rows[0].Slug != "beta" {
		t.Fatalf("status filter %+v", rows)
	}
	if rows := TaskRows(e, ts, convs, "other", ""); rows == nil || len(rows) != 0 {
		t.Fatalf("project filter must give [] %+v", rows)
	}
}

func TestUsageGroupsByTool(t *testing.T) {
	e := testEnv(t)
	s := AgentStore(e.Dirs, e.Root)
	id := "00000000-0000-4000-8000-000000000001"
	for _, c := range []conv.Conversation{
		{ID: "01A", Tool: "claude", NativeID: id, Project: "demo", Task: "T1"},
		{ID: "01B", Tool: "codex", NativeID: "00000000-0000-4000-8000-000000000002", Project: "demo"},
	} {
		if err := s.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	run := &execx.FakeRunner{Responses: map[string]execx.Response{
		"/usr/bin/ccusage session --id " + id + " --json --offline": {Out: []byte(`{"sessionId":"` + id + `","totalTokens":1000,"totalCost":1.5}`)},
	}}
	e.UsageRunner = run
	e.UsageLookPath = func(string) (string, error) { return "/usr/bin/ccusage", nil }
	u, err := Usage(context.Background(), e, "tool")
	if err != nil {
		t.Fatal(err)
	}
	if u.By != "tool" || !u.Estimate || len(u.Groups) != 2 || len(u.Warnings) != 0 {
		t.Fatalf("usage %+v", u)
	}
	cl, cx := u.Groups[0], u.Groups[1]
	if cl.Key != "claude" || cl.Conversations != 1 || cl.WithData != 1 || cl.Tokens != 1000 || cl.CostUSD != 1.5 {
		t.Fatalf("claude %+v", cl)
	}
	if cx.Key != "codex" || cx.WithData != 0 || cx.Tokens != 0 {
		t.Fatalf("codex %+v", cx)
	}
	if len(u.Sources) != 1 || u.Sources[0] != "ccusage" || len(u.Why) != 1 || u.Why[0] != "no usage source for codex" {
		t.Fatalf("sources %v why %v", u.Sources, u.Why)
	}
	if len(run.Calls) != 1 {
		t.Fatalf("ccusage asked %d times, want once (codex has no source)", len(run.Calls))
	}
	u, err = Usage(context.Background(), e, "task")
	if err != nil || len(u.Groups) != 2 || u.Groups[0].Key != "(no task)" || u.Groups[1].Key != "T1" {
		t.Fatalf("by task %v %+v", err, u.Groups)
	}
	if _, err := Usage(context.Background(), e, "nope"); err == nil {
		t.Fatal("--by nope accepted")
	}
}
