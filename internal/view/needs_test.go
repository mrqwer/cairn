package view_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// TestHomeSections: Needs you holds permission prompts, then questions
// (longest waiting first), then finished turns (idle, done, failed) not
// read since their last activity, within a day (newest first), from every
// project, implicit or not, and unassigned; Working the busy and starting
// ones, newest first. Read, stopped, archived and day-old finished
// conversations are in neither.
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
		{ID: "01IDLE", Name: "idle", Tool: "claude", Project: "api", State: conv.StateIdle, LastActivityAt: at.Add(-30 * time.Second)},
		{ID: "01READ", Name: "read", Tool: "claude", Project: "api", State: conv.StateIdle, LastActivityAt: at.Add(-time.Hour)},
		{ID: "01HOOK", Name: "hook", Tool: "claude", Project: "api", State: conv.StateWaiting, WaitingFor: conv.WaitingPermission,
			PendingTool: &conv.PendingTool{Tool: "Bash", Summary: "go test ./..."}, LastActivityAt: at.Add(-10 * time.Second)},
		{ID: "01ARCH", Name: "arch", Tool: "claude", Project: "api", State: conv.StateWaiting, ArchivedAt: &at, LastActivityAt: at},
	}
	f.TasksData.States = nil
	f.TasksData.Seen = map[string]time.Time{"01READ": at.Add(-time.Minute), "01IDLE": at.Add(-time.Hour)}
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
	if got, want := ids(s.Home.NeedsYou), []string{"01PERM", "01HOOK", "01ASK2", "01ASK", "01IDLE", "01FAIL", "01DONE"}; !reflect.DeepEqual(got, want) {
		t.Errorf("needs you %v, want %v", got, want)
	}
	if got, want := ids(s.Home.WorkingNow), []string{"01START", "01BUSY"}; !reflect.DeepEqual(got, want) {
		t.Errorf("working %v, want %v", got, want)
	}
	perm := s.Home.NeedsYou[0]
	if perm.Waiting != view.WaitingPermission || view.ToolAt(perm) != "claude@work" || perm.Cwd != "/src/api" ||
		view.NeedWhat(perm) != "permission: Bash" {
		t.Errorf("permission row %+v (%s · %s)", perm, view.ToolAt(perm), view.NeedWhat(perm))
	}
	if hook := s.Home.NeedsYou[1]; view.NeedWhat(hook) != "Bash: go test ./..." {
		t.Errorf("hooked permission row says %q", view.NeedWhat(hook))
	}
	if ask := s.Home.NeedsYou[2]; ask.Waiting != view.WaitingInput || view.ToolAt(ask) != "codex" || view.NeedWhat(ask) != "waiting for input" {
		t.Errorf("input row %+v", ask)
	}
}

// TestResumeHereAction: outside tmux, Enter resumes in the terminal: a
// conversation with a project in its own directory, one bound to a pane
// by attaching, one without a project as agent open does; a directory that
// is gone is refused before the UI exits.
func TestResumeHereAction(t *testing.T) {
	dir := t.TempDir()
	c := view.HomeConv{ID: "01A", Project: "api", Cwd: dir, State: conv.StateStopped}
	a := view.ResumeHereAction(c)
	if a.Mode != view.ModeExec || a.ID != view.ActionResume || !reflect.DeepEqual(a.Argv, []string{"agent", "open", "01A", "--cwd=" + dir}) {
		t.Errorf("stopped: %+v", a)
	}
	c.Bound = true // its pane is gone: still here
	if a := view.ResumeHereAction(c); a.Argv[len(a.Argv)-1] != "--cwd="+dir {
		t.Errorf("bound, not running: %+v", a)
	}
	c.Live = true
	if a := view.ResumeHereAction(c); !reflect.DeepEqual(a.Argv, []string{"agent", "open", "01A"}) || a.Mode != view.ModeExec {
		t.Errorf("in a pane: %+v", a)
	}
	if a := view.ResumeHereAction(view.HomeConv{ID: "01B", Cwd: dir}); !reflect.DeepEqual(a.Argv, []string{"agent", "open", "01B"}) {
		t.Errorf("no project: %+v", a)
	}
	gone := view.ResumeHereAction(view.HomeConv{ID: "01C", Project: "api", Cwd: dir + "/gone"})
	if gone.Disabled == "" || !strings.Contains(gone.Disabled, "is gone") {
		t.Errorf("gone directory: %+v", gone)
	}
}

// TestSeenMarks: MarkSeen keeps a mark per conversation and drops old ones.
func TestSeenMarks(t *testing.T) {
	dirs := xdg.Dirs{State: t.TempDir()}
	root := fsx.Root{Dir: "/"}
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if err := view.MarkSeen(root, dirs, "01OLD", at.Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := view.MarkSeen(root, dirs, "01A", at); err != nil {
		t.Fatal(err)
	}
	m := view.ReadSeen(root, dirs)
	if len(m) != 1 || !m["01A"].Equal(at) {
		t.Errorf("marks %v", m)
	}
}

// TestNeedWhatBarePermission: a reason that only says "permission" names
// the tool instead of repeating the word.
func TestNeedWhatBarePermission(t *testing.T) {
	for _, c := range []view.HomeConv{
		{Tool: "claude", State: "waiting", Waiting: view.WaitingPermission, Reason: "permission"},
		{Tool: "claude", State: "waiting", Waiting: view.WaitingPermission},
	} {
		if got := view.NeedWhat(c); got != "permission: claude" {
			t.Errorf("%+v: %q", c, got)
		}
	}
}
