package tui_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/tmux"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/ui/tui"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/viewtest"
	"github.com/mrqwer/cairn/internal/workspace"
)

// selected is the frame line with the selection bar.
func selected(t *testing.T, b *term.Buffer) string {
	t.Helper()
	for _, l := range lines(b) {
		if strings.HasPrefix(l, "▌") {
			return l
		}
	}
	t.Fatalf("no selected line:\n%s", b.Text())
	return ""
}

func contains(t *testing.T, b *term.Buffer, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(b.Text(), w) {
			t.Errorf("frame lacks %q:\n%s", w, b.Text())
		}
	}
}

func lacks(t *testing.T, b *term.Buffer, words ...string) {
	t.Helper()
	for _, w := range words {
		if strings.Contains(b.Text(), w) {
			t.Errorf("frame has %q:\n%s", w, b.Text())
		}
	}
}

// navCurrent is the reversed nav entry of the frame's first row.
func navCurrent(b *term.Buffer) string {
	text, style := []rune(lines(b)[0]), []rune(strings.Split(b.StyleLayer(), "\n")[0])
	var out []rune
	for i, r := range text {
		if i < len(style) && style[i] == 'r' {
			out = append(out, r)
		}
	}
	return strings.TrimSpace(string(out))
}

func manyProjects(n int) *viewtest.Fake {
	f := dataFake()
	f.WS.Ops, f.WS.Unmanaged = nil, nil
	f.WS.WS = &view.Workspace{}
	f.WS.Snap = tmux.Snapshot{}
	for i := range n {
		id := "p" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		f.WS.WS.Projects = append(f.WS.WS.Projects, project(id))
		f.WS.Snap.Sessions = append(f.WS.Snap.Sessions, session(id))
	}
	return f
}

func TestKeyNavigation(t *testing.T) {
	m, c := open(t, dataFake(), view.ScreenWorkspaces, true)
	b := frame(m, 120, 40)
	if !strings.Contains(selected(t, b), "api") || navCurrent(b) != "1 Workspaces" {
		t.Fatalf("start:\n%s", b.Text())
	}
	for _, step := range []struct {
		keys []term.Key
		want string
	}{
		{typed("j"), "web"},
		{typed("k"), "api"},
		{[]term.Key{key(term.KeyDown)}, "web"},
		{[]term.Key{key(term.KeyUp)}, "api"},
		{typed("G"), "scratch"},
		{typed("g"), "api"},
		{[]term.Key{key(term.KeyEnd)}, "scratch"},
		{[]term.Key{key(term.KeyHome)}, "api"},
	} {
		press(t, m, c, step.keys...)
		if l := selected(t, frame(m, 120, 40)); !strings.Contains(l, step.want) {
			t.Fatalf("after %v: selected %q, want %q", step.keys, l, step.want)
		}
	}
	for _, step := range []struct {
		keys []term.Key
		nav  string
	}{
		{typed("2"), "2 Tasks"},
		{[]term.Key{key(term.KeyTab)}, "3 Knowledge"},
		{[]term.Key{key(term.KeyBacktab)}, "2 Tasks"},
		{[]term.Key{key(term.KeyBacktab), key(term.KeyBacktab)}, "8 Settings"},
		{[]term.Key{key(term.KeyTab)}, "1 Workspaces"},
		{typed("8"), "8 Settings"},
		{typed("1"), "1 Workspaces"},
	} {
		press(t, m, c, step.keys...)
		if got := navCurrent(frame(m, 120, 40)); got != step.nav {
			t.Fatalf("after %v: nav %q want %q", step.keys, got, step.nav)
		}
	}

	// Tabs, detail and back.
	press(t, m, c, typed("2")...)
	press(t, m, c, typed("]")...)
	contains(t, frame(m, 120, 40), "NAME", "TOOL", "permission checks off")
	press(t, m, c, typed("[")...)
	b = frame(m, 120, 40)
	contains(t, b, "Fix login")
	lacks(t, b, "TOOL")
	e := m.Key(key(term.KeyEnter))
	if len(e.Loads) != 1 || e.Loads[0].Screen != view.ScreenTasks || e.Loads[0].Params.ID != "01T1" {
		t.Fatalf("enter loads %+v", e.Loads)
	}
	run(t, m, c, e)
	contains(t, frame(m, 120, 40), "Changed files", "internal/auth/login.go", "Found it")
	b = frame(m, 80, 24) // stacked: the detail replaces the list
	contains(t, b, "Changed files")
	lacks(t, b, "Docs pass")
	press(t, m, c, key(term.KeyEsc))
	b = frame(m, 80, 24)
	contains(t, b, "Docs pass")
	lacks(t, b, "Changed files")
	press(t, m, c, key(term.KeyEnter))
	press(t, m, c, typed("h")...)
	lacks(t, frame(m, 80, 24), "Changed files")

	// L hides and shows the command log.
	contains(t, frame(m, 120, 40), "Command log")
	press(t, m, c, typed("L")...)
	lacks(t, frame(m, 120, 40), "Command log")
	press(t, m, c, typed("L")...)
	contains(t, frame(m, 120, 40), "Command log")

	if e := m.Key(typed("q")[0]); !e.Quit {
		t.Fatal("q does not quit")
	}
	if e := m.Key(key(term.KeyCtrlC)); !e.Quit {
		t.Fatal("Ctrl-C does not quit")
	}
}

func TestPageKeys(t *testing.T) {
	m, c := open(t, manyProjects(60), view.ScreenWorkspaces, true)
	frame(m, 120, 40)
	press(t, m, c, key(term.KeyPgDn))
	l := selected(t, frame(m, 120, 40))
	if strings.Contains(l, "paa") {
		t.Fatalf("PgDn did not move: %q", l)
	}
	press(t, m, c, key(term.KeyPgUp))
	if l := selected(t, frame(m, 120, 40)); !strings.Contains(l, "paa") {
		t.Fatalf("PgUp: %q", l)
	}
	press(t, m, c, typed("G")...)
	b := frame(m, 120, 40)
	if l := selected(t, b); !strings.Contains(l, "pch") { // the 60th
		t.Fatalf("G: %q\n%s", l, b.Text())
	}
	lacks(t, b, "paa ")
}

func TestFilterNarrowsRows(t *testing.T) {
	f := dataFake()
	f.WS.WS.Projects = append(f.WS.WS.Projects, project("demo"))
	m, c := open(t, f, view.ScreenWorkspaces, true)
	press(t, m, c, typed("/dem")...)
	contains(t, frame(m, 120, 40), "/dem")
	press(t, m, c, key(term.KeyEnter))
	b := frame(m, 120, 40)
	contains(t, b, "demo")
	lacks(t, b, "/src/api", "/src/web")

	// Esc clears the filter.
	press(t, m, c, key(term.KeyEsc))
	contains(t, frame(m, 120, 40), "/src/api", "demo")

	// A paste with escapes filters by its safe text.
	press(t, m, c, typed("/")...)
	press(t, m, c, term.Key{Code: term.KeyPaste, Paste: "\x1b[31md\x1b]52;c;eA==\x07em\x1b[0m"}, key(term.KeyEnter))
	b = frame(m, 120, 40)
	contains(t, b, "demo")
	lacks(t, b, "/src/api", "52;")

	// Esc in the input line cancels it and keeps the filter that was set.
	press(t, m, c, typed("/xyz")...)
	press(t, m, c, key(term.KeyEsc))
	b = frame(m, 120, 40)
	contains(t, b, "demo")
	lacks(t, b, "/xyz")

	// On Knowledge / runs knowledge find.
	k, kc := open(t, dataFake(), view.ScreenKnowledge, true)
	k.Key(typed("/")[0])
	for _, kk := range typed("pool") {
		k.Key(kk)
	}
	e := k.Key(key(term.KeyEnter))
	if len(e.Loads) != 1 || e.Loads[0].Params.Query != "pool" {
		t.Fatalf("knowledge / loads %+v", e.Loads)
	}
	run(t, k, kc, e)
}

func TestKnowledgeSlashRunsFind(t *testing.T) {
	f := dataFake()
	f.Found.Hits = []knowledge.Hit{{Summary: note("web/deploy.md", "Deploy steps", "runbook", "web")}}
	m, c := open(t, f, view.ScreenKnowledge, true)
	press(t, m, c, typed("/deploy")...)
	press(t, m, c, key(term.KeyEnter))
	if f.Calls("FindNotes") != 1 {
		t.Fatalf("find calls %d", f.Calls("FindNotes"))
	}
	b := frame(m, 120, 40)
	contains(t, b, "Deploy steps")
	lacks(t, b, "Retry budget")
}

func TestHelpListsKeysAndCommands(t *testing.T) {
	m, c := open(t, dataFake(), view.ScreenWorkspaces, true)
	press(t, m, c, typed("?")...)
	b := frame(m, 120, 40)
	for _, k := range view.GlobalKeys {
		contains(t, b, k.Key, k.Label)
	}
	contains(t, b, "cairn up", "cairn plan api", "cairn apply api", "cairn open api", "cairn project edit api", "cairn status")
	press(t, m, c, key(term.KeyEsc))
	lacks(t, frame(m, 120, 40), view.HelpTitle+" ")

	k, kc := open(t, dataFake(), view.ScreenKnowledge, true)
	press(t, k, kc, typed("?")...)
	contains(t, frame(k, 120, 40), "cairn knowledge find <words> --json", "cairn knowledge confirm api/pool.md")
}

func TestTooSmallMessage(t *testing.T) {
	m, _ := open(t, dataFake(), view.ScreenWorkspaces, true)
	for _, sz := range []size{{79, 24}, {80, 23}, {40, 10}, {20, 3}} {
		b := frame(m, sz.w, sz.h)
		text := strings.Join(strings.Fields(b.Text()), " ")
		want := view.TooSmall
		if ui.Width(want) > sz.w {
			want = strings.TrimSuffix(ui.Truncate(want, sz.w), "…")
		}
		if !strings.Contains(text, strings.TrimSpace(want)) || strings.Contains(text, "Workspaces") {
			t.Errorf("%dx%d:\n%s", sz.w, sz.h, b.Text())
		}
	}
	contains(t, frame(m, 80, 24), "Workspaces")
	frame(m, 0, 0) // no panic on an empty buffer
}

func TestResizeBelowMinimumMidDialog(t *testing.T) {
	m, c := open(t, dataFake(), view.ScreenWorkspaces, true)
	press(t, m, c, typed("/we")...)
	contains(t, frame(m, 120, 40), "/we")
	b := frame(m, 60, 20)
	if strings.TrimSpace(strings.Join(strings.Fields(b.Text()), " ")) != view.TooSmall {
		t.Fatalf("small frame:\n%s", b.Text())
	}
	b = frame(m, 120, 40)
	contains(t, b, "/we", "Workspaces")
	press(t, m, c, typed("b")...)
	press(t, m, c, key(term.KeyEnter))
	b = frame(m, 120, 40)
	contains(t, b, "web")
	lacks(t, b, "/src/api")
}

func TestFrameWideNames(t *testing.T) {
	names := []string{"日本語プロジェクト", "👨‍👩‍👧 team", "cafe\u0301"}
	f := dataFake()
	f.WS.Ops, f.WS.Unmanaged = nil, nil
	f.WS.WS = &view.Workspace{}
	f.WS.Snap = tmux.Snapshot{}
	for i, n := range names {
		p := project("p"+string(rune('1'+i)), workspace.Window{Key: "main", Panes: []workspace.Pane{{Title: n}}})
		p.Session = "s" + string(rune('1'+i)) + "x"
		p.Root = "/src/" + n
		f.WS.WS.Projects = append(f.WS.WS.Projects, p)
	}
	f.TasksData.Tasks[0].Title = names[0] + " " + names[1]
	f.NoteList[1].Title = names[2] + " " + names[0]
	for _, sz := range []size{{80, 24}, {120, 40}, {200, 50}} {
		for _, id := range []view.ScreenID{view.ScreenWorkspaces, view.ScreenTasks, view.ScreenKnowledge} {
			m, c := open(t, f, id, true)
			press(t, m, c, key(term.KeyEnter))
			for _, b := range []*term.Buffer{frame(m, sz.w, sz.h)} {
				for i, l := range lines(b) {
					if w := ui.Width(l); w != sz.w {
						t.Errorf("%s %dx%d line %d has width %d: %q", id, sz.w, sz.h, i, w, l)
					}
				}
			}
			press(t, m, c, key(term.KeyEsc))
			b := frame(m, sz.w, sz.h)
			for i, l := range lines(b) {
				if w := ui.Width(l); w != sz.w {
					t.Errorf("%s %dx%d line %d has width %d: %q", id, sz.w, sz.h, i, w, l)
				}
			}
			if id != view.ScreenWorkspaces {
				continue
			}
			col := -1
			for _, l := range lines(b) {
				for _, s := range []string{"s1x", "s2x", "s3x"} {
					if i := strings.Index(l, s); i >= 0 {
						at := ui.Width(l[:i])
						if col >= 0 && at != col {
							t.Errorf("%dx%d: session column at %d, want %d:\n%s", sz.w, sz.h, at, col, b.Text())
						}
						col = at
					}
				}
			}
			if col < 0 {
				t.Errorf("%dx%d: no session column:\n%s", sz.w, sz.h, b.Text())
			}
		}
	}
}

func hostile(s string) string {
	return s + "\x1b[31mred\x1b[0m\x1b]52;c;aGVsbG8=\x07\u009b2J\u202eevil\u2066\x00nul\x7f"
}

func badRune(r rune) bool {
	return r < 0x20 || (r >= 0x7f && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) ||
		r == 0x200e || r == 0x200f
}

func TestFrameStripsHostileText(t *testing.T) {
	f := dataFake()
	f.WS.WS.Projects[0].Root = hostile("/src/api")
	f.TasksData.Tasks[0].Title = hostile("Fix login")
	f.NoteList[1].Title = hostile("Deploy")
	check := func(name string, b *term.Buffer) {
		t.Helper()
		for i, c := range b.Cells {
			if badRune(c.Rune) || strings.ContainsFunc(c.Comb, badRune) {
				t.Errorf("%s: cell %d holds %U", name, i, c.Rune)
			}
		}
		if strings.Contains(b.Text(), "52;") || strings.Contains(b.Text(), "[31m") {
			t.Errorf("%s: escape text left:\n%s", name, b.Text())
		}
	}
	for _, id := range []view.ScreenID{view.ScreenWorkspaces, view.ScreenTasks, view.ScreenKnowledge} {
		m, c := open(t, f, id, true)
		check(string(id), frame(m, 120, 40))
		press(t, m, c, key(term.KeyEnter))
		check(string(id)+" detail", frame(m, 120, 40))
	}

	// The model cleans what it is handed even when a screen did not.
	c := &clock{t: t0}
	m := newModel(f, c, view.ScreenSettings, true)
	req := m.Init().Loads[0]
	s := view.Screen{ID: view.ScreenSettings, Title: hostile("T"), Subtitle: hostile("S"), Columns: []string{hostile("K")},
		Rows:     []view.Row{{ID: "x", Cells: []string{hostile("a"), hostile("b")}, Sub: hostile("sub"), State: view.State{Word: hostile("w")}}},
		Problems: []view.Problem{{Msg: hostile("m"), Fix: hostile("f"), Crit: true}},
		Detail: &view.Detail{Title: hostile("d"), Fields: []view.Field{{Label: hostile("l"), Value: hostile("v")}},
			Sections: []view.Section{{Title: hostile("t"), Code: true, Lines: []string{hostile("\tcode")}}}},
		Empty: hostile("e")}
	m.Loaded(req, s, nil, c.now())
	m.SetNow(view.Now{Parts: []view.NowPart{{Text: hostile("now")}}})
	check("raw screen", frame(m, 120, 40))
}

func TestStaleAsOf(t *testing.T) {
	f := dataFake()
	m, c := open(t, f, view.ScreenWorkspaces, true)
	lacks(t, frame(m, 120, 40), "as of")
	c.add(10 * time.Second)
	f.At = c.now()
	f.WSErr = errDenied
	press(t, m, c, typed("r")...)
	b := frame(m, 120, 40)
	contains(t, b, "as of 12:04:31", "/src/api", "permission denied")

	// A refresh that works again clears it.
	f.WSErr = nil
	press(t, m, c, typed("r")...)
	lacks(t, frame(m, 120, 40), "as of", "permission denied")

	// A load that ended with a Go error keeps the data as well.
	req := m.Refresh(view.ScreenWorkspaces).Loads
	if len(req) != 1 {
		t.Fatalf("refresh loads %+v", req)
	}
	m.Loaded(req[0], view.Screen{}, context.DeadlineExceeded, c.now())
	contains(t, frame(m, 120, 40), "as of 12:04:41", "/src/api")
}

func TestLoadingAfter150ms(t *testing.T) {
	c := &clock{t: t0}
	m := newModel(dataFake(), c, view.ScreenDoctor, true)
	e := m.Init()
	if len(e.Loads) != 1 || e.Loads[0].Screen != view.ScreenDoctor || !e.Loads[0].Params.Fetch {
		t.Fatalf("init loads %+v", e.Loads)
	}
	c.add(149 * time.Millisecond)
	lacks(t, frame(m, 120, 40), "Loading")
	c.add(time.Millisecond)
	contains(t, frame(m, 120, 40), "Loading Doctor…")
	run(t, m, c, e)
	b := frame(m, 120, 40)
	lacks(t, b, "Loading")
	contains(t, b, "needs attention")
}

// TestSlowLoadKeepsKeysResponsive: loads run beside the model as the event
// loop runs them; a blocked Doctor never holds up a key.
func TestSlowLoadKeepsKeysResponsive(t *testing.T) {
	f := dataFake()
	block := make(chan struct{})
	f.Block = map[string]chan struct{}{"Doctor": block}
	c := &clock{t: t0}
	m := newModel(f, c, view.ScreenWorkspaces, true)
	ctx, cancel := context.WithCancel(context.Background())
	type result struct {
		req tui.LoadReq
		s   view.Screen
		err error
	}
	results := make(chan result, 16)
	var wg sync.WaitGroup
	start := func(e tui.Effect) {
		for _, req := range e.Loads {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s, err := m.Fetch(ctx, req, nil)
				results <- result{req, s, err}
			}()
		}
	}
	defer func() {
		close(block)
		cancel()
		wg.Wait()
	}()
	// drain applies results until the screen loaded or the wait ends.
	drain := func(id view.ScreenID) {
		deadline := time.After(5 * time.Second)
		for {
			select {
			case r := <-results:
				m.Loaded(r.req, r.s, r.err, c.now())
				if r.req.Screen == id {
					return
				}
			case <-deadline:
				t.Fatalf("%s never loaded", id)
			}
		}
	}
	answered := func(k term.Key) tui.Effect {
		done := make(chan tui.Effect, 1)
		go func() { done <- m.Key(k) }()
		select {
		case e := <-done:
			return e
		case <-time.After(2 * time.Second):
			t.Fatalf("key %+v not answered", k)
		}
		return tui.Effect{}
	}
	start(m.Init())
	drain(view.ScreenWorkspaces)
	start(answered(typed("7")[0]))
	// The Doctor load is running (blocked in the source) before the keys
	// that follow: with one CPU its goroutine may otherwise not have
	// started by the final count.
	for wait := time.After(5 * time.Second); f.Calls("Doctor") == 0; {
		select {
		case <-wait:
			t.Fatal("doctor load never started")
		case <-time.After(time.Millisecond):
		}
	}
	c.add(200 * time.Millisecond)
	contains(t, frame(m, 120, 40), "Loading Doctor…")
	answered(typed("j")[0])
	start(answered(typed("2")[0]))
	drain(view.ScreenTasks)
	contains(t, frame(m, 120, 40), "Fix login")
	if e := answered(typed("q")[0]); !e.Quit {
		t.Fatal("q not answered with quit")
	}
	if f.Calls("Doctor") != 1 {
		t.Fatalf("doctor calls %d", f.Calls("Doctor"))
	}
}

func TestActionsShowOnlyInU1(t *testing.T) {
	f := dataFake()
	m, c := open(t, f, view.ScreenWorkspaces, true)
	before := f.Calls("Workspace")
	for _, k := range []struct{ key, cmd string }{{"a", "cairn apply api"}, {"p", "cairn plan api"}, {"u", "cairn up"},
		{"o", "cairn open api"}, {"e", "cairn project edit api"}} {
		e := m.Key(typed(k.key)[0])
		if e.Run != nil || e.Quit || len(e.Loads) != 0 {
			t.Fatalf("%s: effect %+v", k.key, e)
		}
		b := frame(m, 120, 40)
		if last := lines(b)[39]; !strings.Contains(last, "show: "+k.cmd) {
			t.Fatalf("%s: footer %q", k.key, last)
		}
		ls := m.LogLines()
		if len(ls) == 0 || ls[len(ls)-1] != "show: "+k.cmd {
			t.Fatalf("%s: log %q", k.key, ls)
		}
		contains(t, b, "show: "+k.cmd)
	}
	// A disabled action says why, in the footer and the log.
	press(t, m, c, typed("j")...)
	n := len(m.LogLines())
	m.Key(typed("a")[0])
	contains(t, frame(m, 120, 40), "Nothing to do. tmux matches the config.")
	if ls := m.LogLines(); len(ls) != n+1 || ls[n] != view.PlanEmpty {
		t.Fatalf("disabled action log: %q", ls)
	}
	// Panel rows have their own keys.
	press(t, m, c, typed("G")...)
	m.Key(typed("A")[0])
	contains(t, frame(m, 120, 40), "show: cairn adopt scratch")
	if f.Calls("Workspace") != before {
		t.Fatalf("an action key read the source: %d → %d", before, f.Calls("Workspace"))
	}
	// The footer goes back to the keys on the next key.
	press(t, m, c, typed("g")...)
	if last := lines(frame(m, 120, 40))[39]; strings.Contains(last, "show:") || !strings.Contains(last, "cairn apply api") {
		t.Fatalf("footer %q", last)
	}
}

func TestLogRingBounded(t *testing.T) {
	m, _ := open(t, dataFake(), view.ScreenWorkspaces, true)
	for range 250 {
		m.Key(typed("p")[0])
	}
	if n := len(m.LogLines()); n != 200 {
		t.Fatalf("log lines %d", n)
	}
	b := frame(m, 120, 40)
	if got := strings.Count(b.Text(), "show: cairn plan api"); got != 7 { // six log lines and the footer
		t.Fatalf("log shows %d lines:\n%s", got, b.Text())
	}
}

func TestStartAtOnlyBeforeKeys(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(dataFake(), tui.Options{Now: c.now})
	e := m.Init()
	if len(e.Loads) != 1 || e.Loads[0].Screen != view.ScreenWorkspaces {
		t.Fatalf("init %+v", e.Loads)
	}
	e = m.StartAt(view.ScreenTasks)
	if len(e.Loads) != 1 || e.Loads[0].Screen != view.ScreenTasks {
		t.Fatalf("start at %+v", e.Loads)
	}
	m.Key(typed("j")[0])
	if e := m.StartAt(view.ScreenWorkspaces); len(e.Loads) != 0 {
		t.Fatalf("start after a key %+v", e.Loads)
	}
	if navCurrent(frame(m, 120, 40)) != "2 Tasks" {
		t.Fatal("screen moved under the user")
	}
}

func TestServerNamedInHeader(t *testing.T) {
	m := tui.New(dataFake(), tui.Options{Start: view.ScreenHost, Server: "work", Now: func() time.Time { return t0 }})
	if l := lines(frame(m, 120, 40))[0]; !strings.Contains(l, "· server work") {
		t.Fatalf("nav %q", l)
	}
	m = tui.New(dataFake(), tui.Options{Start: view.ScreenHost, Now: func() time.Time { return t0 }})
	if l := lines(frame(m, 120, 40))[0]; strings.Contains(l, "server") {
		t.Fatalf("nav %q", l)
	}
}

func TestKnowledgeListBeforeStalePills(t *testing.T) {
	f := dataFake()
	block := make(chan struct{})
	f.Block = map[string]chan struct{}{"Staleness": block}
	c := &clock{t: t0}
	m := newModel(f, c, view.ScreenKnowledge, true)
	req := m.Init().Loads[0]
	partial := make(chan view.Screen, 1)
	final := make(chan view.Screen, 1)
	go func() {
		s, _ := m.Fetch(context.Background(), req, func(s view.Screen) { partial <- s })
		final <- s
	}()
	var p view.Screen
	select {
	case p = <-partial:
	case <-time.After(5 * time.Second):
		t.Fatal("no list before staleness")
	}
	if len(p.Rows) != 3 || len(p.Rows[0].Pills) != 0 {
		t.Fatalf("partial rows %+v", p.Rows)
	}
	close(block)
	s := <-final
	if len(s.Rows) != 3 || len(s.Rows[0].Pills) != 1 || s.Rows[0].Pills[0].Label != view.StaleMark {
		t.Fatalf("final rows %+v", s.Rows)
	}
	m.Loaded(req, p, nil, c.now())
	m.Loaded(req, s, nil, c.now())
	contains(t, frame(m, 120, 40), "check")

	// A staleness load that fails falls back to the full load's problem.
	f2 := dataFake()
	f2.StaleErr = errors.New("git not found")
	m2, _ := open(t, f2, view.ScreenKnowledge, true)
	contains(t, frame(m2, 120, 40), "cannot check which notes are stale")
}

type panicSource struct{ *viewtest.Fake }

func (panicSource) Workspace(context.Context) (view.WorkspaceData, error) { panic("boom") }

func TestFetchRecoversPanic(t *testing.T) {
	c := &clock{t: t0}
	m := newModel(panicSource{dataFake()}, c, view.ScreenWorkspaces, true)
	req := m.Init().Loads[0]
	s, err := m.Fetch(context.Background(), req, nil)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("fetch %v", err)
	}
	m.Loaded(req, s, err, c.now())
	contains(t, frame(m, 120, 40), "error", "boom")
}

func TestDoctorEnterJumpsOrShowsFix(t *testing.T) {
	m, c := open(t, dataFake(), view.ScreenDoctor, true)
	press(t, m, c, typed("jjj")...)
	press(t, m, c, key(term.KeyEnter))
	contains(t, frame(m, 120, 40), "show: add ~/go/bin to PATH")
	press(t, m, c, typed("k")...)
	press(t, m, c, key(term.KeyEnter))
	if navCurrent(frame(m, 120, 40)) != "3 Knowledge" {
		t.Fatalf("doctor jump:\n%s", frame(m, 120, 40).Text())
	}
}

func TestRefreshSkipsOnDemandLoads(t *testing.T) {
	m, c := open(t, dataFake(), view.ScreenDoctor, true)
	if e := m.Refresh(view.ScreenDoctor); len(e.Loads) != 0 {
		t.Fatalf("doctor refreshed by a poll: %+v", e.Loads)
	}
	if e := m.Refresh(view.ScreenWorkspaces); len(e.Loads) != 0 {
		t.Fatalf("an unopened screen refreshed: %+v", e.Loads)
	}
	press(t, m, c, typed("1")...)
	if e := m.Refresh(view.ScreenWorkspaces); len(e.Loads) != 1 || e.Loads[0].Params.Fetch {
		t.Fatalf("workspaces refresh %+v", e.Loads)
	}
	// r on Doctor runs the probes again.
	press(t, m, c, typed("7")...)
	e := m.Key(typed("r")[0])
	if len(e.Loads) != 1 || !e.Loads[0].Params.Fetch {
		t.Fatalf("doctor r %+v", e.Loads)
	}
	// On the Usage tab r runs usage; entering the tab does not.
	press(t, m, c, typed("2")...)
	e = m.Key(typed("]")[0])
	e = m.Key(typed("]")[0])
	if len(e.Loads) != 1 || e.Loads[0].Params.Tab != view.TabUsage || e.Loads[0].Params.Fetch {
		t.Fatalf("usage tab %+v", e.Loads)
	}
	if e := m.Key(typed("r")[0]); len(e.Loads) != 1 || !e.Loads[0].Params.Fetch {
		t.Fatalf("usage r %+v", e.Loads)
	}
}

func TestProjectOptionOpensDetail(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(dataFake(), tui.Options{Start: view.ScreenWorkspaces, Project: "api", Now: c.now})
	e := m.Init()
	if len(e.Loads) != 1 || e.Loads[0].Params.ID != "api" {
		t.Fatalf("init %+v", e.Loads)
	}
	run(t, m, c, e)
	contains(t, frame(m, 80, 24), "Window editor", "Plan")
	// ] moves between the project's windows.
	press(t, m, c, typed("]")...)
	contains(t, frame(m, 80, 24), "Window logs")
}

func TestProjectDetailDrawsBoxes(t *testing.T) {
	m, c := open(t, dataFake(), view.ScreenWorkspaces, true)
	press(t, m, c, key(term.KeyEnter))
	for _, sz := range []size{{80, 24}, {120, 40}, {200, 50}} {
		b := frame(m, sz.w, sz.h)
		if sz.h > 24 {
			contains(t, b, "┌", "┬", "┤", "┘", "nvim", "server", "test", "running", "exited 1")
		} else {
			contains(t, b, "┌", "┬", "nvim", "server")
		}
		lacks(t, b, `id = "api"`)
		for i, l := range lines(b) {
			if ui.Width(l) != sz.w {
				t.Errorf("%dx%d line %d width %d", sz.w, sz.h, i, ui.Width(l))
			}
		}
	}
	// t shows the TOML instead, and back; help and the footer name it.
	press(t, m, c, typed("?")...)
	contains(t, frame(m, 120, 40), view.TOMLKey+"  ", view.TOMLShowLabel)
	press(t, m, c, key(term.KeyEsc))
	press(t, m, c, typed("t")...)
	b := frame(m, 120, 40)
	contains(t, b, `id = "api"`, `key = "editor"`)
	lacks(t, b, "┌")
	press(t, m, c, typed("t")...)
	contains(t, frame(m, 120, 40), "┌")
	lacks(t, frame(m, 120, 40), `id = "api"`)
}

func TestProjectBoxesFallBackWhenNarrow(t *testing.T) {
	f := dataFake()
	w := workspace.Window{Key: "wide"}
	for i := range 9 {
		p := workspace.Pane{Title: "pane" + string(rune('a'+i)), Run: []string{"sh"}, Restart: "never"}
		if i > 0 {
			p.Split, p.Size = "h", 50
		}
		w.Panes = append(w.Panes, p)
	}
	f.WS.WS.Projects[0].Windows = []workspace.Window{w}
	m, c := open(t, f, view.ScreenWorkspaces, true)
	press(t, m, c, key(term.KeyEnter))
	b := frame(m, 80, 24)
	lacks(t, b, "┌")
	contains(t, b, "panea  sh  not created · restart never")
}

func TestSplitListKeysMoveSelection(t *testing.T) {
	m, c := open(t, dataFake(), view.ScreenWorkspaces, true)
	press(t, m, c, key(term.KeyEnter))
	frame(m, 120, 40)
	e := m.Key(typed("j")[0])
	if len(e.Loads) != 1 || e.Loads[0].Params.ID != "web" {
		t.Fatalf("j beside the detail: %+v", e.Loads)
	}
	run(t, m, c, e)
	b := frame(m, 120, 40)
	if !strings.Contains(selected(t, b), "web") || !strings.Contains(lines(b)[4], "│ web") {
		t.Fatalf("detail did not follow:\n%s", b.Text())
	}
	// J and K scroll the detail; the selection stays.
	press(t, m, c, typed("k")...)
	frame(m, 120, 24) // a detail longer than its pane
	press(t, m, c, typed("JJJ")...)
	b = frame(m, 120, 24)
	if !strings.Contains(selected(t, b), "api") || strings.Contains(lines(b)[4], "│ api") {
		t.Fatalf("J did not scroll the detail:\n%s", b.Text())
	}
	// Stacked, j scrolls the detail.
	frame(m, 80, 24)
	if e := m.Key(typed("j")[0]); len(e.Loads) != 0 {
		t.Fatalf("stacked j loaded %+v", e.Loads)
	}
}

func TestNowLineLoadingBeforeSet(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(dataFake(), tui.Options{Start: view.ScreenSettings, Color: true, Now: c.now})
	b := frame(m, 120, 40)
	if l := lines(b)[1]; strings.TrimSpace(l) != view.NowLoading {
		t.Fatalf("now %q", l)
	}
	if st := strings.Split(b.StyleLayer(), "\n")[1]; strings.ContainsAny(st, "gyRB") {
		t.Fatalf("now style %q", st)
	}
	m.SetNow(view.Now{})
	contains(t, frame(m, 120, 40), "all quiet")
}

func TestNoColourMeaningIsWords(t *testing.T) {
	m, c := open(t, dataFake(), view.ScreenWorkspaces, false)
	press(t, m, c, typed("j")...)
	if l := lines(frame(m, 120, 40))[39]; !strings.Contains(l, "a Apply "+view.NotAvailable) {
		t.Fatalf("disabled key without a mark: %q", l)
	}
	p, _ := open(t, partialFake(), view.ScreenWorkspaces, false)
	contains(t, frame(p, 120, 40), "● warn  tmux not found")
}

func TestFilterLineShowsCursorEnd(t *testing.T) {
	m, c := open(t, dataFake(), view.ScreenWorkspaces, true)
	long := strings.Repeat("abcdefghij", 15) + "XYZ"
	press(t, m, c, typed("/"+long)...)
	b := frame(m, 80, 24)
	last := lines(b)[23]
	if !strings.Contains(last, "XYZ") || ui.Width(last) != 80 {
		t.Fatalf("filter line %q", last)
	}
	if st := strings.Split(b.StyleLayer(), "\n")[23]; !strings.Contains(st, "r") {
		t.Fatalf("no cursor: %q", st)
	}
}

func TestPanicKeepsStackOffScreen(t *testing.T) {
	c := &clock{t: t0}
	m := newModel(panicSource{dataFake()}, c, view.ScreenWorkspaces, true)
	req := m.Init().Loads[0]
	_, err := m.Fetch(context.Background(), req, nil)
	if err == nil || !strings.Contains(err.Error(), "goroutine") {
		t.Fatalf("no stack in %v", err)
	}
	m.Loaded(req, view.Screen{}, err, c.now())
	b := frame(m, 120, 40)
	contains(t, b, "boom")
	lacks(t, b, "goroutine")
}

// A typed or pasted space stays in the filter: /de m filters on "de m".
func TestFilterKeepsSpaces(t *testing.T) {
	f := dataFake()
	f.WS.WS.Projects = append(f.WS.WS.Projects, project("dem"))
	f.WS.WS.Projects[0].Root = "/src/de m"
	m, c := open(t, f, view.ScreenWorkspaces, false)
	press(t, m, c, typed("/de m")...)
	if last := lines(frame(m, 120, 40))[39]; !strings.Contains(last, "/de m") {
		t.Fatalf("filter line %q", last)
	}
	press(t, m, c, key(term.KeyEnter))
	b := frame(m, 120, 40)
	contains(t, b, "api")
	lacks(t, b, "dem ")
	press(t, m, c, typed("/")...)
	press(t, m, c, key(term.KeyEsc))
	m.Key(typed("/")[0])
	m.Key(term.Key{Code: term.KeyPaste, Paste: " x "})
	if last := lines(frame(m, 120, 40))[39]; !strings.Contains(last, "/de m x ") {
		t.Fatalf("pasted filter line %q", last)
	}
}
