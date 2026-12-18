package view_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/viewtest"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

func TestParseGitStatus(t *testing.T) {
	g := view.ParseGitStatus([]byte("## main...origin/main [ahead 1]\n M a.go\n?? b.go\n"))
	if g.Branch != "main" || g.Changed != 2 || !g.Dirty() || len(g.Lines) != 2 {
		t.Errorf("git = %+v", g)
	}
	if g := view.ParseGitStatus([]byte("## No commits yet on dev\n")); g.Branch != "dev" || g.Dirty() {
		t.Errorf("fresh repo = %+v", g)
	}
}

func homeFake() *viewtest.Fake {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	api := workspace.Project{ID: "api", Session: "api", Root: "/src/api", Status: workspace.StatusActive,
		Windows: []workspace.Window{{Key: "code"}, {Key: "run"}}}
	off := workspace.Project{ID: "off", Root: "/src/off", Status: workspace.StatusArchived}
	return &viewtest.Fake{
		WS: view.WorkspaceData{WS: &view.Workspace{Projects: []workspace.Project{api, off}},
			Snap: tmux.Snapshot{Sessions: []tmux.Session{{Name: "api", Key: "api", Windows: []tmux.Window{{Key: "code"}}}}}},
		TasksData: view.TasksData{
			Convs: []conv.Conversation{
				{ID: "01OLD", Name: "old", Tool: "codex", Project: "api", LastActivityAt: at.Add(-3 * time.Hour)},
				{ID: "01NEW", Purpose: "fix salary", Tool: "claude", Project: "api", LastActivityAt: at},
				{ID: "01WAIT", Name: "prod", Tool: "claude", Project: "api", LastActivityAt: at.Add(-time.Hour)},
				{ID: "01ARCH", Name: "gone", Tool: "claude", Project: "api", ArchivedAt: &at},
			},
			States: map[string]string{"01OLD": "idle", "01NEW": "stopped", "01WAIT": "waiting", "01ARCH": "archived"},
		},
		GitByDir: map[string]view.GitInfo{"/src/api": {Branch: "main", Changed: 3}},
	}
}

func TestHomeScreen(t *testing.T) {
	f := homeFake()
	s, err := view.Load(context.Background(), f, view.ScreenHome, view.Params{})
	if err != nil || s.Home == nil {
		t.Fatalf("load: %v %+v", err, s)
	}
	h := s.Home
	if len(h.Projects) != 1 || h.Projects[0].ID != "api" {
		t.Fatalf("projects = %+v", h.Projects)
	}
	p := h.Projects[0]
	if p.Live != 1 || p.Total != 2 {
		t.Errorf("windows %d/%d, want 1/2", p.Live, p.Total)
	}
	var labels []string
	for _, c := range p.Convs {
		labels = append(labels, c.Label)
	}
	if want := []string{"prod", "fix salary", "old"}; !reflect.DeepEqual(labels, want) {
		t.Errorf("conversations %q, want %q (waiting first, archived out, never the id)", labels, want)
	}
	if h.Waiting != 1 || h.Extras || p.Git != nil || f.Calls("GitStatus") != 0 {
		t.Errorf("extras read without Fetch: %+v, git calls %d", h, f.Calls("GitStatus"))
	}
	s, _ = view.Load(context.Background(), f, view.ScreenHome, view.Params{Fetch: true})
	h = s.Home
	if p := h.Projects[0]; p.Git == nil || p.Git.Branch != "main" || !h.Extras {
		t.Errorf("extras missing: %+v", h)
	}
	kept := view.Home{Projects: []view.HomeProject{{ID: "api"}}}.KeepExtras(h)
	if kept.Projects[0].Git == nil || !kept.Extras {
		t.Errorf("extras not kept: %+v", kept)
	}
}

func TestStripLine(t *testing.T) {
	h := &view.Home{Waiting: 2, Working: 1, Drift: 1, Extras: true}
	got := view.StripLine(h, view.NowInputs{Doctor: &view.DoctorVerdict{Word: view.VerdictBroken}}, time.Time{}).String()
	if want := "● 2 waiting · ◐ 1 working · drift 1 · doctor broken"; got != want {
		t.Errorf("strip %q, want %q", got, want)
	}
	if got := view.StripLine(&view.Home{Extras: true}, view.NowInputs{}, time.Time{}); len(got.Parts) != 0 {
		t.Errorf("quiet strip with extras has parts: %q", got.String())
	}
	if got := view.StripLine(nil, view.NowInputs{}, time.Time{}); len(got.Parts) != 0 {
		t.Errorf("quiet strip has parts: %q", got.String())
	}
}

// TestRealSourceGit: the real source skips git outside a repository
// (the home's git runner fails the test).
func TestRealSourceGit(t *testing.T) {
	h := viewtest.NewHome(t)
	if g, err := h.Source().GitStatus(context.Background(), h.Dir); err != nil || g.Branch != "" {
		t.Errorf("git outside a repository = %+v, %v", g, err)
	}
}

// TestHomeLeavesOutAgentWindows: a conversation's own agent-* window is
// shown as the conversation, not counted or listed as a window.
func TestHomeLeavesOutAgentWindows(t *testing.T) {
	f := homeFake()
	api := &f.WS.WS.Projects[0]
	api.Windows = append(api.Windows, workspace.Window{Key: workspace.ConvWindowPrefix + "01wait"})
	sess := &f.WS.Snap.Sessions[0]
	sess.Windows = append(sess.Windows, tmux.Window{Key: workspace.ConvWindowPrefix + "01wait"})
	s, err := view.Load(context.Background(), f, view.ScreenHome, view.Params{})
	if err != nil {
		t.Fatal(err)
	}
	p := s.Home.Projects[0]
	if p.Live != 1 || p.Total != 2 {
		t.Errorf("windows %d/%d, want 1/2 (agent window left out)", p.Live, p.Total)
	}
	for _, w := range p.Windows {
		if strings.HasPrefix(w.Key, workspace.ConvWindowPrefix) {
			t.Errorf("tree lists %s", w.Key)
		}
	}
}

// TestHomeLiveWindowsByMarker: tmux marks a window "<project>/<window>";
// the home counts it as the config's window live.
func TestHomeLiveWindowsByMarker(t *testing.T) {
	f := homeFake()
	f.WS.Snap.Sessions[0].Windows = []tmux.Window{{Key: "api/code"}, {Key: "api/run"}}
	h := view.BuildHome(&f.WS, nil)
	if p := h.Projects[0]; p.Live != 2 || !p.Windows[0].Live || !p.Windows[1].Live {
		t.Fatalf("live %d %+v", p.Live, p.Windows)
	}
}
