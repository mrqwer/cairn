package view_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

func load(t *testing.T, src view.Source, id view.ScreenID, p view.Params) view.Screen {
	t.Helper()
	s, err := view.Load(context.Background(), src, id, p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func running(ids ...string) tmux.Snapshot {
	var s tmux.Snapshot
	for _, id := range ids {
		s.Sessions = append(s.Sessions, tmux.Session{ID: "$" + id, Name: id, Key: id})
	}
	return s
}

func TestProjectStateWords(t *testing.T) {
	p := activeProject("api")
	cases := []struct {
		ops     []reconcile.Op
		running bool
		want    view.State
	}{
		{nil, false, view.State{Word: "missing", Tone: view.ToneCrit}},
		{[]reconcile.Op{{Project: "api", Kind: reconcile.KindCreatePane}, {Project: "api", Kind: reconcile.KindRespawnPane},
			{Project: "api", Kind: reconcile.KindReportExtra}, {Project: "web", Kind: reconcile.KindCreatePane}}, true,
			view.State{Word: "2 to apply", Tone: view.ToneWarn}},
		{[]reconcile.Op{{Project: "api", Kind: reconcile.KindReportDead}, {Project: "api", Kind: reconcile.KindReportDead},
			{Project: "api", Kind: reconcile.KindSkipLayout}}, true, view.State{Word: "in sync, 2 stopped", Tone: view.ToneIdle}},
		{[]reconcile.Op{{Project: "api", Kind: reconcile.KindReportExtra}}, true, view.State{Word: "in sync", Tone: view.ToneOK}},
	}
	for i, c := range cases {
		if got := view.ProjectState(p, c.ops, c.running); got != c.want {
			t.Errorf("case %d: %+v want %+v", i, got, c.want)
		}
	}
}

func TestWorkspacesEmptySentence(t *testing.T) {
	s := load(t, &viewtest.Fake{WS: view.WorkspaceData{WS: &view.Workspace{}}}, view.ScreenWorkspaces, view.Params{})
	if s.Empty != "No projects yet. Add one: cairn project add <id> --root <dir>" || len(s.Rows) != 0 {
		t.Fatalf("empty %q rows %v", s.Empty, s.Rows)
	}
	if s.Subtitle != "One project is one tmux session, described in one small file." || s.Title != "Workspaces" {
		t.Fatalf("title %q subtitle %q", s.Title, s.Subtitle)
	}
	if len(s.Actions) != 1 || s.Actions[0].Command() != "cairn sync" {
		t.Fatalf("screen actions %+v", s.Actions)
	}
}

func actionByID(as []view.Action, id string) (view.Action, bool) {
	for _, a := range as {
		if a.ID == id {
			return a, true
		}
	}
	return view.Action{}, false
}

func TestWorkspaceActionsArgvAndModes(t *testing.T) {
	ws := view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{activeProject("api")}},
		Snap: running("api"), Ops: []reconcile.Op{{Project: "api", Kind: reconcile.KindCreatePane, Detail: "pane 2"}},
		Prune:     []reconcile.Op{{Project: "api", Kind: reconcile.KindKillPane, Destructive: true}},
		Unmanaged: []tmux.Session{{Name: "scratch", Windows: []tmux.Window{{Panes: []tmux.Pane{{}, {}}}}}}}
	s := load(t, &viewtest.Fake{WS: ws, Files: map[string][]byte{"api": []byte("id = \"api\"\n")}}, view.ScreenWorkspaces, view.Params{ID: "api"})
	var all []view.Action
	all = append(all, s.Actions...)
	all = append(all, s.Rows[0].Actions...)
	all = append(all, s.Panels[0].Rows[0].Actions...)
	want := []struct {
		id, key, cmd string
		mode, web    view.Mode
		preview      string
	}{
		{"ws.up", "", "cairn sync", view.ModeRun, view.ModeConfirm, "sync --plan --json"},
		{"ws.plan", "", "cairn sync api --plan", view.ModeRead, view.ModeRead, ""},
		{"ws.apply", "", "cairn sync api", view.ModeRun, view.ModeConfirm, "sync api --plan --json"},
		{"ws.open", "", "cairn open api", view.ModeExec, view.ModeShow, ""},
		{"ws.edit", "e", "cairn project edit api", view.ModeHandoff, view.ModeShow, ""},
		{"ws.adopt", "", "cairn project import scratch", view.ModeHandoff, view.ModeShow, ""},
		{"ws.capture", "", "cairn project import scratch --print", view.ModeRun, view.ModeRead, ""},
	}
	for _, w := range want {
		a, ok := actionByID(all, w.id)
		if !ok {
			t.Errorf("no action %s", w.id)
			continue
		}
		if a.Key != w.key || a.Command() != w.cmd || a.Mode != w.mode || a.Web != w.web || strings.Join(a.Preview, " ") != w.preview || a.Disabled != "" {
			t.Errorf("%s: %+v (command %q)", w.id, a, a.Command())
		}
	}
	if a, _ := actionByID(all, "ws.apply"); a.Label != "Apply 1 change" {
		t.Errorf("apply label %q", a.Label)
	}
	all = append(all, s.Detail.Actions...)
	for _, a := range all {
		for _, arg := range append(append([]string{}, a.Argv...), a.Preview...) {
			if arg == "--prune" {
				t.Errorf("%s offers --prune: %v", a.ID, a.Argv)
			}
		}
	}
	// The plan names the prune command as text.
	var plan []string
	for _, sec := range s.Detail.Sections {
		if sec.Title == "Plan" {
			plan = sec.Lines
		}
	}
	if len(plan) != 2 || !strings.HasPrefix(plan[0], "+ create-pane") || !strings.Contains(plan[1], "cairn sync api --prune") {
		t.Fatalf("plan lines %q", plan)
	}
	// Nothing to apply: the apply key says why instead of running.
	ws.Ops, ws.Prune = nil, nil
	s = load(t, &viewtest.Fake{WS: ws}, view.ScreenWorkspaces, view.Params{ID: "api"})
	if a, _ := actionByID(s.Rows[0].Actions, "ws.apply"); a.Disabled != "Nothing to do. tmux matches the config." {
		t.Fatalf("apply with nothing to do: %+v", a)
	}
	for _, sec := range s.Detail.Sections {
		if sec.Title == "Plan" && (len(sec.Lines) != 1 || sec.Lines[0] != "Nothing to do. tmux matches the config.") {
			t.Fatalf("empty plan %q", sec.Lines)
		}
	}
}

func TestWorkspacesRowsAndUnmanaged(t *testing.T) {
	p := activeProject("api")
	p.Windows = append(p.Windows, workspace.Window{Key: "srv", Panes: []workspace.Pane{{Title: "a"}, {Title: "b"}}})
	archived := activeProject("old")
	archived.Status = workspace.StatusArchived
	ws := view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{p, archived, activeProject("web")}},
		Snap:      running("api"),
		Unmanaged: []tmux.Session{{Name: "scratch", Windows: []tmux.Window{{Panes: []tmux.Pane{{}, {}}}, {Panes: []tmux.Pane{{}}}}}}}
	s := load(t, &viewtest.Fake{WS: ws}, view.ScreenWorkspaces, view.Params{})
	if len(s.Rows) != 2 {
		t.Fatalf("rows %+v: archived projects are not listed", s.Rows)
	}
	if got := strings.Join(s.Rows[0].Cells, "|"); got != "api|api|2 windows, 3 panes|in sync" {
		t.Fatalf("row %q", got)
	}
	if s.Rows[1].State.Word != "missing" || s.Rows[0].Sub != "/src/api" {
		t.Fatalf("rows %+v", s.Rows)
	}
	if len(s.Panels) != 1 || s.Panels[0].Title != "Not managed by cairn" || strings.Join(s.Panels[0].Rows[0].Cells, "|") != "scratch|2 windows, 3 panes" {
		t.Fatalf("panels %+v", s.Panels)
	}
	if f := load(t, &viewtest.Fake{WS: ws}, view.ScreenWorkspaces, view.Params{Filter: "WE"}); len(f.Rows) != 1 || f.Rows[0].ID != "web" {
		t.Fatalf("filter %+v", f.Rows)
	}
}

func TestPartialLoadProblemsAboveRows(t *testing.T) {
	ws := view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{activeProject("api")}},
		SnapErr: errors.Join(view.ErrTmuxUnavailable, errors.New("exec: tmux"))}
	s := load(t, &viewtest.Fake{WS: ws}, view.ScreenWorkspaces, view.Params{})
	if len(s.Rows) != 1 || s.Rows[0].ID != "api" || s.Empty != "" {
		t.Fatalf("rows from config expected: %+v", s.Rows)
	}
	if s.Rows[0].State.Word == "missing" {
		t.Fatal("an unreadable tmux must not say missing")
	}
	if len(s.Problems) != 1 || s.Problems[0].Msg != "tmux not found" || !strings.HasPrefix(s.Problems[0].Fix, "install tmux") {
		t.Fatalf("problems %+v", s.Problems)
	}
	// A whole-load error is a crit problem, not a Go error.
	s = load(t, &viewtest.Fake{WSErr: errors.New("projects: permission denied")}, view.ScreenWorkspaces, view.Params{})
	if len(s.Problems) != 1 || !s.Problems[0].Crit || s.Problems[0].Fix == "" || !strings.Contains(s.Problems[0].Msg, "permission denied") {
		t.Fatalf("error screen %+v", s.Problems)
	}
}

func TestLoadErrorRowInvalidWithFix(t *testing.T) {
	ws := view.WorkspaceData{WS: &view.Workspace{LoadErrs: []workspace.LoadError{{File: "/c/projects/broken.toml", Err: errors.New("line 1: bad \x1b[31mvalue")}}},
		Snap: running()}
	s := load(t, &viewtest.Fake{WS: ws}, view.ScreenWorkspaces, view.Params{})
	if len(s.Rows) != 1 || s.Empty != "" {
		t.Fatalf("rows %+v", s.Rows)
	}
	r := s.Rows[0]
	if r.ID != "broken" || r.State != (view.State{Word: "invalid", Tone: view.ToneCrit}) {
		t.Fatalf("row %+v", r)
	}
	if !strings.HasSuffix(r.Sub, "fix: cairn project edit broken") || strings.Contains(r.Sub, "\x1b") {
		t.Fatalf("sub %q", r.Sub)
	}
	if len(r.Actions) != 1 || r.Actions[0].Command() != "cairn project edit broken" {
		t.Fatalf("actions %+v", r.Actions)
	}
}

func TestProjectDetailPanesAndFile(t *testing.T) {
	p := activeProject("api")
	p.Windows[0].Panes = append(p.Windows[0].Panes, workspace.Pane{Title: "server", Run: []string{"go", "run", "."}, Restart: "on-failure"},
		workspace.Pane{Title: "logs", Restart: "always"})
	snap := tmux.Snapshot{Sessions: []tmux.Session{{Key: "api", Windows: []tmux.Window{{Key: "api/main", Panes: []tmux.Pane{
		{Key: "api/main/1"}, {Key: "api/main/2", Dead: true, DeadStatus: 1}}}}}}}
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	f := &viewtest.Fake{WS: view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{p}}, Snap: snap},
		Files: map[string][]byte{"api": []byte("id = \"api\"\n# token " + tok + "\n")}}
	s := load(t, f, view.ScreenWorkspaces, view.Params{ID: "api"})
	if s.Detail == nil || strings.Join(s.Tabs, ",") != "main" || s.Tab != "main" {
		t.Fatalf("detail %+v tabs %v", s.Detail, s.Tabs)
	}
	panes := s.Detail.Sections[0].Lines
	want := []string{"shell  $SHELL  running · restart never", "server  go run .  exited 1 · restart on-failure", "logs  $SHELL  not created · restart always"}
	if strings.Join(panes, "\n") != strings.Join(want, "\n") {
		t.Fatalf("panes\n%s", strings.Join(panes, "\n"))
	}
	file := s.Detail.Sections[len(s.Detail.Sections)-1]
	if file.Title != "Config file" || !file.Code || strings.Contains(strings.Join(file.Lines, "\n"), tok) {
		t.Fatalf("file %+v", file)
	}
	if s := load(t, f, view.ScreenWorkspaces, view.Params{ID: "nope"}); s.Detail != nil || len(s.Problems) != 1 {
		t.Fatalf("unknown project %+v", s.Problems)
	}
}

func TestUnmanagedDashSessionNeverAFlag(t *testing.T) {
	ws := view.WorkspaceData{WS: &view.Workspace{}, Snap: running(),
		Unmanaged: []tmux.Session{{Name: "-rf"}, {Name: "--write"}, {Name: "ok"}}}
	s := load(t, &viewtest.Fake{WS: ws}, view.ScreenWorkspaces, view.Params{})
	rows := s.Panels[0].Rows
	want := map[string][2]string{
		"-rf":     {"cairn project import -- -rf", "cairn project import --print -- -rf"},
		"--write": {"cairn project import -- --write", "cairn project import --print -- --write"},
		"ok":      {"cairn project import ok", "cairn project import ok --print"},
	}
	for _, r := range rows {
		a, _ := actionByID(r.Actions, "ws.adopt")
		c, _ := actionByID(r.Actions, "ws.capture")
		if w := want[r.ID]; a.Command() != w[0] || c.Command() != w[1] {
			t.Errorf("%s: %q %q", r.ID, a.Command(), c.Command())
		}
		// No argument before the "--" ever starts with "-".
		for _, act := range []view.Action{a, c} {
			for _, arg := range act.Argv {
				if arg == "--" {
					break
				}
				if strings.HasPrefix(arg, "-") && arg != "--print" {
					t.Errorf("%s: %v reads as a flag", r.ID, act.Argv)
				}
			}
		}
	}
}

func TestApplyDisabledWhenTmuxUnreadable(t *testing.T) {
	ws := view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{activeProject("api")}},
		SnapErr: errors.New("tmux: server exited unexpectedly")}
	s := load(t, &viewtest.Fake{WS: ws}, view.ScreenWorkspaces, view.Params{ID: "api"})
	a, _ := actionByID(s.Rows[0].Actions, "ws.apply")
	if a.Disabled != "tmux could not be read, so what apply would change is unknown. Check: cairn doctor workspace" {
		t.Fatalf("apply disabled %q", a.Disabled)
	}
	for _, sec := range s.Detail.Sections {
		for _, l := range sec.Lines {
			if strings.Contains(l, "tmux matches") {
				t.Fatalf("plan claims tmux matches: %q", sec.Lines)
			}
		}
	}
}

// Windows and panes made by hand in a managed session: the project says
// so, a panel lists it with the key that keeps them, the detail offers the
// same key and its plan does not claim tmux matches.
func TestWorkspacesHandMadeDrift(t *testing.T) {
	ws := view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{activeProject("api"), activeProject("web")}},
		Snap: running("api", "web"), Ops: []reconcile.Op{
			{Project: "api", Kind: reconcile.KindReportDrift, Target: "@9", Detail: `window "logs" (@9) was made by hand`},
			{Project: "api", Kind: reconcile.KindReportDrift, Target: "%8", WindowKey: "main", Detail: "pane %8 in window api/main was made by hand"},
		}}
	s := load(t, &viewtest.Fake{WS: ws, Files: map[string][]byte{"api": []byte("id = \"api\"\n")}}, view.ScreenWorkspaces, view.Params{ID: "api"})
	if st := s.Rows[0].State; st != (view.State{Word: "2 made by hand", Tone: view.ToneWarn}) {
		t.Fatalf("state %+v", st)
	}
	if _, ok := actionByID(s.Rows[1].Actions, "ws.keep"); ok {
		t.Fatal("keep offered for a project in sync")
	}
	if len(s.Panels) != 1 || s.Panels[0].Title != view.DriftTitle || len(s.Panels[0].Rows) != 1 ||
		strings.Join(s.Panels[0].Rows[0].Cells, "|") != "api|1 window, 1 pane" {
		t.Fatalf("panels %+v", s.Panels)
	}
	for _, as := range [][]view.Action{s.Rows[0].Actions, s.Panels[0].Rows[0].Actions, s.Detail.Actions} {
		a, ok := actionByID(as, "ws.keep")
		if !ok || a.Command() != "cairn project import api --keep" || a.Mode != view.ModeHandoff || a.Web != view.ModeConfirm ||
			strings.Join(a.Preview, " ") != "project import api --print" || a.Key != "" {
			t.Fatalf("keep action %+v in %+v", a, as)
		}
	}
	if a, _ := actionByID(s.Rows[0].Actions, "ws.apply"); a.Disabled != view.PlanNothingToApply {
		t.Fatalf("apply disabled %q", a.Disabled)
	}
	for _, sec := range s.Detail.Sections {
		if sec.Title != "Plan" {
			continue
		}
		joined := strings.Join(sec.Lines, "\n")
		if strings.Contains(joined, "tmux matches") || !strings.Contains(joined, "report-drift") {
			t.Fatalf("plan %q", sec.Lines)
		}
	}
}

func TestProjectDetailListsDirs(t *testing.T) {
	p := activeProject("api")
	f := &viewtest.Fake{WS: view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{p}}}}
	for _, fl := range load(t, f, view.ScreenWorkspaces, view.Params{ID: "api"}).Detail.Fields {
		if fl.Label == "Dirs" {
			t.Fatalf("a project without dirs shows %+v", fl)
		}
	}
	p.Dirs = []string{"/w/front", "/w/docs"}
	f.WS.WS.Projects[0] = p
	var got string
	for _, fl := range load(t, f, view.ScreenWorkspaces, view.Params{ID: "api"}).Detail.Fields {
		if fl.Label == "Dirs" {
			got = fl.Value
		}
	}
	if got != "/w/front, /w/docs" {
		t.Fatalf("dirs field %q", got)
	}
}
