package tui_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/modules"
	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/ui/tui"
	"github.com/mrqwer/cairn/internal/view"
)

// sectionsModel is home on dataFake with a permission prompt (01C4, on
// another account, with a directory) besides the waiting login and the
// working cache; noTmux runs it outside tmux.
func sectionsModel(t *testing.T, noTmux bool) (*tui.Model, *clock) {
	t.Helper()
	f := dataFake()
	f.TasksData.Convs = append(f.TasksData.Convs, conv.Conversation{ID: "01C4", Name: "deploy", Tool: "claude", Account: "work", Project: "web",
		Cwd: "/src/web", WaitingReason: "Claude needs your permission to use Bash", LastActivityAt: t0.Add(-time.Minute)})
	f.TasksData.States["01C4"] = conv.StateWaiting
	f.TasksData.Convs[1].Cwd = "/src/api" // older: stopped
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), NoTmux: noTmux,
		Tools: []string{"claude", "codex", "agy"}})
	run(t, m, c, m.Init())
	return m, c
}

// TestHomeSections: Needs you (permission first) and Working sit above
// the projects; a title line has no action; Enter on a row resumes it;
// a filter hides both sections.
func TestHomeSections(t *testing.T) {
	m, c := sectionsModel(t, false)
	b := frame(m, 120, 40)
	ls := lines(b)
	want := []string{"Needs you (2)", "claude@work", "Working (1)", "▸ api"}
	at := 0
	for _, w := range want {
		for at < len(ls) && !strings.Contains(ls[at], w) {
			at++
		}
		if at == len(ls) {
			t.Fatalf("frame lacks %q in order %q:\n%s", w, want, b.Text())
		}
	}
	perm := ls[2]
	for _, w := range []string{"●", "claude@work", "web", "deploy", "Claude needs your permission to use Bash"} {
		if !strings.Contains(perm, w) {
			t.Errorf("permission row %q lacks %q", perm, w)
		}
	}
	if !strings.Contains(ls[3], "login") || !strings.Contains(ls[3], "waiting for input") {
		t.Errorf("second row %q, want login waiting for input", ls[3])
	}
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run != nil {
		t.Fatalf("Enter on a title ran %+v", e.Run)
	}
	keys(t, m, c, typed("j")...)
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01C4"}) || e.Run.Mode != view.ModeRun {
		t.Fatalf("Enter on a Needs you row: %+v", e.Run)
	}
	// n on a section row starts a conversation in that row's project.
	if e := keys(t, m, c, typed("nu")...); e.Run == nil || !slices.Contains(e.Run.Argv, "--project=web") {
		t.Fatalf("nu on a section row: %+v", e.Run)
	}
	keys(t, m, c, typed("/api")...)
	lacks(t, frame(m, 120, 40), "Needs you", "Working (")
}

// TestHomeSectionSelectionByIdentity: a refresh keeps the cursor on the
// same section row, and when that conversation left the section, on the
// section's title.
func TestHomeSectionSelectionByIdentity(t *testing.T) {
	f := dataFake()
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	keys(t, m, c, typed("jjj")...) // Working: cache
	if !strings.Contains(selected(t, frame(m, 120, 40)), "cache") {
		t.Fatalf("not on cache:\n%s", frame(m, 120, 40).Text())
	}
	f.TasksData.States["01C0"] = conv.StateWaiting // Needs you grows by one line
	run(t, m, c, m.Refresh(view.ScreenHome))
	if s := selected(t, frame(m, 120, 40)); !strings.Contains(s, "cache") {
		t.Fatalf("the refresh moved the selection to %q", s)
	}
	keys(t, m, c, typed("kk")...)               // Needs you: login
	f.TasksData.States["01C1"] = conv.StateIdle // login leaves it
	run(t, m, c, m.Refresh(view.ScreenHome))
	if s := selected(t, frame(m, 120, 40)); !strings.Contains(s, "Needs you (1)") {
		t.Fatalf("selection %q, want the Needs you title once login left it", s)
	}
}

// TestHomeResumeOutsideTmux: outside tmux Enter on a conversation ends
// the UI (exec) and resumes in this terminal in its own directory; a live
// one (waiting in its pane) is gone to as it is.
func TestHomeResumeOutsideTmux(t *testing.T) {
	m, c := sectionsModel(t, true)
	keys(t, m, c, typed("j")...)
	e := keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || e.Run.Mode != view.ModeExec || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01C4"}) {
		t.Fatalf("Enter on a waiting conversation outside tmux: %+v", e.Run)
	}
	keys(t, m, c, typed("/older")...) // stopped, in /src/api
	e = keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || e.Run.Mode != view.ModeExec || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01C0", "--cwd=/src/api"}) {
		t.Fatalf("Enter on a stopped conversation outside tmux: %+v", e.Run)
	}
	// The triage view too.
	keys(t, m, c, key(term.KeyEsc)) // clears the filter
	keys(t, m, c, typed("ga")...)
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || e.Run.Mode != view.ModeExec {
		t.Fatalf("triage Enter outside tmux: %+v", e.Run)
	}
	// Inside tmux nothing changes: the job switches the client.
	m, c = sectionsModel(t, false)
	keys(t, m, c, typed("/older")...)
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || e.Run.Mode != view.ModeRun || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01C0"}) {
		t.Fatalf("Enter inside tmux: %+v", e.Run)
	}
}
