package view_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

func TestTaskPillTable(t *testing.T) {
	open := task.Task{Status: task.StatusOpen}
	cases := []struct {
		name           string
		t              task.Task
		states         []string
		present, known bool
		want           view.State
	}{
		{"waiting", open, []string{"idle", "waiting"}, true, true, view.State{Word: "waiting for you", Tone: view.ToneWarn}},
		{"waiting beats session lost", open, []string{"waiting"}, false, true, view.State{Word: "waiting for you", Tone: view.ToneWarn}},
		{"session lost", open, []string{"working"}, false, true, view.State{Word: "session lost", Tone: view.ToneCrit}},
		{"session unknown is never lost", open, nil, false, false, view.State{Word: "stopped", Tone: view.ToneIdle}},
		{"working", open, []string{"stopped", "working"}, true, true, view.State{Word: "working", Tone: view.ToneInfo}},
		{"starting", open, []string{"starting"}, false, false, view.State{Word: "working", Tone: view.ToneInfo}},
		{"review", task.Task{Status: task.StatusReview}, nil, false, true, view.State{Word: "in review", Tone: view.ToneInfo}},
		{"done", task.Task{Status: task.StatusDone}, []string{"archived"}, false, true, view.State{Word: "done", Tone: view.ToneOK}},
		{"abandoned", task.Task{Status: task.StatusAbandoned}, nil, true, true, view.State{Word: "abandoned", Tone: view.ToneIdle}},
		{"stopped", open, []string{"idle", "stopped"}, true, true, view.State{Word: "stopped", Tone: view.ToneIdle}},
	}
	for _, c := range cases {
		if got := view.TaskPill(c.t, c.states, c.present, c.known); got != c.want {
			t.Errorf("%s: %+v want %+v", c.name, got, c.want)
		}
	}
}

func tasksFixture() view.TasksData {
	t0 := time.Date(2026, 12, 9, 11, 0, 0, 0, time.UTC)
	return view.TasksData{
		Tasks: []task.Task{
			{ID: "01T1", Title: "Fix login", Slug: "fix-login", Project: "api", Status: task.StatusOpen, CreatedAt: t0,
				Repos: []task.Repo{{Repo: "/src/api", Branch: "task/fix-login", Worktree: "/wt/api-fix-login"}}},
			{ID: "01T2", Title: "Docs pass", Slug: "docs", Project: "web", Status: task.StatusDone, CreatedAt: t0.Add(-time.Hour),
				Repos: []task.Repo{{Repo: "/src/web", Branch: "main"}}},
		},
		Convs: []conv.Conversation{
			{ID: "01C1", Name: "login", Tool: "claude", Project: "api", Task: "01T1", Risk: true, LastActivityAt: t0.Add(62 * time.Minute)},
			{ID: "01C0", Name: "older", Tool: "codex", Project: "api", Task: "01T1", LastActivityAt: t0},
		},
		States:   map[string]string{"01C1": conv.StateWaiting, "01C0": conv.StateStopped},
		Sessions: map[string]bool{"api": true},
	}
}

func TestTasksEmptySentence(t *testing.T) {
	s := load(t, &viewtest.Fake{}, view.ScreenTasks, view.Params{})
	if s.Empty != `No tasks. Start one: cairn task new "<what to do>"` || len(s.Rows) != 0 {
		t.Fatalf("empty %q", s.Empty)
	}
	if strings.Join(s.Tabs, ",") != "Tasks,Conversations,Usage" || s.Tab != "Tasks" {
		t.Fatalf("tabs %v %q", s.Tabs, s.Tab)
	}
}

func TestTasksRows(t *testing.T) {
	s := load(t, &viewtest.Fake{TasksData: tasksFixture()}, view.ScreenTasks, view.Params{})
	if len(s.Rows) != 2 || s.Rows[0].ID != "01T1" {
		t.Fatalf("rows %+v", s.Rows)
	}
	r := s.Rows[0]
	if r.State.Word != "waiting for you" || r.Sub != "claude · api · worktree · 2 min ago" {
		t.Fatalf("row %+v", r)
	}
	if s.Rows[1].Sub != "web · main checkout · 2 h ago" || s.Rows[1].State.Word != "done" {
		t.Fatalf("row %+v", s.Rows[1])
	}
}

func TestTaskActionsArgvAndModes(t *testing.T) {
	f := &viewtest.Fake{TasksData: tasksFixture(), Tails: map[string]view.TailJSON{"01C1": {Lines: []view.TailLine{{Role: "user", Text: "hi"}}}}}
	s := load(t, f, view.ScreenTasks, view.Params{ID: "fix-login"})
	all := append(append([]view.Action{}, s.Actions...), s.Rows[0].Actions...)
	want := []struct {
		id, key, cmd string
		mode, web    view.Mode
	}{
		{"task.new", "", "cairn task new", view.ModeHandoff, view.ModeConfirm},
		{"task.open", "", "cairn task open fix-login", view.ModeExec, view.ModeShow},
		{"agents.resume", "", "cairn agent open 01C1", view.ModeRun, view.ModeConfirm},
		{"task.review", "", "cairn task review fix-login", view.ModeHandoff, view.ModeShow},
		{"task.finish", "", "cairn task finish fix-login", view.ModeHandoff, view.ModeConfirm},
		{"task.record", "", "cairn task record fix-login --edit", view.ModeHandoff, view.ModeShow},
		{"agents.archive", "d", "cairn agent archive 01C1", view.ModeRun, view.ModeConfirm},
	}
	for _, w := range want {
		a, ok := actionByID(all, w.id)
		if !ok {
			t.Errorf("no action %s", w.id)
			continue
		}
		if a.Key != w.key || a.Command() != w.cmd || a.Mode != w.mode || a.Web != w.web {
			t.Errorf("%s: %+v (command %q)", w.id, a, a.Command())
		}
	}
	fin, _ := actionByID(all, "task.finish")
	for _, mode := range view.FinishModes {
		m := fin.WithFlag(mode)
		if got, want := m.Command(), "cairn task finish fix-login "+mode; got != want {
			t.Errorf("finish %q want %q", got, want)
		}
		if got, want := strings.Join(m.Preview, " "), "task finish fix-login "+mode+" --dry-run --json"; got != want {
			t.Errorf("preview %q want %q", got, want)
		}
	}
	if fin.Command() != "cairn task finish fix-login" {
		t.Fatalf("WithFlag changed the original: %q", fin.Command())
	}
	// A finished task offers neither open, review nor finish.
	if _, ok := actionByID(s.Rows[1].Actions, "task.finish"); ok {
		t.Fatalf("done task actions %+v", s.Rows[1].Actions)
	}
	// Detail: fields and the transcript tail.
	d := s.Detail
	if d == nil || d.Title != "Fix login" {
		t.Fatalf("detail %+v", d)
	}
	fields := map[string]string{}
	for _, fl := range d.Fields {
		fields[fl.Label] = fl.Value
	}
	if fields["Agent"] != "claude" || fields["Checkout"] != "/wt/api-fix-login (task/fix-login)" || fields["Conversations"] != "login (waiting), older (stopped)" {
		t.Fatalf("fields %v", fields)
	}
	last := d.Sections[len(d.Sections)-1]
	if !last.Code || strings.Join(last.Lines, "\n") != "user: hi" || f.Calls("Transcript") != 1 {
		t.Fatalf("tail %+v", last)
	}
}

func TestSessionLostDisablesResume(t *testing.T) {
	d := tasksFixture()
	d.States["01C1"] = conv.StateStopped
	d.Sessions = map[string]bool{}
	s := load(t, &viewtest.Fake{TasksData: d}, view.ScreenTasks, view.Params{})
	if s.Rows[0].State.Word != "session lost" {
		t.Fatalf("state %+v", s.Rows[0].State)
	}
	if a, _ := actionByID(s.Rows[0].Actions, "agents.resume"); a.Disabled != "Session is gone. Run cairn sync first, then resume." {
		t.Fatalf("resume %+v", a)
	}
}

func TestConversationsRiskSpelledOut(t *testing.T) {
	d := tasksFixture()
	arch := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	d.Convs = append(d.Convs, conv.Conversation{ID: "01C9", Name: "gone", Tool: "claude", ArchivedAt: &arch})
	d.States["01C9"] = conv.StateArchived
	s := load(t, &viewtest.Fake{TasksData: d}, view.ScreenTasks, view.Params{Tab: "conversations"})
	if s.Tab != "Conversations" || len(s.Rows) != 2 {
		t.Fatalf("tab %q rows %+v (archived ones are left out)", s.Tab, s.Rows)
	}
	r := s.Rows[0]
	if strings.Join(r.Cells, "|") != "login|claude|api|fix-login|waiting" || r.State.Tone != view.ToneWarn {
		t.Fatalf("row %+v", r)
	}
	if len(r.Pills) != 1 || r.Pills[0].Label != "permission checks off" {
		t.Fatalf("risk pills %+v", r.Pills)
	}
	if len(s.Rows[1].Pills) != 0 {
		t.Fatalf("no risk, no pill: %+v", s.Rows[1].Pills)
	}
}

func TestUsageNotLoadedOnEntry(t *testing.T) {
	f := &viewtest.Fake{UsageData: view.UsageJSON{By: "project", Estimate: true, Groups: []view.UsageGroup{{Key: "api", Conversations: 2, Tokens: 1200, CostUSD: 0.5}}}}
	s := load(t, f, view.ScreenTasks, view.Params{Tab: "Usage"})
	if f.Calls("Usage") != 0 || len(s.Rows) != 0 || !strings.Contains(s.Empty, "cairn agent usage --by project") {
		t.Fatalf("usage ran on entry: calls %d, screen %+v", f.Calls("Usage"), s)
	}
	s = load(t, f, view.ScreenTasks, view.Params{Tab: "Usage", Fetch: true})
	if f.Calls("Usage") != 1 || len(s.Rows) != 1 {
		t.Fatalf("usage with fetch: calls %d rows %+v", f.Calls("Usage"), s.Rows)
	}
	for _, c := range s.Columns[2:] {
		if !strings.Contains(c, "estimate") {
			t.Errorf("column %q not labelled estimate", c)
		}
	}
	if len(s.Rows[0].Pills) != 1 || s.Rows[0].Pills[0].Label != "estimate" {
		t.Fatalf("pills %+v", s.Rows[0].Pills)
	}
}

func TestTaskDetailChangedFiles(t *testing.T) {
	f := &viewtest.Fake{TasksData: tasksFixture(), Changed: map[string][]string{"01T1": {"internal/db/pool.go", "README.md"}}}
	s := load(t, f, view.ScreenTasks, view.Params{ID: "fix-login"})
	var got *view.Section
	for i, sec := range s.Detail.Sections {
		if sec.Title == "Changed files" {
			got = &s.Detail.Sections[i]
		}
	}
	if got == nil || strings.Join(got.Lines, ",") != "internal/db/pool.go,README.md" || f.Calls("ChangedFiles") != 1 {
		t.Fatalf("changed files %+v (calls %d)", got, f.Calls("ChangedFiles"))
	}
	// The list view never reads git.
	load(t, f, view.ScreenTasks, view.Params{})
	if f.Calls("ChangedFiles") != 1 {
		t.Fatalf("list read git: %d", f.Calls("ChangedFiles"))
	}
	// None, and an error, are said.
	f.Changed = nil
	s = load(t, f, view.ScreenTasks, view.Params{ID: "fix-login"})
	if !hasLine(s.Detail, "Changed files", "No changed files.") {
		t.Fatalf("no changes %+v", s.Detail.Sections)
	}
	f.ChangedErr = errors.New("git: not a repository")
	s = load(t, f, view.ScreenTasks, view.Params{ID: "fix-login"})
	if !hasLine(s.Detail, "Changed files", "cannot read the changed files: git: not a repository") {
		t.Fatalf("error %+v", s.Detail.Sections)
	}
}

func hasLine(d *view.Detail, title, line string) bool {
	for _, sec := range d.Sections {
		if sec.Title == title {
			for _, l := range sec.Lines {
				if l == line {
					return true
				}
			}
		}
	}
	return false
}

func TestConversationsShowAccountAndSwitchKey(t *testing.T) {
	d := tasksFixture()
	d.Convs[0].Account = "work"
	d.AccountTools = map[string]bool{"claude": true}
	s := load(t, &viewtest.Fake{TasksData: d}, view.ScreenTasks, view.Params{Tab: "conversations"})
	r := s.Rows[0]
	if r.Cells[1] != "claude@work" || s.Rows[1].Cells[1] != "claude" && s.Rows[1].Cells[1] != "codex" {
		t.Fatalf("tool cells %q %q", r.Cells, s.Rows[1].Cells)
	}
	a, ok := actionByID(r.Actions, view.ActionSwitch)
	if !ok || a.Key != "a" || strings.Join(a.Argv, " ") != "agent switch "+r.ID || a.WithFlag("--account=x").Argv[3] != "--account=x" {
		t.Fatalf("switch %+v", a)
	}
	for _, row := range s.Rows {
		if _, ok := actionByID(row.Actions, view.ActionSwitch); ok != (row.Cells[1] != "codex") {
			t.Fatalf("switch key on %q: %v (only tools with accounts)", row.Cells, ok)
		}
	}
}
