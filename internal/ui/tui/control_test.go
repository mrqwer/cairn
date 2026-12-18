package tui_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/ui/term"
)

// The control surface: one key per action on the selected row; the
// destructive ones ask y/N (naming the command) before they run.
func TestControlKeys(t *testing.T) {
	m, c := homeModel(t)
	runs := func(ks string, want ...string) {
		t.Helper()
		e := keys(t, m, c, typed(ks)...)
		if e.Run == nil || !slices.Equal(plain(e.Run.Argv), want) {
			t.Fatalf("%s: %+v, want %q", ks, e.Run, want)
		}
	}
	asks := func(k, question string) {
		t.Helper()
		if e := keys(t, m, c, typed(k)...); e.Run != nil {
			t.Fatalf("%s ran without asking: %+v", k, e.Run)
		}
		contains(t, frame(m, 120, 40), question)
	}
	// On the project: s reads the stop's plan, then asks; n cancels.
	stop := func(plan string) {
		t.Helper()
		e := keys(t, m, c, typed("s")...)
		if e.Run != nil || e.Prompt == nil || !slices.Equal(e.Prompt.Preview, []string{"project", "stop", "api", "--plan"}) {
			t.Fatalf("s: %+v", e)
		}
		m.SetPrompt(e.PromptSeq, *e.Prompt, []byte(plan), 0, nil)
	}
	const calm = "would close the tmux session api of project api (2 windows)\nnot undoable; cairn open api starts it again\n"
	stop(calm)
	contains(t, frame(m, 120, 40), "cairn project stop api --yes")
	if e := keys(t, m, c, typed("n")...); e.Run != nil {
		t.Fatal("n confirmed the stop")
	}
	stop(calm)
	contains(t, frame(m, 120, 40), "[y/N]")
	runs("y", "project", "stop", "api", "--yes")
	// Unsaved work: the question names it, y does not answer, Y runs it
	// with --force.
	risky := "would close the tmux session api of project api (2 windows)\n  unsaved work: window editor (pane %3) runs nvim\n  (closing it anyway needs --force)\nnot undoable\n"
	stop(risky)
	contains(t, frame(m, 200, 40), "unsaved work: window editor (pane %3) runs nvim", "--force")
	c.add(time.Second)
	if e := keys(t, m, c, typed("y")...); e.Run != nil {
		t.Fatal("y confirmed a stop with unsaved work")
	}
	stop(risky)
	c.add(time.Second)
	runs("Y", "project", "stop", "api", "--yes", "--force")
	// w asks the window's name, then runs at once (nothing destroyed).
	keys(t, m, c, typed("w")...)
	contains(t, frame(m, 120, 40), "New window", "cairn project window add api")
	keys(t, m, c, typed("logs")...)
	e := keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"project", "window", "add", "api", "logs"}) {
		t.Fatalf("w: %+v", e.Run)
	}
	// W picks the window, then asks y/N naming it.
	keys(t, m, c, typed("W")...)
	contains(t, frame(m, 120, 40), "Close window")
	keys(t, m, c, key(term.KeyEnter))
	b := frame(m, 120, 40)
	contains(t, b, "[y/N]", "cairn project window rm api ")
	e = keys(t, m, c, typed("y")...)
	if e.Run == nil || len(e.Run.Argv) != 5 || !slices.Equal(e.Run.Argv[:4], []string{"project", "window", "rm", "api"}) {
		t.Fatalf("W y: %+v", e.Run)
	}
	// d archives the project (asks).
	asks("d", "cairn project archive api")
	keys(t, m, c, typed("n")...)

	// On a conversation: X restarts, D deletes; both ask.
	keys(t, m, c, typed("ljjj")...)
	asks("X", `cairn agent restart 01C1 --yes`)
	runs("y", "agent", "restart", "01C1", "--yes")
	asks("D", `cairn agent rm 01C1`)
	runs("y", "agent", "rm", "01C1")
	// The palette lists them, the go action and a new conversation first.
	keys(t, m, c, typed(":")...)
	b = frame(m, 120, 40)
	contains(t, b, "restart conversation", "delete with transcript")
	if i, j := strings.Index(b.Text(), "resume conversation"), strings.Index(b.Text(), "delete conversation"); i < 0 || j < i {
		t.Fatalf("palette order:\n%s", b.Text())
	}
}
