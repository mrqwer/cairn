package tui_test

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/ui/tui"
	"github.com/mrqwer/cairn/v3/internal/view"
	vrun "github.com/mrqwer/cairn/v3/internal/view/run"
	"github.com/mrqwer/cairn/v3/internal/workspace"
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
	f.TasksData.Convs[1].Cwd = os.TempDir() // older: stopped, in a directory that exists
	// deploy and login run in panes (bound): they can be answered.
	f.WS.WS.Projects[1].Windows = append(f.WS.WS.Projects[1].Windows, workspace.Window{Key: workspace.ConvWindowPrefix + "01C4",
		Panes: []workspace.Pane{{Role: workspace.RoleAgent, Agent: "01C4"}}})
	f.WS.WS.Projects[0].Windows = append(f.WS.WS.Projects[0].Windows, workspace.Window{Key: workspace.ConvWindowPrefix + "01C1",
		Panes: []workspace.Pane{{Role: workspace.RoleAgent, Agent: "01C1"}}})
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), NoTmux: noTmux,
		Tools: []string{"claude", "codex", "agy"}})
	run(t, m, c, m.Init())
	return m, c
}

// TestHomeSections: Needs you (permission first) and Working sit above
// the projects; titles never take the cursor; Enter on a row resumes it;
// a filter and the picker hide both sections.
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
	for _, w := range []string{"▌", "●", "claude@work", "web", "deploy", "permission: Bash"} {
		if !strings.Contains(perm, w) {
			t.Errorf("permission row %q lacks %q (and the cursor starts on it)", perm, w)
		}
	}
	if !strings.Contains(ls[3], "login") || !strings.Contains(ls[3], "waiting for input") {
		t.Errorf("second row %q, want login waiting for input", ls[3])
	}
	// Titles are skipped both ways.
	keys(t, m, c, typed("gg")...)
	keys(t, m, c, typed("k")...)
	if s := selected(t, frame(m, 120, 40)); !strings.Contains(s, "deploy") {
		t.Fatalf("gg k left the first row for %q", s)
	}
	keys(t, m, c, typed("jj")...)
	if s := selected(t, frame(m, 120, 40)); !strings.Contains(s, "cache") {
		t.Fatalf("j over the Working title: %q", s)
	}
	keys(t, m, c, typed("kk")...)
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

// TestHomePickerWithoutSections: M-p (cairn ui --pick) is a project
// switcher: no sections, and Enter on the empty filter opens the first
// project, as before v3.
func TestHomePickerWithoutSections(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(dataFake(), tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), Pick: true})
	run(t, m, c, m.Init())
	lacks(t, frame(m, 120, 40), "Needs you", "Working (")
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"open", "api"}) || e.Run.Mode != view.ModeExec {
		t.Fatalf("Enter in the picker: %+v", e.Run)
	}
}

// TestHomeSectionSelectionByIdentity: a refresh keeps the cursor on the
// same section row; when that conversation left the section, on the
// section's first row.
func TestHomeSectionSelectionByIdentity(t *testing.T) {
	f := dataFake()
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	keys(t, m, c, typed("j")...) // Working: cache
	if !strings.Contains(selected(t, frame(m, 120, 40)), "cache") {
		t.Fatalf("not on cache:\n%s", frame(m, 120, 40).Text())
	}
	f.TasksData.States["01C0"] = conv.StateWaiting // Needs you grows by one line
	run(t, m, c, m.Refresh(view.ScreenHome))
	if s := selected(t, frame(m, 120, 40)); !strings.Contains(s, "cache") {
		t.Fatalf("the refresh moved the selection to %q", s)
	}
	keys(t, m, c, typed("k")...)                   // Needs you: login, below older
	f.TasksData.States["01C1"] = conv.StateStopped // login leaves it
	run(t, m, c, m.Refresh(view.ScreenHome))
	if s := selected(t, frame(m, 120, 40)); !strings.Contains(s, "older") {
		t.Fatalf("selection %q, want Needs you's first row once login left it", s)
	}
}

// TestHomeAnswerKeys: on a permission row y and ! first read the prompt
// (the CLI's --json), then ask y/N naming the command and run exactly the
// argv the CLI printed; an approve it does not offer runs nothing; R asks
// for a reply line; g i jumps to Needs you.
func TestHomeAnswerKeys(t *testing.T) {
	m, c := sectionsModel(t, false)
	e := keys(t, m, c, typed("y")...)
	if e.Prompt == nil || !slices.Equal(e.Prompt.Preview, []string{"agent", "approve", "01C4", "--json"}) {
		t.Fatalf("y: %+v", e)
	}
	shown := `{"id":"01C4","tool":"claude","command":"go test ./...","fp":"3f9c","approve":["cairn","agent","approve","01C4","--prompt","3f9c"],"deny":["cairn","agent","deny","01C4","--prompt","3f9c"]}`
	m.SetPrompt(e.PromptSeq, *e.Prompt, []byte(shown), 0, nil)
	contains(t, frame(m, 120, 40), `Approve once "go test ./..." in "deploy" (claude · web)?`)
	contains(t, frame(m, 120, 40), "Y approve once · any other key cancels")
	contains(t, frame(m, 120, 40), `cairn agent approve 01C4 --prompt 3f9c`)
	c.add(time.Second) // a key pressed once the question is on screen
	e = keys(t, m, c, typed("Y")...)
	if e.Run == nil || !slices.Equal(e.Run.Argv, []string{"agent", "approve", "01C4", "--prompt", "3f9c"}) {
		t.Fatalf("y y: %+v", e.Run)
	}
	m.JobStarted(1, e.Run.Argv)
	m.JobEvent(vrun.JobEvent{Job: 1, Done: true, Code: 0})

	e = keys(t, m, c, typed("!")...)
	m.SetPrompt(e.PromptSeq, *e.Prompt, []byte(`{"id":"01C4","command":"rm -rf x","deny":["cairn","agent","deny","01C4","--prompt","77aa"]}`), 0, nil)
	c.add(time.Second)
	if e = keys(t, m, c, typed("Y")...); e.Run == nil || !slices.Equal(e.Run.Argv, []string{"agent", "deny", "01C4", "--prompt", "77aa"}) {
		t.Fatalf("! y: %+v", e.Run)
	}
	m.JobStarted(2, e.Run.Argv)
	m.JobEvent(vrun.JobEvent{Job: 2, Done: true, Code: 0})

	// Not approvable (no approve argv), refused (exit 3), or an argv for
	// another conversation: nothing runs.
	e = keys(t, m, c, typed("y")...)
	m.SetPrompt(e.PromptSeq, *e.Prompt, []byte(`{"id":"01C4","command":"x","deny":["cairn","agent","deny","01C4","--prompt","1"]}`), 0, nil)
	contains(t, frame(m, 120, 40), view.ApproveOff)
	e = keys(t, m, c, typed("y")...)
	m.SetPrompt(e.PromptSeq, *e.Prompt, []byte("cairn: the prompt changed (no permission prompt on screen)\n"), 3, nil)
	contains(t, frame(m, 120, 40), "the prompt changed")
	e = keys(t, m, c, typed("y")...)
	m.SetPrompt(e.PromptSeq, *e.Prompt, []byte(`{"id":"01C4","approve":["cairn","agent","approve","01ZZ","--prompt","1"]}`), 0, nil)
	c.add(time.Second)
	if e = keys(t, m, c, typed("Y")...); e.Run != nil {
		t.Fatalf("an argv for another conversation ran: %+v", e.Run)
	}

	// R on login (waiting for input, in its pane) asks for one line.
	keys(t, m, c, typed("j")...)
	keys(t, m, c, typed("R")...)
	contains(t, frame(m, 120, 40), view.FormReply)
	m.Key(term.Key{Code: term.KeyPaste, Paste: "-use the second one"})
	e = keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(e.Run.Argv, []string{"agent", "send", "01C1", "--", "-use the second one"}) {
		t.Fatalf("R: %+v", e.Run)
	}
	m.JobStarted(3, e.Run.Argv)
	m.JobEvent(vrun.JobEvent{Job: 3, Done: true, Code: 0})

	// g i from another screen: home, on Needs you's first row.
	keys(t, m, c, typed("gd")...)
	keys(t, m, c, typed("gi")...)
	if s := selected(t, frame(m, 120, 40)); !strings.Contains(s, "deploy") {
		t.Fatalf("g i: %q", s)
	}
}

// TestHomePreviewMarksRead: a conversation is marked read once its
// preview has been on screen for a second, or on R; scrolling past is not
// reading.
func TestHomePreviewMarksRead(t *testing.T) {
	f := dataFake()
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	m.SetSize(120, 40)
	for _, k := range []string{"j", "k", "j"} { // over login and back, quickly
		if e := press(t, m, c, typed(k)...); e.Seen != "" {
			t.Fatalf("scrolling marked %q", e.Seen)
		}
		c.add(300 * time.Millisecond)
	}
	press(t, m, c, typed("k")...) // login, and it stays
	c.add(500 * time.Millisecond)
	if e := m.Poll(); e.Seen != "" {
		t.Fatalf("marked %q after half a second", e.Seen)
	}
	c.add(600 * time.Millisecond)
	if e := m.Poll(); e.Seen != "01C1" {
		t.Fatalf("Poll after 1.1s marked %q, want 01C1", e.Seen)
	}
	c.add(2 * time.Second)
	if e := m.Poll(); e.Seen != "" {
		t.Fatalf("marked again: %q", e.Seen)
	}
	// A new turn ends while the cursor stays: a second later it is marked again.
	for i := range f.TasksData.Convs {
		if f.TasksData.Convs[i].ID == "01C1" {
			f.TasksData.Convs[i].LastActivityAt = c.now()
		}
	}
	run(t, m, c, m.Refresh(view.ScreenHome))
	if e := m.Poll(); e.Seen != "" {
		t.Fatalf("marked %q as the turn ended", e.Seen)
	}
	c.add(1100 * time.Millisecond)
	if e := m.Poll(); e.Seen != "01C1" {
		t.Fatalf("after a new turn: marked %q, want 01C1", e.Seen)
	}
}

// TestHomeLatePrompt: a prompt read that comes back once the user moved
// on (into the reply form, the filter, another row) or was asked again
// is dropped: the keys typed meanwhile answer nothing. A y/N needs a key
// pressed after it appeared.
func TestHomeLatePrompt(t *testing.T) {
	shown := []byte(`{"id":"01C4","command":"rm -rf /important","approve":["cairn","agent","approve","01C4","--prompt","3f9c"]}`)
	noRun := func(t *testing.T, m *tui.Model, c *clock, ks ...term.Key) {
		t.Helper()
		for _, k := range ks {
			if e := press(t, m, c, k); e.Run != nil {
				t.Fatalf("a typed-ahead key ran %v", e.Run.Argv)
			}
		}
		if strings.Contains(frame(m, 120, 40).Text(), "Y approve once") {
			t.Fatalf("a late prompt asked:\n%s", frame(m, 120, 40).Text())
		}
	}
	t.Run("reply form", func(t *testing.T) {
		m, c := sectionsModel(t, false)
		e := keys(t, m, c, typed("y")...) // deploy
		keys(t, m, c, typed("jR")...)     // reply to login
		m.SetPrompt(e.PromptSeq, *e.Prompt, shown, 0, nil)
		noRun(t, m, c, typed("Yes")...)
		contains(t, frame(m, 120, 40), view.FormReply)
	})
	t.Run("filter", func(t *testing.T) {
		m, c := sectionsModel(t, false)
		e := keys(t, m, c, typed("y")...)
		keys(t, m, c, typed("/")...)
		m.SetPrompt(e.PromptSeq, *e.Prompt, shown, 0, nil)
		noRun(t, m, c, typed("Y")...)
	})
	t.Run("moved cursor", func(t *testing.T) {
		m, c := sectionsModel(t, false)
		e := keys(t, m, c, typed("y")...)
		keys(t, m, c, typed("jj")...)
		m.SetPrompt(e.PromptSeq, *e.Prompt, shown, 0, nil)
		contains(t, frame(m, 120, 40), view.PromptMoved)
		noRun(t, m, c, typed("Y")...)
	})
	t.Run("asked again while out", func(t *testing.T) {
		m, c := sectionsModel(t, false)
		first := keys(t, m, c, typed("y")...)
		if again := keys(t, m, c, typed("y")...); again.Prompt != nil {
			t.Fatalf("a second read while one is out: %+v", again.Prompt)
		}
		m.SetPrompt(first.PromptSeq, *first.Prompt, shown, 0, nil)
		contains(t, frame(m, 120, 40), "Y approve once · any other key cancels")
	})
	t.Run("typeahead", func(t *testing.T) {
		m, c := sectionsModel(t, false)
		e := keys(t, m, c, typed("y")...)
		m.SetPrompt(e.PromptSeq, *e.Prompt, shown, 0, nil)
		c.add(50 * time.Millisecond)
		if e := keys(t, m, c, typed("Y")...); e.Run != nil {
			t.Fatalf("a key 50ms after the question ran %v", e.Run.Argv)
		}
		contains(t, frame(m, 120, 40), `"rm -rf /important" in "deploy" (claude · web)`)
		narrow := frame(m, 80, 24) // wrapped, not cut: the command and the argv it runs
		contains(t, narrow, `"rm -rf /important"`)
		contains(t, narrow, "cairn agent approve 01C4 --prompt 3f9c")
		c.add(400 * time.Millisecond)
		if e := keys(t, m, c, typed("Y")...); e.Run == nil || !slices.Equal(e.Run.Argv, []string{"agent", "approve", "01C4", "--prompt", "3f9c"}) {
			t.Fatalf("a fresh y: %+v", e.Run)
		}
	})
}

// TestHomeHeldY: a held y (500 ms to the first repeat, then every 33 ms,
// 2 s in all) approves nothing, whatever the prompt reads return in
// between: only Y (Shift+y) answers, and it does.
func TestHomeHeldY(t *testing.T) {
	m, c := sectionsModel(t, false)
	shown := []byte(`{"id":"01C4","command":"rm -rf /important","approve":["cairn","agent","approve","01C4","--prompt","3f9c"]}`)
	asking := func() bool {
		return strings.Contains(frame(m, 120, 40).Text(), "Y approve once · any other key cancels")
	}
	runs := 0
	var out *tui.Effect // the read still out
	var outAt time.Time
	for at := time.Duration(0); at <= 2*time.Second; {
		if out != nil && c.now().Sub(outAt) >= 80*time.Millisecond { // the read is back
			m.SetPrompt(out.PromptSeq, *out.Prompt, shown, 0, nil)
			out = nil
		}
		e := keys(t, m, c, typed("y")...)
		if e.Prompt != nil {
			out, outAt = &e, c.now()
		}
		if e.Run != nil {
			runs++
		}
		step := 33 * time.Millisecond
		if at == 0 {
			step = 500 * time.Millisecond
		}
		at += step
		c.add(step)
		if out != nil && c.now().Sub(outAt) >= 80*time.Millisecond {
			m.SetPrompt(out.PromptSeq, *out.Prompt, shown, 0, nil)
			out = nil
		}
	}
	if runs != 0 {
		t.Fatalf("held y: %d approvals", runs)
	}
	// Released; the question asked (again if a y closed it), then Y.
	c.add(time.Second)
	if !asking() {
		e := keys(t, m, c, typed("y")...)
		if e.Prompt == nil {
			t.Fatalf("no read on y:\n%s", frame(m, 120, 40).Text())
		}
		m.SetPrompt(e.PromptSeq, *e.Prompt, shown, 0, nil)
		c.add(500 * time.Millisecond)
	}
	if e := keys(t, m, c, typed("Y")...); e.Run == nil || !slices.Equal(e.Run.Argv, []string{"agent", "approve", "01C4", "--prompt", "3f9c"}) {
		t.Fatalf("Y did not answer: %+v", e.Run)
	}
	// Any other key, Esc or n among them, cancels and says so.
	for _, k := range []term.Key{key(term.KeyEsc), typed("n")[0], typed("y")[0], key(term.KeyEnter)} {
		m.JobEvent(vrun.JobEvent{Job: 0, Done: true})
		e := keys(t, m, c, typed("y")...)
		if e.Prompt == nil {
			continue // the approve job above is still running: no new read
		}
		m.SetPrompt(e.PromptSeq, *e.Prompt, shown, 0, nil)
		c.add(500 * time.Millisecond)
		if e := keys(t, m, c, k); e.Run != nil || e.Quit {
			t.Fatalf("%+v answered: %+v", k, e)
		}
		contains(t, frame(m, 120, 40), view.PromptCancelled)
	}
}

// TestHomeAnswerRefused: an approve, deny or reply the CLI refuses (exit
// 3) says the CLI's reason in the footer, and the screens reload.
func TestHomeAnswerRefused(t *testing.T) {
	m, c := sectionsModel(t, false)
	e := keys(t, m, c, typed("y")...)
	m.SetPrompt(e.PromptSeq, *e.Prompt, []byte(`{"id":"01C4","command":"x","approve":["cairn","agent","approve","01C4","--prompt","3f9c"]}`), 0, nil)
	c.add(time.Second)
	e = keys(t, m, c, typed("Y")...)
	m.JobStarted(1, e.Run.Argv)
	m.JobEvent(vrun.JobEvent{Job: 1, Line: "cairn: the prompt changed since it was read: press y again"})
	if !m.JobEvent(vrun.JobEvent{Job: 1, Done: true, Code: 3}) {
		t.Fatal("a refused answer must reload")
	}
	b := frame(m, 120, 40)
	contains(t, b, "the prompt changed since it was read")
	if strings.Contains(b.Text(), "differences found") {
		t.Fatalf("exit 3 read as sync's:\n%s", b.Text())
	}
}

// TestHomeResumeOutsideTmux: outside tmux Enter on a conversation ends
// the UI (exec) and resumes in this terminal in its own directory; a live
// one (waiting in its pane) is gone to as it is.
func TestHomeResumeOutsideTmux(t *testing.T) {
	m, c := sectionsModel(t, true)
	e := keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || e.Run.Mode != view.ModeExec || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01C4"}) {
		t.Fatalf("Enter on a waiting conversation outside tmux: %+v", e.Run)
	}
	keys(t, m, c, typed("/older")...) // stopped, in os.TempDir()
	e = keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || e.Run.Mode != view.ModeExec || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01C0", "--cwd=" + os.TempDir()}) {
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

// TestWorkingCtx: a Working row shows its context use (spec v3 §8.4);
// an observed one has the lighter glyph.
func TestWorkingCtx(t *testing.T) {
	f := dataFake()
	working := ""
	for id, s := range f.TasksData.States {
		if s == conv.StateWorking {
			working = id
		}
	}
	f.TasksData.Ctx = map[string]view.ConvCtx{working: {Pct: 91, Tokens: 182000, Window: 200000, Compactions: 2}}
	f.TasksData.Observed = map[string]bool{working: true}
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), Tools: []string{"claude"}})
	run(t, m, c, m.Init())
	b := frame(m, 140, 40)
	for _, l := range lines(b) {
		if strings.Contains(l, "ctx 91% ⟲2") {
			if !strings.Contains(l, "◔") {
				t.Errorf("observed working row %q lacks ◔", l)
			}
			return
		}
	}
	t.Fatalf("no Working row with its context use:\n%s", b.Text())
}
