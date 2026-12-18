package view

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/reconcile"
	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/workspace"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// testEnv is an Env over a temp home: no real HOME, XDG dir or tool.
func testEnv(t *testing.T) Env {
	t.Helper()
	d := t.TempDir()
	dirs := xdg.Dirs{Home: d, Config: filepath.Join(d, "config/cairn"), State: filepath.Join(d, "state/cairn"),
		Data: filepath.Join(d, "data/cairn"), Cache: filepath.Join(d, "cache/cairn"), Runtime: filepath.Join(d, "run/cairn")}
	return Env{Dirs: dirs, Root: fsx.Root{Dir: "/"}, Getenv: func(string) string { return "" }}
}

func TestPlanJSONOfArraysNeverNull(t *testing.T) {
	b, err := json.Marshal(PlanJSONOf(&Workspace{}, nil, ""))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(b), `{"ops":[],"load_errors":[],"notes":[]}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	pj := PlanJSONOf(&Workspace{}, []reconcile.Op{{Project: "a", Kind: reconcile.KindReportDead, WindowKey: "w", PaneKey: "a/w/1"}}, "project a is archived")
	if len(pj.Ops) != 1 || !pj.Ops[0].Note || pj.Ops[0].Window != "w" || pj.Ops[0].Pane != "a/w/1" || len(pj.Notes) != 1 {
		t.Fatalf("plan %+v", pj)
	}
}

func TestStatusRowsCounts(t *testing.T) {
	three := []workspace.Window{{Key: "a"}, {Key: "b"}, {Key: "c"}}
	w := &Workspace{Projects: []workspace.Project{
		{ID: "new", Session: "new", Status: workspace.StatusActive, Windows: three},
		{ID: "live", Session: "live", Status: workspace.StatusActive, Windows: three[:2]},
		{ID: "gone", Session: "gone", Status: workspace.StatusActive, Windows: three[:1]},
		{ID: "old", Session: "old", Status: workspace.StatusArchived, Windows: three},
	}}
	snap := tmux.Snapshot{Sessions: []tmux.Session{{Name: "live", Key: "live"}}}
	ops := []reconcile.Op{
		{Project: "new", Kind: reconcile.KindCreateSession},
		{Project: "live", Kind: reconcile.KindRespawnPane, PaneKey: "a/1", Detail: "pane live/a/1 exited (status 3), restart=on-failure"},
		{Project: "live", Kind: reconcile.KindReportDead},
		{Project: "live", Kind: reconcile.KindReportExtra},
		{Project: "live", Kind: reconcile.KindCreatePane},
		{Project: "live", Kind: reconcile.KindCreateWindow},
		{Project: "gone", Kind: reconcile.KindSkipMissingRoot, Detail: "root is missing"},
	}
	rows := StatusRows(w, snap, ops)
	if len(rows) != 3 {
		t.Fatalf("rows %+v: archived projects are left out", rows)
	}
	want := []StatusRow{
		{ID: "new", Session: "new", Windows: 3, MissingWindows: 3},
		{ID: "live", Session: "live", Running: true, Windows: 2, MissingWindows: 1, MissingPanes: 1, DeadPanes: 2, Extra: 1,
			Problem: "pane live/a/1 exited (status 3), restart=on-failure; fix: cairn sync --plan, then cairn sync",
			Short:   "dead pane a/1 · cairn doctor"},
		{ID: "gone", Session: "gone", Windows: 1, Problem: "root is missing"},
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("row %d: got %+v, want %+v", i, rows[i], want[i])
		}
	}
}

func TestLoadWorkspaceReportsBrokenFile(t *testing.T) {
	e := testEnv(t)
	p := workspace.Project{ID: "demo", Root: e.Dirs.Home, Windows: []workspace.Window{{Key: "main"}}}
	b, err := workspace.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(e.Dirs.Config, "projects", "demo.toml"), string(b))
	writeTestFile(t, filepath.Join(e.Dirs.Config, "projects", "broken.toml"), "root = [\n")
	w, err := LoadWorkspace(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Project("demo"); !ok || len(w.LoadErrs) != 1 {
		t.Fatalf("projects %+v, errors %v", w.Projects, w.LoadErrs)
	}
	if _, err := w.RequireProject("broken"); err == nil || !strings.Contains(err.Error(), "cannot be loaded") {
		t.Fatalf("broken: %v", err)
	}
	if _, err := w.RequireProject("nope"); err == nil || !strings.Contains(err.Error(), "cairn project add nope") {
		t.Fatalf("missing: %v", err)
	}
	if got := LoadErrorsJSON(w); len(got) != 1 || got[0].File != filepath.Join(e.Dirs.Config, "projects", "broken.toml") {
		t.Fatalf("load errors %+v", got)
	}
}

// TestDeadPaneFix: only a pane sync restarts gets the sync fix.
func TestDeadPaneFix(t *testing.T) {
	respawn := reconcile.Op{Kind: reconcile.KindRespawnPane, Project: "p", Target: "%3"}
	if got := DeadPaneFix(respawn, "lab"); got != "cairn sync --plan, then cairn sync" {
		t.Fatalf("respawn: %q", got)
	}
	bare := reconcile.Op{Kind: reconcile.KindReportDead, Project: "p", Target: "%3", Detail: "pane m/1 exited (status 0) and has no command to restart"}
	if got := DeadPaneFix(bare, "lab"); got != "tmux -L lab respawn-pane -k -t %3" {
		t.Fatalf("no command: %q", got)
	}
	kept := reconcile.Op{Kind: reconcile.KindReportDead, Project: "p", Target: "%3", Detail: "pane m/1 exited (status 0), restart=never"}
	if got := DeadPaneFix(kept, ""); !strings.HasPrefix(got, "tmux respawn-pane -k -t %3, or set restart = \"always\"") || !strings.Contains(got, "cairn project edit p") {
		t.Fatalf("policy: %q", got)
	}
}
