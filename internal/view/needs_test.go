package view_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/view"
)

// TestHomeSections: Needs you holds permission prompts, then questions
// (longest waiting first), then turns finished within a day (newest
// first), from every project, implicit or not, and unassigned; Working
// the busy and starting ones, newest first. Idle, stopped, archived and
// day-old finished conversations are in neither.
func TestHomeSections(t *testing.T) {
	f := homeFake()
	at := f.Now()
	f.TasksData.Convs = []conv.Conversation{
		{ID: "01ASK", Name: "ask", Tool: "claude", Project: "api", State: conv.StateWaiting, WaitingReason: "Claude is waiting for your input", LastActivityAt: at.Add(-time.Hour)},
		{ID: "01PERM", Name: "perm", Tool: "claude", Account: "work", Project: "api", State: conv.StateWaiting,
			WaitingReason: "Claude needs your permission to use Bash", LastActivityAt: at.Add(-time.Minute), Cwd: "/src/api"},
		{ID: "01ASK2", Name: "ask2", Tool: "codex", State: conv.StateWaiting, LastActivityAt: at.Add(-2 * time.Hour)},
		{ID: "01DONE", Name: "done", Tool: "codex", Project: "api", State: conv.StateDone, LastActivityAt: at.Add(-time.Hour)},
		{ID: "01FAIL", Name: "fail", Tool: "codex", Project: "api", State: conv.StateFailed, LastActivityAt: at.Add(-time.Minute)},
		{ID: "01STALE", Name: "stale", Tool: "codex", Project: "api", State: conv.StateDone, LastActivityAt: at.Add(-view.DoneFresh - time.Minute)},
		{ID: "01BUSY", Name: "busy", Tool: "claude", Project: "api", State: conv.StateWorking, LastActivityAt: at.Add(-time.Hour)},
		{ID: "01START", Name: "start", Tool: "agy", Project: "api", State: conv.StateStarting, LastActivityAt: at},
		{ID: "01IDLE", Name: "idle", Tool: "claude", Project: "api", State: conv.StateIdle, LastActivityAt: at},
		{ID: "01ARCH", Name: "arch", Tool: "claude", Project: "api", State: conv.StateWaiting, ArchivedAt: &at, LastActivityAt: at},
	}
	f.TasksData.States = nil
	s, err := view.Load(context.Background(), f, view.ScreenHome, view.Params{})
	if err != nil {
		t.Fatal(err)
	}
	ids := func(cs []view.HomeConv) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.ID)
		}
		return out
	}
	if got, want := ids(s.Home.NeedsYou), []string{"01PERM", "01ASK2", "01ASK", "01FAIL", "01DONE"}; !reflect.DeepEqual(got, want) {
		t.Errorf("needs you %v, want %v", got, want)
	}
	if got, want := ids(s.Home.WorkingNow), []string{"01START", "01BUSY"}; !reflect.DeepEqual(got, want) {
		t.Errorf("working %v, want %v", got, want)
	}
	perm := s.Home.NeedsYou[0]
	if perm.Waiting != view.WaitingPermission || view.ToolAt(perm) != "claude@work" || perm.Cwd != "/src/api" ||
		view.NeedWhat(perm) != "Claude needs your permission to use Bash" {
		t.Errorf("permission row %+v (%s · %s)", perm, view.ToolAt(perm), view.NeedWhat(perm))
	}
	if ask := s.Home.NeedsYou[1]; ask.Waiting != view.WaitingInput || view.ToolAt(ask) != "codex" || view.NeedWhat(ask) != "waiting for input" {
		t.Errorf("input row %+v", ask)
	}
}

// TestResumeHereAction: outside tmux, Enter resumes in the terminal: in
// the conversation's own directory, unless it runs in a pane (attach).
func TestResumeHereAction(t *testing.T) {
	c := view.HomeConv{ID: "01A", Cwd: "/src/my api", State: conv.StateStopped}
	a := view.ResumeHereAction(c)
	if a.Mode != view.ModeExec || a.ID != view.ActionResume || !reflect.DeepEqual(a.Argv, []string{"agent", "open", "01A", "--cwd=/src/my api"}) {
		t.Errorf("stopped: %+v", a)
	}
	c.Live = true
	if a := view.ResumeHereAction(c); !reflect.DeepEqual(a.Argv, []string{"agent", "open", "01A"}) || a.Mode != view.ModeExec {
		t.Errorf("in a pane: %+v", a)
	}
	if a := view.ResumeHereAction(view.HomeConv{ID: "01B"}); !reflect.DeepEqual(a.Argv, []string{"agent", "open", "01B"}) {
		t.Errorf("no directory: %+v", a)
	}
}
