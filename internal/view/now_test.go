package view_test

import (
	"context"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

var now0 = time.Date(2026, 12, 9, 12, 4, 31, 0, time.UTC)

func activeProject(id string) workspace.Project {
	return workspace.Project{ID: id, Session: id, Root: "/src/" + id, Status: workspace.StatusActive,
		Windows: []workspace.Window{{Key: "main", Panes: []workspace.Pane{{Title: "shell", Restart: "never"}}}}}
}

func TestNowLineOrderAndQuiet(t *testing.T) {
	if got := view.NowLine(view.NowInputs{}, now0).String(); got != "all quiet" {
		t.Fatalf("no inputs: %q", got)
	}
	stale, zero := 3, 0
	ws := &view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{activeProject("api"), activeProject("web")}},
		Ops: []reconcile.Op{{Project: "api", Kind: reconcile.KindCreatePane}, {Project: "web", Kind: reconcile.KindReportExtra}}}
	tasks := &view.TasksData{Tasks: []task.Task{{ID: "t1", Project: "gone", Status: task.StatusOpen}, {ID: "t2", Project: "api", Status: task.StatusOpen}},
		Sessions: map[string]bool{"api": true}, States: map[string]string{}}
	hub := &view.HubState{Report: confighub.Report{Items: []confighub.ItemReport{
		{ID: "mcp.a", Renderings: []confighub.Rendering{{State: confighub.StatePending}}},
		{ID: "mcp.b", Renderings: []confighub.Rendering{{State: confighub.StateInSync}, {State: confighub.StateUnsupported}}},
		{ID: "mcp.c", Renderings: []confighub.Rendering{{State: confighub.StateUntrusted}, {State: confighub.StateEdited}}},
	}}}
	in := view.NowInputs{
		Agents:    &view.AgentsStatus{Counts: map[string]int{conv.StateWaiting: 2, conv.StateWorking: 3}},
		Workspace: ws, Tasks: tasks, Stale: &stale, Hub: hub,
		Doctor: &view.DoctorVerdict{Word: view.VerdictAttention, At: now0.Add(-2 * time.Minute)},
	}
	n := view.NowLine(in, now0)
	want := "2 waiting for you · 3 working · 1 project to apply · 1 session lost · 3 stale notes · 2 config items need attention · doctor: needs attention (2 min ago)"
	if n.String() != want {
		t.Fatalf("now line\n got %q\nwant %q", n.String(), want)
	}
	screens := []view.ScreenID{view.ScreenTasks, view.ScreenTasks, view.ScreenWorkspaces, view.ScreenTasks, view.ScreenKnowledge, view.ScreenConfig, view.ScreenDoctor}
	tones := []view.Tone{view.ToneWarn, view.ToneInfo, view.ToneWarn, view.ToneCrit, view.ToneWarn, view.ToneWarn, view.ToneWarn}
	for i, p := range n.Parts {
		if p.Screen != screens[i] || p.Tone != tones[i] {
			t.Errorf("part %d %+v: want screen %s tone %s", i, p, screens[i], tones[i])
		}
	}

	// An empty part is left out; no doctor verdict, no doctor part.
	in.Stale, in.Doctor = &zero, nil
	in.Agents = &view.AgentsStatus{Counts: map[string]int{conv.StateWorking: 1}}
	if got, want := view.NowLine(in, now0).String(), "1 working · 1 project to apply · 1 session lost · 2 config items need attention"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	// Unknown sessions (tmux unreadable) never count as lost, and the
	// plan of an unreadable tmux is not counted either.
	tasks.SnapErr = view.ErrTmuxUnavailable
	ws.SnapErr = view.ErrTmuxUnavailable
	in.Hub = nil
	if got := view.NowLine(in, now0).String(); got != "1 working" {
		t.Fatalf("tmux unreadable: %q", got)
	}
}

func TestStartScreenTasksWhenWaiting(t *testing.T) {
	f := &viewtest.Fake{AgentsData: view.AgentsStatus{Counts: map[string]int{conv.StateWorking: 1}}}
	if got := view.StartScreen(context.Background(), f); got != view.ScreenWorkspaces {
		t.Fatalf("nobody waits: %s", got)
	}
	f.AgentsData.Counts[conv.StateWaiting] = 1
	if got := view.StartScreen(context.Background(), f); got != view.ScreenTasks {
		t.Fatalf("one waits: %s", got)
	}
	f.AgentsErr = context.DeadlineExceeded
	if got := view.StartScreen(context.Background(), f); got != view.ScreenWorkspaces {
		t.Fatalf("agents unreadable: %s", got)
	}
	// The start screen is chosen before the first frame: from the agent
	// records only, never the full Tasks load (which reads tmux).
	if n := f.Calls("Tasks") + f.Calls("Workspace"); n != 0 {
		t.Fatalf("StartScreen made %d Tasks/Workspace loads", n)
	}
}

func TestStartScreenRealSourceReadsNoTmux(t *testing.T) {
	h := viewtest.NewHome(t)
	h.Env.NewTmux = func(string) (view.Tmux, error) {
		t.Error("StartScreen read tmux")
		return nil, view.ErrTmuxUnavailable
	}
	if got := view.StartScreen(context.Background(), h.Source()); got != view.ScreenWorkspaces {
		t.Fatalf("empty home: %s", got)
	}
	h.PutConv(conv.Conversation{ID: "01CW", Tool: "claude", Name: "w", State: conv.StateWaiting})
	// A waiting record whose tool lock is not held counts as stopped.
	if got := view.StartScreen(context.Background(), h.Source()); got != view.ScreenWorkspaces {
		t.Fatalf("stopped conversation: %s", got)
	}
}

func TestScreensNavAndParse(t *testing.T) {
	titles := []string{"Workspaces", "Tasks", "Knowledge", "Agent config", "Host", "History", "Doctor", "Settings"}
	if len(view.Screens) != len(titles) {
		t.Fatalf("screens %v", view.Screens)
	}
	for i, id := range view.Screens {
		if id.Title() != titles[i] {
			t.Errorf("%s: title %q want %q", id, id.Title(), titles[i])
		}
		if got, err := view.ParseScreen(string(id)); err != nil || got != id {
			t.Errorf("parse %s: %v %v", id, got, err)
		}
	}
	if _, err := view.ParseScreen("nope"); err == nil {
		t.Fatal("unknown screen accepted")
	}
	if got := view.LoadingText(view.ScreenDoctor); got != "Loading Doctor…" {
		t.Fatalf("loading %q", got)
	}
	if got := view.AsOf(time.Date(2026, 1, 1, 15, 4, 5, 0, time.UTC)); got != "as of 15:04:05" {
		t.Fatalf("as of %q", got)
	}
}

func TestLoadCancelledIsAnError(t *testing.T) {
	f := &viewtest.Fake{WSErr: context.Canceled}
	if _, err := view.Load(context.Background(), f, view.ScreenWorkspaces, view.Params{}); err == nil {
		t.Fatal("a cancelled load must be a Go error")
	}
	f = &viewtest.Fake{WS: view.WorkspaceData{WS: &view.Workspace{}, Snap: tmux.Snapshot{}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := view.Load(ctx, f, view.ScreenWorkspaces, view.Params{}); err == nil {
		t.Fatal("a done context must be a Go error")
	}
}
