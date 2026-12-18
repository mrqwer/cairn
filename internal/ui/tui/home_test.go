package tui_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/ui/tui"
	"github.com/mrqwer/cairn/v3/internal/view"
	vrun "github.com/mrqwer/cairn/v3/internal/view/run"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// keys sends ks to m and returns the last effect, running its loads.
func keys(t *testing.T, m *tui.Model, c *clock, ks ...term.Key) tui.Effect {
	t.Helper()
	return press(t, m, c, ks...)
}

// TestNoViewBindsConflictingKey: every action of every view carries no
// key, or a key of the shared map that means its verb (spec ux-v2 §10).
func TestNoViewBindsConflictingKey(t *testing.T) {
	f := dataFake()
	check := func(where string, as []view.Action) {
		for _, a := range as {
			if !view.KeyAllowed(a.Key, a.ID) {
				t.Errorf("%s: action %s binds %q, which the shared map gives to %v", where, a.ID, a.Key, view.ActionKeys[a.Key])
			}
			if a.Key != "" && !strings.Contains(view.MapKeys, a.Key) {
				t.Errorf("%s: action %s binds %q outside the shared map", where, a.ID, a.Key)
			}
		}
	}
	for _, id := range view.Screens {
		for _, tab := range []string{"", view.TabConversations} {
			s, err := view.Load(context.Background(), f, id, view.Params{Tab: tab, Fetch: true})
			if err != nil {
				t.Fatal(err)
			}
			check(string(id), s.Actions)
			for _, r := range s.Rows {
				check(string(id)+" row "+r.ID, r.Actions)
				d, err := view.Load(context.Background(), f, id, view.Params{Tab: tab, ID: r.ID})
				if err == nil && d.Detail != nil {
					check(string(id)+" detail "+r.ID, d.Detail.Actions)
				}
			}
			for _, p := range s.Panels {
				for _, r := range p.Rows {
					check(string(id)+" panel "+r.ID, r.Actions)
				}
			}
		}
	}
	h, _ := view.Load(context.Background(), f, view.ScreenHome, view.Params{})
	for _, p := range h.Home.Projects {
		check("home "+p.ID, view.ProjectActions(p.ID, p.Rev, 1, true))
		for _, c := range p.Convs {
			check("home conversation "+c.ID, view.ConvActions(c))
		}
	}
	for _, g := range view.GlobalActions() {
		check("palette", []view.Action{g.Action})
	}
	// / starts the filter on every view; a letter the map does not bind
	// does nothing (typing a word never fires actions).
	for _, id := range append([]view.ScreenID{view.ScreenHome}, view.Screens...) {
		m, _ := open(t, dataFake(), id, false)
		m.Key(term.Key{Code: term.KeyRune, Rune: '/'})
		m.Key(term.Key{Code: term.KeyRune, Rune: 'x'})
		if last := lines(frame(m, 120, 40))[39]; !strings.HasPrefix(last, " /x") {
			t.Fatalf("%s: / does not start the filter: footer %q", id, last)
		}
		for r := 'a'; r <= 'z'; r++ {
			for _, rr := range []rune{r, r - 'a' + 'A'} {
				if strings.ContainsRune(view.MapKeys, rr) || rr == 't' {
					continue
				}
				m, _ := open(t, dataFake(), id, false)
				before := frame(m, 120, 40).Text()
				if e := m.Key(term.Key{Code: term.KeyRune, Rune: rr}); e.Run != nil || e.Quit {
					t.Fatalf("%s: unbound %q acted: %+v", id, rr, e)
				}
				if after := frame(m, 120, 40).Text(); after != before {
					t.Fatalf("%s: unbound %q changed the frame:\n%s", id, rr, after)
				}
			}
		}
	}
}

func homeModel(t *testing.T) (*tui.Model, *clock) {
	t.Helper()
	c := &clock{t: t0}
	m := tui.New(dataFake(), tui.Options{Modules: modules.All(), Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}), Tools: []string{"claude", "codex", "agy"}})
	run(t, m, c, m.Init())
	onProject(t, m, c, "api")
	return m, c
}

// onProject moves the home cursor down past the Needs you and Working
// sections onto project id's row.
func onProject(t *testing.T, m *tui.Model, c *clock, id string) {
	t.Helper()
	for range 20 {
		f := strings.Fields(strings.Trim(selected(t, frame(m, 120, 40)), " ▌"))
		if len(f) > 1 && (f[0] == "▸" || f[0] == "▾") && f[1] == id {
			return
		}
		keys(t, m, c, typed("j")...)
	}
	t.Fatalf("no row of project %s:\n%s", id, frame(m, 120, 40).Text())
}

func TestHomeEnterGoesThere(t *testing.T) {
	m, c := homeModel(t)
	e := keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"open", "api"}) || e.Run.Mode != view.ModeExec {
		t.Fatalf("Enter on a project: %+v", e.Run)
	}
	// l expands into windows and conversations; Enter on one resumes it.
	keys(t, m, c, typed("l")...)
	contains(t, frame(m, 120, 40), "▾ api", "▫ editor", "● login")
	keys(t, m, c, typed("jjj")...) // its transcript was read on the way, in Needs you
	if !strings.Contains(selected(t, frame(m, 120, 40)), "login") {
		t.Fatalf("not on login:\n%s", frame(m, 120, 40).Text())
	}
	// Moving onto a conversation loads its transcript (here: login in
	// Needs you, where a fresh home view starts).
	fm := &clock{t: t0}
	fc := tui.New(dataFake(), tui.Options{Modules: modules.All(), Now: fm.now, Runner: newFakeRunner(&recorder{})})
	run(t, fc, fm, fc.Init())
	fc.SetSize(120, 40) // the preview is on
	press(t, fc, fm, typed("j")...)
	if e := fc.Key(term.Key{Code: term.KeyRune, Rune: 'k'}); len(e.Loads) != 1 || e.Loads[0].Screen != tui.ScreenTail || e.Loads[0].Params.ID != "01C1" {
		t.Fatalf("moving onto a conversation loads %+v, want its transcript", e.Loads)
	}
	contains(t, frame(m, 120, 40), "the login form loops")
	e = keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01C1"}) {
		t.Fatalf("Enter on a conversation: %+v", e.Run)
	}
	// h collapses back onto the project.
	keys(t, m, c, typed("h")...)
	lacks(t, frame(m, 120, 40), "▫ editor")
	if !strings.Contains(selected(t, frame(m, 120, 40)), "api") {
		t.Fatal("collapse left the selection off the project")
	}
}

func TestHomeSlashFilters(t *testing.T) {
	m, c := homeModel(t)
	keys(t, m, c, typed("/we")...)
	b := frame(m, 120, 40)
	contains(t, b, "/we", "web")
	lacks(t, b, "login")
	e := keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"open", "web"}) {
		t.Fatalf("Enter after the filter: %+v", e.Run)
	}
	// Esc clears the filter and leaves filter mode, a second Esc closes.
	keys(t, m, c, typed("/xyz")...)
	contains(t, frame(m, 120, 40), view.NothingMatches)
	if e := keys(t, m, c, key(term.KeyEsc)); e.Quit {
		t.Fatal("the first Esc quit")
	}
	contains(t, frame(m, 120, 40), "login", "cache")
	if e := keys(t, m, c, key(term.KeyEsc)); !e.Quit {
		t.Fatal("the second Esc did not close")
	}
}

// TestHomePickStartsInFilter: cairn ui --pick opens home in filter mode,
// so typed letters filter and Enter goes there; Esc makes letters keys.
func TestHomePickStartsInFilter(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(dataFake(), tui.Options{Modules: modules.All(), Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}), Pick: true})
	run(t, m, c, m.Init())
	keys(t, m, c, typed("we")...)
	contains(t, frame(m, 120, 40), "/we")
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"open", "web"}) {
		t.Fatalf("Enter in the picker: %+v", e.Run)
	}
	m = tui.New(dataFake(), tui.Options{Modules: modules.All(), Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}), Pick: true})
	run(t, m, c, m.Init())
	keys(t, m, c, key(term.KeyEsc))
	onProject(t, m, c, "api")
	if e := keys(t, m, c, typed("e")...); e.Run == nil { // e edits the project again
		t.Fatalf("e after Esc: %+v", e)
	}
}

func TestHomeVerbKeys(t *testing.T) {
	m, c := homeModel(t)
	// n then u, c, i: a new conversation in the project.
	for _, k := range []struct{ key, tool string }{{"nu", "claude"}, {"nc", "codex"}, {"ni", "agy"}} {
		e := keys(t, m, c, typed(k.key)...)
		want := []string{"agent", "new", k.tool, "--project=api", "--now"}
		if e.Run == nil || !slices.Equal(plain(e.Run.Argv), want) || e.Run.Mode != view.ModeRun {
			t.Fatalf("%s: %+v, want %q", k.key, e.Run, want)
		}
	}
	// N opens the DevLog note in the editor.
	if e := keys(t, m, c, typed("N")...); e.Edit != "/v/25_Projects/Api-Gateway.md" {
		t.Fatalf("N: %+v", e)
	}
	keys(t, m, c, typed("j")...)
	if e := keys(t, m, c, typed("N")...); e.Edit != "" {
		t.Fatalf("N without a note: %+v", e)
	}
	contains(t, frame(m, 120, 40), view.NoNote)
	// a needs a conversation; on a project r renames the project (a
	// form asks the new id).
	keys(t, m, c, typed("k")...)
	keys(t, m, c, typed("a")...)
	contains(t, frame(m, 120, 40), view.NoConversation)
	keys(t, m, c, typed("r")...)
	contains(t, frame(m, 120, 40), "Rename project", "cairn project rename api")
	keys(t, m, c, key(term.KeyEsc))

	// On a conversation: d asks y/N, r asks for the name, a for the account.
	keys(t, m, c, typed("ljjj")...)
	if e := keys(t, m, c, typed("d")...); e.Run != nil {
		t.Fatalf("d ran without asking: %+v", e.Run)
	}
	contains(t, frame(m, 120, 40), `Archive conversation "login" (claude · api)?  [y/N]  cairn agent archive 01C1`)
	if e := keys(t, m, c, typed("n")...); e.Run != nil {
		t.Fatal("n confirmed the archive")
	}
	keys(t, m, c, typed("d")...)
	e := keys(t, m, c, typed("y")...)
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"agent", "archive", "01C1"}) {
		t.Fatalf("d y: %+v", e.Run)
	}
	keys(t, m, c, typed("r")...)
	contains(t, frame(m, 120, 40), view.FormRename)
	m.Key(term.Key{Code: term.KeyPaste, Paste: "-login fix"})
	e = keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"agent", "name", "--", "01C1", "-login fix"}) {
		t.Fatalf("rename: %+v", e.Run)
	}
	keys(t, m, c, typed("a")...)
	contains(t, frame(m, 120, 40), view.FormSwitch)
}

func TestHomePreviewToggleAndPalette(t *testing.T) {
	m, c := homeModel(t)
	contains(t, frame(m, 120, 40), "preview (ctrl-/)", "Сузить контекст")
	lacks(t, frame(m, 80, 24), "preview (ctrl-/)") // off below 120 columns
	keys(t, m, c, key(term.KeyCtrlSlash))
	contains(t, frame(m, 80, 24), "preview (ctrl-/)")
	keys(t, m, c, key(term.KeyCtrlSlash))
	lacks(t, frame(m, 120, 40), "preview (ctrl-/)")

	// The palette lists the actions with their command; Enter runs one.
	keys(t, m, c, key(term.KeyCtrlP))
	contains(t, frame(m, 120, 40), "plan · api", "cairn sync api --plan", "show doctor", "g d     cairn doctor")
	keys(t, m, c, typed("show doctor")...)
	keys(t, m, c, key(term.KeyEnter))
	if navCurrent(frame(m, 120, 40)) != "Doctor" {
		t.Fatalf("palette jump:\n%s", frame(m, 120, 40).Text())
	}
	keys(t, m, c, typed("q")...)
	if navCurrent(frame(m, 120, 40)) != "Home" {
		t.Fatal("q on Doctor did not go home")
	}
}

func TestHomeStripAndDaily(t *testing.T) {
	f := dataFake()
	f.DailyNote = view.Daily{}
	m, _ := open(t, f, view.ScreenHome, false)
	l := lines(frame(m, 120, 40))[0]
	for _, want := range []string{"● 1 waiting", "◐ 1 working", "drift 1", view.NoDaily, "12:04"} {
		if !strings.Contains(l, want) {
			t.Errorf("strip %q lacks %q", l, want)
		}
	}
}

// TestHomeExtrasOnTheirOwnClock: a poll's refresh reloads the records and
// tmux only; git and the DevLog are reread every 15 s while home shows.
func TestHomeExtrasOnTheirOwnClock(t *testing.T) {
	f := dataFake()
	m, c := open(t, f, view.ScreenHome, true)
	if f.Calls("GitStatus") != 2 || f.Calls("Daily") != 1 {
		t.Fatalf("entry: git %d daily %d", f.Calls("GitStatus"), f.Calls("Daily"))
	}
	run(t, m, c, m.Refresh(view.ScreenHome))
	if f.Calls("GitStatus") != 2 {
		t.Fatalf("a poll reread git (%d)", f.Calls("GitStatus"))
	}
	contains(t, frame(m, 120, 40), "main*", "Api-Gateway", "today 2/3 MUST") // kept
	c.add(5 * time.Second)
	if e := m.Poll(); slices.ContainsFunc(e.Loads, func(r tui.LoadReq) bool { return r.Screen != tui.ScreenTail }) {
		t.Fatalf("extras reread after 5 s: %+v", e.Loads)
	}
	c.add(11 * time.Second)
	run(t, m, c, m.Poll())
	if f.Calls("GitStatus") != 4 {
		t.Fatalf("extras not reread after 16 s (%d)", f.Calls("GitStatus"))
	}
}

// homeBench is a fake of 10 projects and 300 conversations.
func homeBench() *viewtest.Fake {
	f := dataFake()
	f.WS.Ops, f.WS.Unmanaged = nil, nil
	f.WS.WS = &view.Workspace{}
	f.TasksData = view.TasksData{States: map[string]string{}, AccountTools: map[string]bool{"claude": true}}
	f.GitByDir, f.Cockpits = map[string]view.GitInfo{}, map[string]view.Cockpit{}
	states := []string{conv.StateWaiting, conv.StateWorking, conv.StateIdle, conv.StateStopped}
	for i := range 10 {
		id := fmt.Sprintf("project-%02d", i)
		p := project(id, workspace.Window{Key: "code"}, workspace.Window{Key: "run"}, workspace.Window{Key: "agents"})
		f.WS.WS.Projects = append(f.WS.WS.Projects, p)
		f.GitByDir[p.Root] = view.GitInfo{Branch: "main", Changed: i}
		f.Cockpits[id] = view.Cockpit{Path: "/v/" + id + ".md", Name: id, Now: []string{"now"}, Next: []string{"next"}}
	}
	for i := range 300 {
		cid := fmt.Sprintf("01C%04d", i)
		f.TasksData.Convs = append(f.TasksData.Convs, conv.Conversation{ID: cid, Name: "conversation " + cid, Tool: "claude",
			Project: fmt.Sprintf("project-%02d", i%10), LastActivityAt: t0.Add(-time.Duration(i) * time.Minute)})
		f.TasksData.States[cid] = states[i%len(states)]
	}
	return f
}

// renderHome loads the home view from f (no tmux, no git: the fake) and
// draws it at 120×40 with every project expanded.
func renderHome(tb testing.TB, f *viewtest.Fake) *term.Buffer {
	m := tui.New(f, tui.Options{Modules: modules.All(), Color: true, Now: func() time.Time { return t0 }})
	for _, req := range m.Init().Loads {
		s, err := m.Fetch(context.Background(), req, nil)
		m.Loaded(req, s, err, t0)
	}
	for range 10 {
		m.Key(term.Key{Code: term.KeyRune, Rune: 'l'})
		m.Key(term.Key{Code: term.KeyRune, Rune: 'G'})
	}
	b := term.NewBuffer(120, 40)
	m.Draw(b)
	return b
}

// TestHomeRenderBudget: the home view of 10 projects and 300
// conversations loads and draws in under 100 ms (spec ux-v2 §10).
func TestHomeRenderBudget(t *testing.T) {
	if raceEnabled {
		t.Skip("timed: skipped under -race")
	}
	f := homeBench()
	renderHome(t, f) // warm up
	start := time.Now()
	b := renderHome(t, f)
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("home took %s, budget 100 ms", d)
	}
	if !strings.Contains(b.Text(), "conversation 01C") {
		t.Fatalf("frame without the data:\n%s", b.Text())
	}
}

func BenchmarkHomeRender(b *testing.B) {
	f := homeBench()
	for b.Loop() {
		renderHome(b, f)
	}
}

// TestHomeSelectionByIdentity: a refresh that re-sorts the conversations
// keeps the cursor on the same conversation, and d names it.
func TestHomeSelectionByIdentity(t *testing.T) {
	f := dataFake()
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Color: true, Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	onProject(t, m, c, "api")
	keys(t, m, c, typed("ljjj")...) // api: editor, server?, then login
	if !strings.Contains(selected(t, frame(m, 120, 40)), "login") {
		t.Fatalf("not on login:\n%s", frame(m, 120, 40).Text())
	}
	// older becomes waiting: it sorts before login.
	f.TasksData.States["01C0"] = conv.StateWaiting
	f.TasksData.Convs[1].LastActivityAt = f.TasksData.Convs[0].LastActivityAt.Add(time.Minute)
	run(t, m, c, m.Refresh(view.ScreenHome))
	if s := selected(t, frame(m, 120, 40)); !strings.Contains(s, "login") {
		t.Fatalf("the refresh moved the selection to %q", s)
	}
	keys(t, m, c, typed("d")...)
	contains(t, frame(m, 120, 40), `"login" (claude · api)`)
}

// TestHomeGoThereInPopup: in a popup a resume that succeeded ends the UI;
// full screen it keeps running.
func TestHomeGoThereInPopup(t *testing.T) {
	for _, popup := range []bool{true, false} {
		c := &clock{t: t0}
		m := tui.New(dataFake(), tui.Options{Modules: modules.All(), Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}), Popup: popup})
		run(t, m, c, m.Init())
		onProject(t, m, c, "api")
		keys(t, m, c, typed("ljjj")...)
		e := keys(t, m, c, key(term.KeyEnter))
		if e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01C1"}) {
			t.Fatalf("Enter on a conversation: %+v", e.Run)
		}
		m.JobStarted(1, e.Run.Argv)
		m.JobEvent(vrun.JobEvent{Job: 1, Done: true, Code: 0})
		if m.Done() != popup {
			t.Fatalf("popup %v: done %v", popup, m.Done())
		}
	}
}

// TestHomeUnassigned: conversations without a project sit under a last,
// collapsed row; l shows them.
func TestHomeUnassigned(t *testing.T) {
	f := dataFake()
	f.TasksData.Convs = append(f.TasksData.Convs, conv.Conversation{ID: "01C9", Name: "stray", Tool: "codex", LastActivityAt: t0})
	f.TasksData.States["01C9"] = conv.StateIdle
	f.TasksData.Seen = map[string]time.Time{"01C9": t0} // read: not in Needs you
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	contains(t, frame(m, 120, 40), view.UnassignedRow(1))
	lacks(t, frame(m, 120, 40), "stray")
	keys(t, m, c, typed("G")...)
	keys(t, m, c, typed("l")...)
	contains(t, frame(m, 120, 40), "stray")
	keys(t, m, c, typed("j")...)
	keys(t, m, c, typed("d")...)
	contains(t, frame(m, 120, 40), `"stray" (codex · unassigned)`)
}

// TestHomeTailFollows: the previewed transcript is checked on the timer
// and reread only when its stamp changed.
func TestHomeTailFollows(t *testing.T) {
	f := dataFake()
	f.Stamps = map[string]string{"01C1": "1@1"}
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Color: true, Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	m.SetSize(120, 40)
	onProject(t, m, c, "api")
	keys(t, m, c, typed("ljjj")...)
	contains(t, frame(m, 120, 40), "the login form loops")
	reads := f.Calls("Transcript")
	c.add(3 * time.Second)
	run(t, m, c, m.Poll())
	if f.Calls("Transcript") != reads {
		t.Fatal("an unchanged transcript was reread")
	}
	f.Stamps["01C1"] = "2@2"
	f.Tails["01C1"] = view.TailJSON{ID: "01C1", Lines: []view.TailLine{{Role: "assistant", Text: "fixed the redirect"}}}
	c.add(3 * time.Second)
	run(t, m, c, m.Poll())
	contains(t, frame(m, 120, 40), "fixed the redirect")
}

// pickFake has three projects in config order jobwatch, accounting,
// binai, with whole first prompts as labels, and one unassigned pair.
func pickFake() *viewtest.Fake {
	f := dataFake()
	ps := []workspace.Project{project("jobwatch"), project("accounting"), project("binai")}
	f.WS = view.WorkspaceData{WS: &view.Workspace{Projects: ps}, Snap: tmux.Snapshot{Sessions: []tmux.Session{session("jobwatch"), session("accounting"), session("binai")}}}
	f.TasksData = view.TasksData{
		Convs: []conv.Conversation{
			{ID: "01J1", Name: "build the djinni importer and parse vacancies into the bot queue", Tool: "claude", Project: "jobwatch", LastActivityAt: t0},
			{ID: "01A1", Name: "fix the salary report for november, then check the totals", Tool: "codex", Project: "accounting", LastActivityAt: t0},
			{ID: "01B1", Name: "довести модель до продакшна", Tool: "claude", Project: "binai", LastActivityAt: t0},
			{ID: "01U1", Name: "draft the cover letter for the gateway role", Tool: "claude", LastActivityAt: t0},
			{ID: "01U2", Name: "refactor nvim config", Tool: "codex", LastActivityAt: t0},
		},
		States: map[string]string{"01J1": conv.StateIdle, "01A1": conv.StateIdle, "01B1": conv.StateIdle, "01U1": conv.StateIdle, "01U2": conv.StateIdle},
	}
	return f
}

// TestHomePickRanks: M-p, "bi", Enter reaches binai although jobwatch
// (first in config) matches "bi" through a label; a word that matches only
// a conversation's label lists that conversation and Enter resumes it; the
// unassigned row lists only its matching conversations.
func TestHomePickRanks(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(pickFake(), tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), Pick: true})
	run(t, m, c, m.Init())
	keys(t, m, c, typed("bi")...)
	if s := selected(t, frame(m, 120, 40)); !strings.Contains(s, "binai") {
		t.Fatalf("bi selects %q:\n%s", s, frame(m, 120, 40).Text())
	}
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"open", "binai"}) {
		t.Fatalf("bi Enter: %+v", e.Run)
	}

	m = tui.New(pickFake(), tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), Pick: true})
	run(t, m, c, m.Init())
	keys(t, m, c, typed("salary")...)
	b := frame(m, 120, 40)
	lacks(t, b, "jobwatch", "binai", "unassigned")
	if s := selected(t, b); !strings.Contains(s, "fix the salary") {
		t.Fatalf("salary selects %q:\n%s", s, b.Text())
	}
	if e := keys(t, m, c, key(term.KeyEnter)); e.Run == nil || !slices.Equal(plain(e.Run.Argv), []string{"agent", "open", "01A1"}) {
		t.Fatalf("salary Enter: %+v", e.Run)
	}

	m = tui.New(pickFake(), tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), Pick: true})
	run(t, m, c, m.Init())
	keys(t, m, c, typed("cover letter")...)
	b = frame(m, 120, 40)
	contains(t, b, "unassigned", "draft the cover letter")
	lacks(t, b, "refactor nvim")
}

// TestHomeGoQuitNotInherited: a go-there that failed to start leaves no
// popup quit behind for the next job.
func TestHomeGoQuitNotInherited(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(dataFake(), tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), Popup: true})
	run(t, m, c, m.Init())
	onProject(t, m, c, "api")
	keys(t, m, c, typed("ljjj")...)
	e := keys(t, m, c, key(term.KeyEnter))
	m.Failed(e.Run.Argv, errDenied)
	keys(t, m, c, typed("d")...)
	e = keys(t, m, c, typed("y")...)
	if e.Run == nil {
		t.Fatal("d y ran nothing")
	}
	m.JobStarted(2, e.Run.Argv)
	m.JobEvent(vrun.JobEvent{Job: 2, Done: true, Code: 0})
	if m.Done() {
		t.Fatal("an archive after a failed resume closed the popup")
	}
}

// A query of a project word and a conversation word lists that project
// with the conversations the other word matches.
func TestHomePickProjectAndConversationWords(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(pickFake(), tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{}), Pick: true})
	run(t, m, c, m.Init())
	keys(t, m, c, typed("jobwatch djinni")...)
	b := frame(m, 120, 40)
	lacks(t, b, "accounting", "binai")
	if s := selected(t, b); !strings.Contains(s, "build the djinni") {
		t.Fatalf("selects %q:\n%s", s, b.Text())
	}
}

// On an empty home the footer offers no filter.
func TestHomeEmptyNoFilterHint(t *testing.T) {
	f := dataFake()
	f.WS = view.WorkspaceData{WS: &view.Workspace{}}
	f.TasksData = view.TasksData{}
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	if last := lines(frame(m, 120, 40))[39]; strings.Contains(last, "/ filter") {
		t.Fatalf("footer %q", last)
	}
}

// J/K scroll a conversation's preview from its visible end: K shows the
// line above, J goes back down; neither jumps to the top.
func TestHomePreviewScrollsFromEnd(t *testing.T) {
	f := dataFake()
	var tl []view.TailLine
	for i := range 8 {
		text := strings.Repeat("filler words here ", 25)
		switch i {
		case 0:
			text = "STARTMARK " + text
		case 7:
			text += " ENDMARK"
		}
		tl = append(tl, view.TailLine{Role: "user", Text: text})
	}
	f.Tails["01C1"] = view.TailJSON{ID: "01C1", Lines: tl}
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Modules: modules.All(), Now: c.now, Runner: newFakeRunner(&recorder{})})
	run(t, m, c, m.Init())
	m.SetSize(160, 30)
	onProject(t, m, c, "api")
	keys(t, m, c, typed("ljjj")...)
	b := frame(m, 160, 30)
	contains(t, b, "ENDMARK")
	lacks(t, b, "STARTMARK")
	keys(t, m, c, typed("K")...)
	b = frame(m, 160, 30)
	lacks(t, b, "ENDMARK", "STARTMARK")
	keys(t, m, c, typed("J")...)
	contains(t, frame(m, 160, 30), "ENDMARK")
	keys(t, m, c, typed("J")...)
	contains(t, frame(m, 160, 30), "ENDMARK")
}
