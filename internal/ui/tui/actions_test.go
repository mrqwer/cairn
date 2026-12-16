package tui_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/ui/tui"
	"github.com/mrqwer/cairn/v3/internal/view"
	vrun "github.com/mrqwer/cairn/v3/internal/view/run"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

// recorder is the order in which the fake terminal and runner were used.
type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) add(s string) {
	r.mu.Lock()
	r.calls = append(r.calls, s)
	r.mu.Unlock()
}

func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func (r *recorder) count(s string) int {
	n := 0
	for _, c := range r.list() {
		if c == s {
			n++
		}
	}
	return n
}

// fakeRunner is a tui.Runner that records what it is asked and lets the
// test drive the job events.
type fakeRunner struct {
	rec      *recorder
	events   chan vrun.JobEvent
	stopOnce sync.Once
	nextID   int
	release  chan struct{} // Handoff returns once it is closed
	relOnce  sync.Once
	code     int // Handoff's exit code
	execErr  error
	startErr error
	out      []byte // Output's answer
}

func newFakeRunner(rec *recorder) *fakeRunner {
	return &fakeRunner{rec: rec, events: make(chan vrun.JobEvent, 64), release: make(chan struct{}),
		execErr: errors.New("exec: no such file")}
}

func (f *fakeRunner) Start(_ context.Context, argv []string) (*vrun.Job, error) {
	f.rec.add("start " + strings.Join(argv, " "))
	if f.startErr != nil {
		return nil, f.startErr
	}
	f.nextID++
	return &vrun.Job{ID: f.nextID, Argv: argv}, nil
}

// Output records a read and answers out (code 0).
func (f *fakeRunner) Output(_ context.Context, argv []string, _ int64, _ time.Duration) ([]byte, int, error) {
	f.rec.add("output " + strings.Join(argv, " "))
	return f.out, 0, nil
}

func (f *fakeRunner) Cancel() error {
	f.rec.add("cancel")
	return nil
}

func (f *fakeRunner) Subscribe() (<-chan vrun.JobEvent, func()) {
	return f.events, func() { f.stopOnce.Do(func() { close(f.events) }) }
}

func (f *fakeRunner) Handoff(argv []string, tty *os.File) (int, error) {
	f.rec.add("handoff " + strings.Join(argv, " "))
	<-f.release
	return f.code, nil
}

// SignalHandoff records the signal; SIGKILL ends the fake child.
func (f *fakeRunner) SignalHandoff(sig syscall.Signal) error {
	f.rec.add("signal " + sig.String())
	if sig == syscall.SIGKILL {
		f.relOnce.Do(func() { close(f.release) })
	}
	return nil
}

func (f *fakeRunner) Exec(argv []string) error {
	f.rec.add("exec " + strings.Join(argv, " "))
	return f.execErr
}

// fakeTerm is a tui.Terminal at 120×40 that records what the loop does
// with it; the test sends its events and its one key after a handoff.
type fakeTerm struct {
	rec    *recorder
	events chan term.Event
	keys   chan struct{}
	hangup chan struct{} // ReadKey sees the terminal go away
	tty    *os.File

	mu    sync.Mutex
	frame string
}

func newFakeTerm(t *testing.T, rec *recorder) *fakeTerm {
	tty, err := os.Create(filepath.Join(t.TempDir(), "tty"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tty.Close() })
	return &fakeTerm{rec: rec, events: make(chan term.Event, 16), keys: make(chan struct{}, 1), hangup: make(chan struct{}), tty: tty}
}

func (f *fakeTerm) Events(context.Context) <-chan term.Event { return f.events }
func (f *fakeTerm) Size() (int, int, error)                  { return 120, 40, nil }
func (f *fakeTerm) Draw(b *term.Buffer, _ bool) error {
	f.mu.Lock()
	f.frame = b.Text()
	f.mu.Unlock()
	return nil
}
func (f *fakeTerm) Suspend() error          { f.rec.add("suspend"); return nil }
func (f *fakeTerm) Resume() error           { f.rec.add("resume"); return nil }
func (f *fakeTerm) Restore() error          { f.rec.add("restore"); return nil }
func (f *fakeTerm) Stop() error             { f.rec.add("stop"); return nil }
func (f *fakeTerm) TTY() *os.File           { return f.tty }
func (f *fakeTerm) text() string            { f.mu.Lock(); defer f.mu.Unlock(); return f.frame }
func (f *fakeTerm) press(s string)          { f.events <- term.Event{Keys: typed(s)} }
func (f *fakeTerm) pressKey(k term.KeyCode) { f.events <- term.Event{Keys: []term.Key{{Code: k}}} }

// act runs the palette entry q matches first (: q Enter), answering y to
// its question when yes; the log is opened first so frames show it.
func (f *fakeTerm) act(q string, yes bool) {
	ks := append(append(typed(":"), typed(q)...), term.Key{Code: term.KeyEnter})
	if yes {
		ks = append(ks, typed("y")...)
	}
	f.events <- term.Event{Keys: ks}
}

// palette is the keys that run the palette entry q matches first, with y
// when yes.
func palette(q string, yes bool) []term.Key {
	ks := append(append(typed(":"), typed(q)...), term.Key{Code: term.KeyEnter})
	if yes {
		ks = append(ks, typed("y")...)
	}
	return ks
}
func (f *fakeTerm) ReadKey(ctx context.Context) error {
	f.rec.add("readkey")
	select {
	case <-f.keys:
		return nil
	case <-f.hangup:
		return term.ErrHangup
	case <-ctx.Done():
		time.Sleep(20 * time.Millisecond) // putting the termios back
		f.rec.add("keyread done")
		return ctx.Err()
	}
}

// waitFrame waits until the last frame has every one of subs.
func (f *fakeTerm) waitFrame(t *testing.T, what string, subs ...string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s, ok := f.text(), true
		for _, sub := range subs {
			ok = ok && strings.Contains(s, sub)
		}
		if ok {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; frame:\n%s", what, f.text())
	return ""
}

func waitCalls(t *testing.T, rec *recorder, what string, cond func([]string) bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond(rec.list()) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; calls %q", what, rec.list())
}

// harness is the event loop over a fake terminal and runner.
type harness struct {
	rec    *recorder
	t      *fakeTerm
	r      *fakeRunner
	done   chan error
	cancel context.CancelFunc
}

func startFake(t *testing.T, src view.Source, o tui.Options) *harness {
	t.Helper()
	rec := &recorder{}
	h := &harness{rec: rec, t: newFakeTerm(t, rec), r: newFakeRunner(rec), done: make(chan error, 1)}
	o.Runner = h.r
	if o.Tools == nil {
		o.Tools = []string{"claude", "codex"}
	}
	if o.Now == nil {
		o.Now = func() time.Time { return t0 }
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		m := tui.New(src, o)
		m.Key(typed("L")[0]) // the command log on, as the frames below read it
		h.done <- tui.Run(ctx, h.t, m, src, nil)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Error("Run did not return after its context ended")
		}
	})
	return h
}

func (h *harness) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-h.done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
		return nil
	}
}

func (h *harness) running(t *testing.T) {
	t.Helper()
	select {
	case err := <-h.done:
		t.Fatalf("Run returned: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

// modelWithRunner is a model over f with a runner (U2) and its first load.
func modelWithRunner(t *testing.T, f *viewtest.Fake, id view.ScreenID) (*tui.Model, *clock) {
	t.Helper()
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Start: id, Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}),
		Tools: []string{"claude", "codex"}})
	run(t, m, c, m.Init())
	return m, c
}

func TestEveryTUIActionArgvAndMode(t *testing.T) {
	f := dataFake()
	f.Regrant = map[string][]string{}
	trusted := dataFake() // mcp.srv approved for claude: x untrusts it
	trusted.HubData.Report.Items[0].Renderings[1].Executable = true
	trusted.HubData.Report.Items[0].Renderings[1].Trusted = true
	// Every action is reached through the palette (": query Enter", y
	// where it asks); e, d, a and r are the keys of the shared map.
	cases := []struct {
		screen view.ScreenID
		nav    string // keys pressed before the action
		query  string // the palette query; "" presses key
		key    string
		argv   []string
		mode   view.Mode
	}{
		{view.ScreenWorkspaces, "", "run cairn sync", "", []string{"sync"}, view.ModeRun},
		{view.ScreenWorkspaces, "", "plan api", "", []string{"sync", "api", "--plan"}, view.ModeRun},
		{view.ScreenWorkspaces, "", "apply api", "", []string{"sync", "api"}, view.ModeRun},
		{view.ScreenWorkspaces, "", "", "\r", []string{"open", "api"}, view.ModeExec},
		{view.ScreenWorkspaces, "", "", "e", []string{"project", "edit", "api"}, view.ModeHandoff},
		{view.ScreenWorkspaces, "G", "adopt scratch", "", []string{"project", "import", "scratch"}, view.ModeHandoff},
		{view.ScreenWorkspaces, "G", "capture config", "", []string{"project", "import", "scratch", "--print"}, view.ModeRun},
		{view.ScreenTasks, "", "", "\r", []string{"task", "open", "fix-login"}, view.ModeExec},
		{view.ScreenTasks, "", "resume conversation", "", []string{"agent", "open", "01C1"}, view.ModeRun},
		{view.ScreenTasks, "", "review diff", "", []string{"task", "review", "fix-login"}, view.ModeHandoff},
		{view.ScreenTasks, "", "write record", "", []string{"task", "record", "fix-login", "--edit"}, view.ModeHandoff},
		{view.ScreenTasks, "", "", "d", []string{"agent", "archive", "01C1"}, view.ModeRun},
		{view.ScreenKnowledge, "", "still true", "", []string{"note", "confirm", "api/pool.md"}, view.ModeRun},
		{view.ScreenKnowledge, "", "", "e", []string{"note", "edit", "api/pool.md"}, view.ModeHandoff},
		{view.ScreenKnowledge, "", "", "d", []string{"note", "archive", "api/pool.md"}, view.ModeRun},
		{view.ScreenConfig, "", "diff mcp", "", []string{"config", "diff", "mcp.srv"}, view.ModeRun},
		{view.ScreenConfig, "", "apply mcp", "", []string{"config", "apply", "--item", "mcp.srv"}, view.ModeHandoff},
		{view.ScreenConfig, "", "trust mcp", "", []string{"config", "trust", "mcp.srv"}, view.ModeHandoff},
		{view.ScreenConfig, "", "untrust mcp", "", []string{"config", "untrust", "mcp.srv"}, view.ModeRun},
		{view.ScreenConfig, "", "adopt agent config", "", []string{"config", "adopt"}, view.ModeHandoff},
		{view.ScreenHost, "", "apply host", "", []string{"host", "apply"}, view.ModeHandoff},
		{view.ScreenHistory, "", "undo", "", []string{"undo", "000003"}, view.ModeRun},
		{view.ScreenHistory, "", "restore", "", []string{"history", "restore", "000003"}, view.ModeHandoff},
	}
	for _, tc := range cases {
		src := f
		if tc.screen == view.ScreenConfig && tc.query == "untrust mcp" {
			src = trusted
		}
		m, c := modelWithRunner(t, src, tc.screen)
		press(t, m, c, typed(tc.nav)...)
		var ks []term.Key
		switch {
		case tc.query != "":
			ks = palette(tc.query, false)
		case tc.key == "\r":
			ks = []term.Key{key(term.KeyEnter)}
		default:
			ks = typed(tc.key)
		}
		var e tui.Effect
		for _, k := range ks {
			e = m.Key(k)
		}
		if e.Run == nil { // it asks y/N first
			e = m.Key(typed("y")[0])
		}
		what := tc.query + tc.key
		if e.Run == nil {
			t.Errorf("%s %s: nothing to run (footer %q)", tc.screen, what, lines(frame(m, 120, 40))[39])
			continue
		}
		if !slices.Equal(plain(e.Run.Argv), tc.argv) || e.Run.Mode != tc.mode {
			t.Errorf("%s %s: %q %s, want %q %s", tc.screen, what, e.Run.Argv, e.Run.Mode, tc.argv, tc.mode)
		}
	}
	// The forms: n (new task) and f (finish) complete their argv first.
	m, c := modelWithRunner(t, f, view.ScreenTasks)
	var e tui.Effect
	for _, k := range palette("finish fix", false) {
		e = m.Key(k)
	}
	if e.Run != nil {
		t.Fatalf("finish ran at once: %+v", e.Run)
	}
	press(t, m, c, key(term.KeyRight))
	e = m.Key(key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"task", "finish", "fix-login", "--pr"}) || e.Run.Mode != view.ModeHandoff {
		t.Fatalf("finish form: %+v", e.Run)
	}

	// A on a conversation asks for the account, then runs agents switch.
	m, c = modelWithRunner(t, f, view.ScreenTasks)
	press(t, m, c, key(term.KeyTab))
	if e := m.Key(typed("a")[0]); e.Run != nil {
		t.Fatalf("a ran at once: %+v", e.Run)
	}
	if e := m.Key(key(term.KeyEnter)); e.Run != nil {
		t.Fatalf("switch ran without an account: %+v", e.Run)
	}
	press(t, m, c, typed("work")...)
	e = m.Key(key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"agent", "switch", "01C1", "--account=work"}) || e.Run.Mode != view.ModeRun {
		t.Fatalf("switch form: %+v", e.Run)
	}

	// No screen offers apply --prune, --force or sudo.
	for _, id := range view.Screens {
		s, err := view.Load(context.Background(), f, id, view.Params{Fetch: true})
		if err != nil {
			t.Fatal(err)
		}
		acts := append([]view.Action(nil), s.Actions...)
		for _, r := range s.Rows {
			acts = append(acts, r.Actions...)
		}
		for _, p := range s.Panels {
			for _, r := range p.Rows {
				acts = append(acts, r.Actions...)
			}
		}
		for _, a := range acts {
			for _, arg := range a.Argv {
				if arg == "--prune" || arg == "--force" || arg == "sudo" {
					t.Errorf("%s offers %q", id, a.Argv)
				}
			}
		}
	}
}

func TestRunShowsCommandOutputWord(t *testing.T) {
	f := dataFake()
	h := startFake(t, f, tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api", "web")
	before := f.Calls("Workspace")
	h.t.act("plan api", false)
	waitCalls(t, h.rec, "the plan job", func(c []string) bool { return slices.Contains(c, "start sync api --plan") })
	h.t.waitFrame(t, "the running footer", "$ cairn sync api --plan", view.Running("cairn sync api --plan"))
	h.r.events <- vrun.JobEvent{Job: 1, Line: "+ respawn-pane  api/editor/server"}
	h.r.events <- vrun.JobEvent{Job: 1, Done: true, Code: 0}
	s := h.t.waitFrame(t, "the exit word", "+ respawn-pane  api/editor/server", "exit 0: done")
	if strings.Contains(s, "running:") {
		t.Fatalf("footer still running:\n%s", s)
	}
	// The screen reloads once the job ended.
	deadline := time.Now().Add(5 * time.Second)
	for f.Calls("Workspace") == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if f.Calls("Workspace") == before {
		t.Fatal("the screen did not reload after the job")
	}
	// A job's event for another job is not ours.
	h.r.events <- vrun.JobEvent{Job: 7, Line: "stray"}
	h.t.press("qq")
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestBusyRefusesSecondAction(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.act("plan api", false)
	h.t.waitFrame(t, "the running footer", view.Running("cairn sync api --plan"))
	h.t.act("apply api", false)
	h.t.waitFrame(t, "the busy footer", view.Busy("cairn sync api --plan"))
	h.t.press("e") // a handoff is refused too
	h.t.waitFrame(t, "the busy footer", view.Busy("cairn sync api --plan"))
	h.running(t)
	if n := len(h.rec.list()); n != 1 {
		t.Fatalf("calls %q, want the one start", h.rec.list())
	}
	h.r.events <- vrun.JobEvent{Job: 1, Done: true, Code: 3}
	h.t.waitFrame(t, "the exit word", "exit 3: differences found")
	h.t.act("apply api", true)
	waitCalls(t, h.rec, "the second job", func(c []string) bool { return slices.Contains(c, "start sync api") })
}

func TestCtrlCCancelsJobElseQuits(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.act("run cairn sync", true)
	h.t.waitFrame(t, "the running footer", view.Running("cairn sync"))
	h.t.pressKey(term.KeyCtrlC)
	waitCalls(t, h.rec, "the cancel", func(c []string) bool { return slices.Contains(c, "cancel") })
	h.running(t)
	h.r.events <- vrun.JobEvent{Job: 1, Done: true, Code: 130}
	h.t.waitFrame(t, "the exit word", "exit 130: interrupted")
	h.t.pressKey(term.KeyCtrlC)
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	if n := h.rec.count("cancel"); n != 1 {
		t.Fatalf("cancelled %d times", n)
	}
}

func TestQuitWithRunningJobAsks(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.act("apply api", true)
	h.t.waitFrame(t, "the running footer", view.Running("cairn sync api"))
	h.t.press("qq")
	ask := "A job is running: cairn sync api. Stop it and quit? [y/N]"
	if ask != view.QuitAsk("cairn sync api") {
		t.Fatalf("QuitAsk %q", view.QuitAsk("cairn sync api"))
	}
	h.t.waitFrame(t, "the question", ask)
	h.t.press("n") // no: the job goes on
	h.t.waitFrame(t, "the running footer", view.Running("cairn sync api"))
	h.running(t)
	if h.rec.count("cancel") != 0 {
		t.Fatal("n cancelled the job")
	}
	h.t.press("q")
	h.t.waitFrame(t, "the question", ask)
	h.t.press("y")
	waitCalls(t, h.rec, "the cancel", func(c []string) bool { return slices.Contains(c, "cancel") })
	h.running(t) // it waits for the job to stop
	h.r.events <- vrun.JobEvent{Job: 1, Done: true, Code: 130}
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestHandoffSuspendsAndResumes(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.press("e")
	waitCalls(t, h.rec, "the handoff", func(c []string) bool { return slices.Contains(c, "handoff project edit api") })
	h.r.code = 0
	h.r.relOnce.Do(func() { close(h.r.release) })
	waitCalls(t, h.rec, "the key wait", func(c []string) bool { return slices.Contains(c, "readkey") })
	if slices.Contains(h.rec.list(), "resume") {
		t.Fatal("resumed before the key")
	}
	h.t.keys <- struct{}{}
	h.t.waitFrame(t, "the frame back with the exit word", "$ cairn project edit api", "exit 0: done")
	want := []string{"suspend", "handoff project edit api", "readkey", "resume"}
	if got := h.rec.list(); !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
	b, err := os.ReadFile(h.t.tty.Name())
	if err != nil {
		t.Fatal(err)
	}
	// The child starts on a cleared screen (an earlier handoff's output
	// is gone), the prompt after its output.
	if want := "\x1b[H\x1b[2J\r\n" + view.PressAnyKey + " "; string(b) != want {
		t.Fatalf("tty got %q, want %q", b, want)
	}
	h.t.press("qq")
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestPopupClosedDuringHandoffRestores(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.press("e")
	waitCalls(t, h.rec, "the handoff", func(c []string) bool { return slices.Contains(c, "handoff project edit api") })
	h.t.events <- term.Event{Signal: syscall.SIGHUP}
	h.r.relOnce.Do(func() { close(h.r.release) }) // the child saw the hangup too
	err := h.wait(t)
	var se *tui.SignalError
	if !errors.As(err, &se) || se.Signal != syscall.SIGHUP {
		t.Fatalf("Run: %v, want a SIGHUP SignalError", err)
	}
	if n := h.rec.count("restore"); n != 1 {
		t.Fatalf("restored %d times (%q)", n, h.rec.list())
	}
	if h.rec.count("resume") != 0 {
		t.Fatalf("resumed a terminal that is gone: %q", h.rec.list())
	}
}

func TestExecOpenRestoresThenExecs(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.pressKey(term.KeyEnter)
	waitCalls(t, h.rec, "the exec", func(c []string) bool { return slices.Contains(c, "exec open api") })
	// The fake exec fails: the terminal is opened again and the log says why.
	h.t.waitFrame(t, "the exec error", "$ cairn open api", "exec: no such file")
	want := []string{"suspend", "exec open api", "resume"}
	if got := h.rec.list(); !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
	h.t.press("qq")
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestTaskNewFormArgv(t *testing.T) {
	f := dataFake()
	m, c := modelWithRunner(t, f, view.ScreenTasks)
	var e tui.Effect
	for _, k := range palette("new task", false) {
		e = m.Key(k)
	}
	if e.Run != nil || !e.Choices {
		t.Fatalf("new task: %+v, want the form asking for its choices", e)
	}
	projects, err := tui.NewTaskProjects(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(projects, []string{"api", "web"}) {
		t.Fatalf("projects %q", projects)
	}
	m.SetProjects(projects, nil)
	contains(t, frame(m, 120, 40), view.FormNewTask, view.FieldTitle, view.FieldProject, view.FieldTool, view.FieldCheckout)

	// Enter without a title is refused.
	if e := m.Key(key(term.KeyEnter)); e.Run != nil {
		t.Fatalf("empty title ran: %+v", e.Run)
	}
	contains(t, frame(m, 120, 40), view.TitleEmpty)

	// 201 runes are refused; 200 are taken.
	m.Key(term.Key{Code: term.KeyPaste, Paste: strings.Repeat("é", view.MaxTitle+1)})
	contains(t, frame(m, 120, 40), view.TitleTooLong())
	m.Key(term.Key{Code: term.KeyPaste, Paste: strings.Repeat("é", view.MaxTitle)})
	m.Key(typed("x")[0])
	contains(t, frame(m, 120, 40), view.TitleTooLong())
	for range view.MaxTitle {
		m.Key(key(term.KeyBackspace))
	}

	// A title starting with "-" lands after "--"; escapes are dropped.
	m.Key(term.Key{Code: term.KeyPaste, Paste: "-rf \x1b[31mnow"})
	press(t, m, c, typed(" please")...)
	press(t, m, c, key(term.KeyTab), key(term.KeyRight), key(term.KeyTab), key(term.KeyRight), key(term.KeyTab), key(term.KeyRight))
	contains(t, frame(m, 120, 40), `cairn task new --project web --tool codex --here -- "-rf now please"`)
	e = m.Key(key(term.KeyEnter))
	want := []string{"task", "new", "--project", "web", "--tool", "codex", "--here", "--", "-rf now please"}
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), want) || e.Run.Mode != view.ModeHandoff {
		t.Fatalf("form ran %+v, want %q as handoff", e.Run, want)
	}

	// Esc leaves the form without running anything.
	press(t, m, c, palette("new task", false)...)
	m.SetProjects(projects, nil)
	if e := m.Key(key(term.KeyEsc)); e.Run != nil {
		t.Fatal("Esc ran the form")
	}
	lacks(t, frame(m, 120, 40), view.FieldCheckout)

	// No active project: the form says how to add one.
	press(t, m, c, palette("new task", false)...)
	m.SetProjects(nil, nil)
	m.Key(term.Key{Code: term.KeyPaste, Paste: "x"})
	if e := m.Key(key(term.KeyEnter)); e.Run != nil {
		t.Fatal("ran without a project")
	}
	contains(t, frame(m, 120, 40), view.NoActiveProject)
}

func TestTaskNewFormInLoop(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenTasks})
	h.t.waitFrame(t, "the Tasks screen", "Fix login")
	h.t.act("new task", false)
	h.t.waitFrame(t, "the form", view.FieldCheckout)
	deadline := time.Now().Add(10 * time.Second)
	for strings.Contains(h.t.text(), view.FormLoading) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	h.t.events <- term.Event{Keys: []term.Key{{Code: term.KeyPaste, Paste: "Fix the cache"}}}
	h.t.pressKey(term.KeyEnter)
	waitCalls(t, h.rec, "the handoff", func(c []string) bool {
		return slices.Contains(c, "handoff task new --project api --tool claude --worktree -- Fix the cache")
	})
	close(h.r.release)
	h.t.keys <- struct{}{}
	h.t.waitFrame(t, "the exit word", "exit 0: done")
}

func TestDisabledActionShowsReason(t *testing.T) {
	rec := &recorder{}
	r := newFakeRunner(rec)
	c := &clock{t: t0}
	m := tui.New(dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces, Now: c.now, Runner: r})
	run(t, m, c, m.Init())
	press(t, m, c, typed("j")...) // web: nothing to apply
	n := len(m.LogLines())
	var e tui.Effect
	for _, k := range palette("apply web", false) {
		e = m.Key(k)
	}
	if e.Run != nil {
		t.Fatalf("a disabled action runs: %+v", e.Run)
	}
	contains(t, frame(m, 120, 40), view.PlanEmpty)
	ls := m.LogLines()
	if len(ls) != n+1 || ls[n] != view.PlanEmpty || len(rec.list()) != 0 {
		t.Fatalf("disabled action: log %q (want its reason), ran %q", ls, rec.list())
	}
}

func TestUndoWithRegrantIsHandoff(t *testing.T) {
	f := dataFake()
	f.Regrant = map[string][]string{"000003": {"mcp.srv"}}
	h := startFake(t, f, tui.Options{Modules: modules.All(), Start: view.ScreenHistory})
	h.t.waitFrame(t, "the History screen", "config untrust mcp.srv")
	h.t.act("undo", false)
	waitCalls(t, h.rec, "the handoff", func(c []string) bool { return slices.Contains(c, "handoff undo 000003") })
	if c := h.rec.list(); c[0] != "suspend" || slices.ContainsFunc(c, func(s string) bool { return strings.HasPrefix(s, "start") }) {
		t.Fatalf("calls %q", c)
	}
	close(h.r.release)
	h.t.keys <- struct{}{}
	h.t.waitFrame(t, "the exit word", "exit 0: done")
}

func TestShowOnlyWithoutRunner(t *testing.T) {
	m, _ := open(t, dataFake(), view.ScreenWorkspaces, true)
	if e := m.Key(key(term.KeyEnter)); e.Run != nil {
		t.Fatal("no runner: an action ran")
	}
	contains(t, frame(m, 120, 40), "show: cairn open api")
}

func TestCtrlZStops(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.pressKey(term.KeyCtrlZ)
	waitCalls(t, h.rec, "the stop", func(c []string) bool { return slices.Contains(c, "stop") })
	h.running(t)
}

// The loop's context ending during a handoff stops the key read and waits
// for it before the terminal is given back.
func TestHandoffContextEndWaitsForKeyRead(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.press("e")
	waitCalls(t, h.rec, "the handoff", func(c []string) bool { return slices.Contains(c, "handoff project edit api") })
	close(h.r.release)
	waitCalls(t, h.rec, "the key wait", func(c []string) bool { return slices.Contains(c, "readkey") })
	h.cancel()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	want := []string{"suspend", "handoff project edit api", "readkey", "keyread done", "restore"}
	if got := h.rec.list(); !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
}

// SIGTERM while the child still runs ends the loop (the child goes on);
// no key is waited for.
func TestHandoffSIGTERMWithChildRunning(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.press("e")
	waitCalls(t, h.rec, "the handoff", func(c []string) bool { return slices.Contains(c, "handoff project edit api") })
	h.t.events <- term.Event{Signal: syscall.SIGTERM}
	err := h.wait(t)
	var se *tui.SignalError
	if !errors.As(err, &se) || se.Signal != syscall.SIGTERM {
		t.Fatalf("Run: %v, want a SIGTERM SignalError", err)
	}
	// The child got the same signal, then SIGKILL since it went on; the
	// terminal is given back after it ended, and no key is read.
	want := []string{"suspend", "handoff project edit api", "signal terminated", "signal killed", "restore"}
	if got := h.rec.list(); !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
}

// A child that ends on the forwarded signal is not killed.
func TestHandoffSIGTERMChildEnds(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.press("e")
	waitCalls(t, h.rec, "the handoff", func(c []string) bool { return slices.Contains(c, "handoff project edit api") })
	h.t.events <- term.Event{Signal: syscall.SIGTERM}
	waitCalls(t, h.rec, "the forwarded signal", func(c []string) bool { return slices.Contains(c, "signal terminated") })
	close(h.r.release)
	if err := h.wait(t); err == nil {
		t.Fatal("Run ended without the signal")
	}
	want := []string{"suspend", "handoff project edit api", "signal terminated", "restore"}
	if got := h.rec.list(); !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
}

// A terminal that goes away while "Press any key" shows ends the loop at
// once: nothing is left to wait for.
func TestHangupAtKeyPromptLeavesAtOnce(t *testing.T) {
	h := startFake(t, dataFake(), tui.Options{Modules: modules.All(), Start: view.ScreenWorkspaces})
	h.t.waitFrame(t, "the first frame", "api")
	h.t.press("e")
	waitCalls(t, h.rec, "the handoff", func(c []string) bool { return slices.Contains(c, "handoff project edit api") })
	close(h.r.release)
	waitCalls(t, h.rec, "the key wait", func(c []string) bool { return slices.Contains(c, "readkey") })
	start := time.Now()
	close(h.t.hangup)
	err := h.wait(t)
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("left after %s", d)
	}
	var se *tui.SignalError
	if !errors.As(err, &se) || se.Signal != syscall.SIGHUP {
		t.Fatalf("Run: %v, want a SIGHUP SignalError", err)
	}
	if h.rec.count("restore") != 1 || h.rec.count("resume") != 0 {
		t.Fatalf("calls %q", h.rec.list())
	}
}
