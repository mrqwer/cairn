package view_test

import (
	"context"
	"path/filepath"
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

const cockpitNote = `# BinAI

> [!summary] TL;DR
> not this

> [!todo] Сейчас
> Сузить контекст до одного repo.
> Второй пункт.

> [!tip]- Следующий шаг
> Уточнить, какой repo главный.

> [!warning] Риски
> not this either
`

func TestParseCockpit(t *testing.T) {
	now, next := view.ParseCockpit([]byte(cockpitNote))
	if want := []string{"Сузить контекст до одного repo.", "Второй пункт."}; !reflect.DeepEqual(now, want) {
		t.Errorf("now = %q, want %q", now, want)
	}
	if want := []string{"Уточнить, какой repo главный."}; !reflect.DeepEqual(next, want) {
		t.Errorf("next = %q, want %q", next, want)
	}
	if now, next := view.ParseCockpit([]byte("> [!todo] Сейчас\n> \x1b[31mred\n")); len(next) != 0 || len(now) != 1 || strings.Contains(now[0], "\x1b") {
		t.Errorf("escape kept: %q", now)
	}
}

func TestParseDaily(t *testing.T) {
	note := "# 2026-12-14\n\n## MUST (max 3)\n- [x] one\n- [ ] two\n- [X] three\n\n## Work Log\n- [ ] not a must\n"
	if got := view.ParseDaily([]byte(note)); got != (view.Daily{Found: true, Done: 2, Total: 3}) {
		t.Errorf("daily = %+v", got)
	}
	if got := view.ParseDaily([]byte("# no must\n- [ ] x\n")); got != (view.Daily{Found: true}) {
		t.Errorf("daily without MUST = %+v", got)
	}
}

func TestParseGitStatus(t *testing.T) {
	g := view.ParseGitStatus([]byte("## main...origin/main [ahead 1]\n M a.go\n?? b.go\n"))
	if g.Branch != "main" || g.Changed != 2 || !g.Dirty() || len(g.Lines) != 2 {
		t.Errorf("git = %+v", g)
	}
	if g := view.ParseGitStatus([]byte("## No commits yet on dev\n")); g.Branch != "dev" || g.Dirty() {
		t.Errorf("fresh repo = %+v", g)
	}
}

func TestRegistryNote(t *testing.T) {
	reg := []byte(`{"projects":[{"id":"binai_ml","tmux_session":"binai","devlog_note":"/v/BinAI-ML.md"},
		{"id":"gateway","tmux_session":"gw","devlog_note":"/v/Gateway.md"}]}`)
	for _, c := range []struct {
		p    workspace.Project
		want string
	}{
		{workspace.Project{ID: "binai", Session: "binai"}, "/v/BinAI-ML.md"},
		{workspace.Project{ID: "binai"}, "/v/BinAI-ML.md"},
		{workspace.Project{ID: "gateway", Session: "other"}, "/v/Gateway.md"},
		{workspace.Project{ID: "none"}, ""},
	} {
		if got := view.RegistryNote(reg, c.p); got != c.want {
			t.Errorf("%s: %q, want %q", c.p.ID, got, c.want)
		}
	}
	if view.RegistryNote([]byte("not json"), workspace.Project{ID: "x"}) != "" {
		t.Error("broken registry gave a note")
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
		GitByDir:  map[string]view.GitInfo{"/src/api": {Branch: "main", Changed: 3}},
		Cockpits:  map[string]view.Cockpit{"api": {Path: "/v/Api.md", Name: "Api", Now: []string{"ship"}}},
		DailyNote: view.Daily{Found: true, Done: 1, Total: 3},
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
	if h.Waiting != 1 || h.Extras || p.Git != nil || f.Calls("GitStatus") != 0 || f.Calls("Daily") != 0 {
		t.Errorf("extras read without Fetch: %+v, git calls %d", h, f.Calls("GitStatus"))
	}
	s, _ = view.Load(context.Background(), f, view.ScreenHome, view.Params{Fetch: true})
	h = s.Home
	if p := h.Projects[0]; p.Git == nil || p.Git.Branch != "main" || p.Note == nil || p.Note.Name != "Api" || h.Daily == nil {
		t.Errorf("extras missing: %+v", h)
	}
	kept := view.Home{Projects: []view.HomeProject{{ID: "api"}}}.KeepExtras(h)
	if kept.Projects[0].Git == nil || !kept.Extras || kept.Daily == nil {
		t.Errorf("extras not kept: %+v", kept)
	}
}

func TestStripLine(t *testing.T) {
	h := &view.Home{Waiting: 2, Working: 1, Drift: 1, Extras: true, Daily: &view.Daily{Found: true, Done: 2, Total: 3}}
	got := view.StripLine(h, view.NowInputs{Doctor: &view.DoctorVerdict{Word: view.VerdictBroken}}, time.Time{}).String()
	if want := "● 2 waiting · ◐ 1 working · drift 1 · doctor broken · today 2/3 MUST"; got != want {
		t.Errorf("strip %q, want %q", got, want)
	}
	if got := view.StripLine(&view.Home{Extras: true}, view.NowInputs{}, time.Time{}).String(); got != view.NoDaily {
		t.Errorf("no daily: %q", got)
	}
	if got := view.StripLine(nil, view.NowInputs{}, time.Time{}); len(got.Parts) != 0 {
		t.Errorf("quiet strip has parts: %q", got.String())
	}
}

// TestRealSourceDevLog: the real source reads the cockpit note through
// the registry and today's daily from the DevLog dir it is given, and
// skips git outside a repository (the home's git runner fails the test).
func TestRealSourceDevLog(t *testing.T) {
	h := viewtest.NewHome(t)
	dev := filepath.Join(h.Dir, "vault")
	h.Env.DevLog = dev
	note := filepath.Join(dev, "25_Projects", "Api.md")
	h.WriteFile(note, cockpitNote)
	h.WriteFile(filepath.Join(dev, "99_System", "system", "project_registry.json"),
		`{"projects":[{"id":"api_x","tmux_session":"api","devlog_note":"`+note+`"}]}`)
	h.WriteFile(filepath.Join(dev, "40_Journal", "Dailies", time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC).Format("2006-01-02")+".md"),
		"## MUST\n- [x] a\n- [ ] b\n")
	src := h.Source()
	c, err := src.Cockpit(context.Background(), workspace.Project{ID: "api", Session: "api"})
	if err != nil || c.Name != "Api" || len(c.Now) != 2 || len(c.Next) != 1 {
		t.Errorf("cockpit = %+v, %v", c, err)
	}
	d, err := src.Daily(context.Background())
	if err != nil || d != (view.Daily{Found: true, Done: 1, Total: 2}) {
		t.Errorf("daily = %+v, %v", d, err)
	}
	if g, err := src.GitStatus(context.Background(), h.Dir); err != nil || g.Branch != "" {
		t.Errorf("git outside a repository = %+v, %v", g, err)
	}
	own := filepath.Join(h.Dir, "own.md")
	h.WriteFile(own, cockpitNote)
	if c, _ := src.Cockpit(context.Background(), workspace.Project{ID: "api", Session: "api", Note: own}); c.Path != own || c.Name != "own" {
		t.Errorf("the config's note wins over the registry: %+v", c)
	}
	h.Env.DevLog = filepath.Join(h.Dir, "missing")
	if c, err := h.Source().Cockpit(context.Background(), workspace.Project{ID: "api"}); err != nil || c.Path != "" {
		t.Errorf("missing vault: %+v, %v", c, err)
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
