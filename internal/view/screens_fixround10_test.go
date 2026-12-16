package view_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

func TestHostApplyOnlyWithSomethingToApply(t *testing.T) {
	s := load(t, &viewtest.Fake{HostErr: errors.New("no")}, view.ScreenHost, view.Params{Fetch: true})
	if _, ok := actionByID(s.Actions, "host.apply"); ok || (s.Detail != nil && len(s.Detail.Actions) > 0) {
		t.Fatalf("error frame offers apply: %+v", s.Actions)
	}
	s = load(t, &viewtest.Fake{Host: view.HostPlanJSON{Blockers: []string{}}}, view.ScreenHost, view.Params{Fetch: true})
	if _, ok := actionByID(s.Actions, "host.apply"); ok || len(s.Detail.Actions) > 0 {
		t.Fatalf("nothing to write, yet apply: %+v", s.Actions)
	}
	stale := view.HostPlanJSON{Stale: true}
	s = load(t, &viewtest.Fake{Host: stale}, view.ScreenHost, view.Params{Fetch: true})
	if _, ok := actionByID(s.Actions, "host.apply"); !ok {
		t.Fatalf("stale settings, no apply: %+v", s.Actions)
	}
	s = load(t, &viewtest.Fake{Host: hostFixture()}, view.ScreenHost, view.Params{Fetch: true})
	if _, ok := actionByID(s.Actions, "host.apply"); !ok {
		t.Fatalf("pending files, no apply: %+v", s.Actions)
	}
}

func TestDoctorNoVerdictWithoutChecks(t *testing.T) {
	s := load(t, &viewtest.Fake{}, view.ScreenDoctor, view.Params{Fetch: true})
	if s.Header != nil || s.Empty != view.DoctorEmpty {
		t.Fatalf("header %+v empty %q", s.Header, s.Empty)
	}
}

func projectFileLines(t *testing.T, body string) []string {
	t.Helper()
	p := activeProject("api")
	f := &viewtest.Fake{WS: view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{p}}, Snap: running("api"),
		Ops: []reconcile.Op{}}, Files: map[string][]byte{"api": []byte(body)}}
	s := load(t, f, view.ScreenWorkspaces, view.Params{ID: "api"})
	for _, sec := range s.Detail.Sections {
		if sec.Title == view.ConfigFileTitle {
			return sec.Lines
		}
	}
	t.Fatal("no config file section")
	return nil
}

func TestProjectFileKeepsSchemaKeys(t *testing.T) {
	secret := "gh" + "p_" + strings.Repeat("Ab1", 12)
	body := "id = \"api\"\nsession = \"api\"\nroot = \"/src/api\"\n\n[[windows]]\nkey = \"editor\"\nname = \"Editor\"\n\n" +
		"[[windows.panes]]\ntitle = \"db\"\nsize = 30\nrun = [\"psql\", \"--password\", \"hunter2\"]\nenv = \"TOKEN=x\"\n" +
		"title = \"" + secret + "\"\nwhatever = \"plain\"\nrun = [\n  \"mysql\",\n  \"-psecret99\",\n]\nrole = \"shell\"\n"
	got := strings.Join(projectFileLines(t, body), "\n")
	for _, keep := range []string{`id = "api"`, `session = "api"`, `root = "/src/api"`, `key = "editor"`, `name = "Editor"`,
		`title = "db"`, `size = 30`, "[[windows.panes]]", `role = "shell"`, "run = [redacted]"} {
		if !strings.Contains(got, keep) {
			t.Errorf("lost %q:\n%s", keep, got)
		}
	}
	for _, gone := range []string{"hunter2", secret, "secret99", "TOKEN"} {
		if strings.Contains(got, gone) {
			t.Errorf("leaked %q:\n%s", gone, got)
		}
	}
}

func TestProjectFileMultilineSecretStaysRedacted(t *testing.T) {
	pem := "-----BEGIN " + "PRIVATE KEY-----\nMIIBVQ\nabc\n-----END " + "PRIVATE KEY-----"
	body := "id = \"api\"\nkey = \"\"\"\n" + pem + "\n\"\"\"\n"
	got := strings.Join(projectFileLines(t, body), "\n")
	if strings.Contains(got, "MIIBVQ") {
		t.Fatalf("leaked key:\n%s", got)
	}
}

func TestProjectWindowLayout(t *testing.T) {
	p := activeProject("api")
	p.Windows[0].Panes = append(p.Windows[0].Panes, workspace.Pane{Title: "server", Run: []string{"go", "run", "."}, Split: "h", Size: 40, Restart: "on-failure"})
	snap := running("api")
	snap.Sessions[0].Windows = []tmux.Window{{Key: "main", Panes: []tmux.Pane{{Key: "api/main/1"}, {Key: "api/main/2", Dead: true, DeadStatus: 1}}}}
	f := &viewtest.Fake{WS: view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{p}}, Snap: snap}, Files: map[string][]byte{"api": nil}}
	s := load(t, f, view.ScreenWorkspaces, view.Params{ID: "api"})
	sec := s.Detail.Sections[0]
	if sec.Layout == nil || sec.Layout.Tree == nil || len(sec.Layout.Panes) != 2 {
		t.Fatalf("layout %+v", sec.Layout)
	}
	b := sec.Layout.Panes[1]
	if b.Title != "server" || b.Run != "go run ." || b.State != (view.State{Word: "exited 1", Tone: view.ToneWarn}) || b.Restart != "on-failure" {
		t.Fatalf("pane %+v", b)
	}
	if sec.Layout.Panes[0].State.Word != "running" || len(sec.Lines) != 2 {
		t.Fatalf("panes %+v lines %q", sec.Layout.Panes, sec.Lines)
	}
}
