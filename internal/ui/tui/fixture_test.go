package tui_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/ui/tui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// t0 is the fixed clock of every test: the fake source's Now.
var t0 = time.Date(2026, 12, 9, 12, 4, 31, 0, time.UTC)

// clock is a settable Options.Now.
type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

func project(id string, windows ...workspace.Window) workspace.Project {
	if len(windows) == 0 {
		windows = []workspace.Window{{Key: "main", Panes: []workspace.Pane{{Title: "shell", Restart: "never"}}}}
	}
	return workspace.Project{ID: id, Session: id, Root: "/src/" + id, Status: workspace.StatusActive, Windows: windows}
}

func session(id string, panes ...tmux.Pane) tmux.Session {
	return tmux.Session{ID: "$" + id, Name: id, Key: id, Windows: []tmux.Window{{ID: "@" + id, Key: "main", Name: "main", Panes: panes}}}
}

func workspaceData() view.WorkspaceData {
	api := project("api",
		workspace.Window{Key: "editor", Panes: []workspace.Pane{{Title: "nvim", Run: []string{"nvim"}, Restart: "never"},
			{Title: "server", Run: []string{"go", "run", "./cmd/api"}, Restart: "on-failure", Split: "h", Size: 40},
			{Title: "test", Run: []string{"go", "test", "./..."}, Restart: "never", Split: "v", From: 2}}},
		workspace.Window{Key: "logs", Panes: []workspace.Pane{{Title: "tail", Run: []string{"tail", "-f", "app.log"}, Restart: "always"}}})
	web := project("web")
	snap := tmux.Snapshot{Sessions: []tmux.Session{
		{ID: "$api", Name: "api", Key: "api", Windows: []tmux.Window{{ID: "@1", Key: "editor", Name: "editor",
			Panes: []tmux.Pane{{ID: "%1", Key: "api/editor/1"}, {ID: "%2", Key: "api/editor/2", Dead: true, DeadStatus: 1}}}}},
		session("web", tmux.Pane{ID: "%3", Key: "web/main/1"}),
		{ID: "$scratch", Name: "scratch", Windows: []tmux.Window{{ID: "@9", Name: "zsh", Panes: []tmux.Pane{{ID: "%9"}}}}},
	}}
	return view.WorkspaceData{
		WS:   &view.Workspace{Projects: []workspace.Project{api, web}},
		Snap: snap,
		Ops: []reconcile.Op{
			{Project: "api", Kind: reconcile.KindCreateWindow, WindowKey: "logs", Detail: "api/logs"},
			{Project: "api", Kind: reconcile.KindRespawnPane, Detail: "api/editor/server (exit 1, restart=on-failure)"},
		},
		Unmanaged: []tmux.Session{snap.Sessions[2]},
	}
}

func tasksData() view.TasksData {
	tt := time.Date(2026, 12, 9, 11, 0, 0, 0, time.UTC)
	return view.TasksData{
		Tasks: []task.Task{
			{ID: "01T1", Title: "Fix login", Slug: "fix-login", Project: "api", Status: task.StatusOpen, CreatedAt: tt,
				Repos: []task.Repo{{Repo: "/src/api", Branch: "task/fix-login", Worktree: "/wt/api-fix-login"}}},
			{ID: "01T3", Title: "Cache warmup", Slug: "cache", Project: "web", Status: task.StatusReview, CreatedAt: tt.Add(-30 * time.Minute)},
			{ID: "01T2", Title: "Docs pass", Slug: "docs", Project: "web", Status: task.StatusDone, CreatedAt: tt.Add(-time.Hour),
				Repos: []task.Repo{{Repo: "/src/web", Branch: "main"}}},
		},
		Convs: []conv.Conversation{
			{ID: "01C1", Name: "login", Tool: "claude", Project: "api", Task: "01T1", Risk: true, LastActivityAt: tt.Add(62 * time.Minute)},
			{ID: "01C0", Name: "older", Tool: "codex", Project: "api", Task: "01T1", LastActivityAt: tt},
			{ID: "01C3", Name: "cache", Tool: "claude", Project: "web", Task: "01T3", LastActivityAt: tt.Add(50 * time.Minute)},
		},
		States:       map[string]string{"01C1": conv.StateWaiting, "01C0": conv.StateStopped, "01C3": conv.StateWorking},
		Sessions:     map[string]bool{"api": true, "web": true},
		AccountTools: map[string]bool{"claude": true},
	}
}

func note(ref, title, typ, proj string) knowledge.Summary {
	tt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	return knowledge.Summary{Ref: ref, Title: title, Type: typ, Project: proj, Created: tt, Updated: tt}
}

func staleNote() knowledge.Summary {
	s := note("api/pool.md", "Pool sizing", "decision", "api")
	s.Stale, s.StaleWhy = true, "internal/db/pool.go changed"
	s.Anchors = []knowledge.AnchorState{{Target: "api:internal/db/pool.go", Lines: []int{10, 42}, State: "changed", Why: "lines 12-20 edited"}}
	return s
}

func hubData() view.HubState {
	return view.HubState{Report: confighub.Report{Items: []confighub.ItemReport{
		{ID: "mcp.srv", Kind: "mcp", Layer: "user", Source: "hub.toml:6", Renderings: []confighub.Rendering{
			{Tool: "codex", Scope: "user", Path: "/h/.codex/config.toml", Key: "mcp_servers.srv", Ownership: "entry",
				State: "untrusted", Executable: true, Diff: "--- a\n+++ b\n+ [mcp_servers.srv]\n", Fix: "cairn config trust mcp.srv"},
			{Tool: "claude", Scope: "user", Path: "/h/.claude.json", Key: "mcpServers.srv", Ownership: "entry", State: "in-sync"}}},
		{ID: "context.base", Kind: "context", Layer: "user", Source: "hub.toml:1", Renderings: []confighub.Rendering{
			{Tool: "claude", Scope: "user", Path: "/h/.claude/CLAUDE.md", Ownership: "block", State: "in-sync"}}},
	}}}
}

func hostPlan() view.HostPlanJSON {
	return view.HostPlanJSON{
		Sleep: []view.SettingJSON{{Key: "host.sleep.hibernate_after", Value: "15min"}, {Key: "host.sleep.lid", Value: "suspend-then-hibernate"}},
		Root: []view.HostActionJSON{{Kind: "WriteFile", Path: "/etc/systemd/sleep.conf.d/10-cairn.conf",
			Content: "# managed by cairn host\n[Sleep]\nHibernateDelaySec=15min\n", NeedsRoot: true, Pending: true}},
		Blockers: []string{},
	}
}

func doctorResults() []view.DoctorResult {
	return []view.DoctorResult{
		{ID: "workspace.tmux", Title: "tmux found", Status: "ok", Evidence: "tmux 3.5a"},
		{ID: "sleep.swap.present", Title: "Swap file present", Status: "ok", Evidence: "16 GiB at /swapfile"},
		{ID: "knowledge.root", Title: "Notes root readable", Status: "warn", Evidence: "2 notes skipped", Fix: "cairn doctor knowledge"},
		{ID: "misc.path", Title: "cairn on PATH", Status: "warn", Evidence: "not found", Fix: "add ~/go/bin to PATH"},
	}
}

// dataFake has data for every screen.
func dataFake() *viewtest.Fake {
	tt := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	pool := staleNote()
	return &viewtest.Fake{
		WS:        workspaceData(),
		Files:     map[string][]byte{"api": []byte("id = \"api\"\nroot = \"/src/api\"\n\n[[window]]\nkey = \"editor\"\n")},
		TasksData: tasksData(),
		UsageData: view.UsageJSON{By: "project", Groups: []view.UsageGroup{{Key: "api", Conversations: 2, Tokens: 120400, CostUSD: 3.5}}},
		Tails: map[string]view.TailJSON{"01C1": {ID: "01C1", Lines: []view.TailLine{{Role: "user", Text: "the login form loops"},
			{Role: "assistant", Text: "Found it: the session cookie is not set on redirect."}}}},
		Changed:   map[string][]string{"01T1": {"internal/auth/login.go", "internal/auth/login_test.go"}},
		Root:      "/notes",
		NoteList:  []knowledge.Summary{note("api/pool.md", "Pool sizing", "decision", "api"), note("web/deploy.md", "Deploy steps", "runbook", "web"), note("api/retry.md", "Retry budget", "how-to", "api")},
		Stale:     view.KnowledgeStatusJSON{Notes: 3, Stale: 1, Items: []knowledge.Summary{pool}},
		NoteByRef: map[string]knowledge.Note{"api/pool.md": {Summary: pool, Body: "Pool size is 2×CPU.\n\nMeasured under load in November.\n"}},
		HubData:   hubData(),
		Host:      hostPlan(),
		Hist: view.HistoryJSON{Events: []view.HistoryEvent{
			{ID: "000003", TS: tt, Kind: "config untrust", Summary: "config untrust mcp.srv", Latest: true},
			{ID: "000002", TS: tt.Add(-time.Hour), Kind: "undo", Summary: "undo 000001"},
			{ID: "000001", TS: tt.Add(-2 * time.Hour), Kind: "project edit", Summary: "project edit api", Undone: true},
		}},
		Shown: map[string]view.HistoryShowJSON{"000003": {HistoryEvent: view.HistoryEvent{ID: "000003", TS: tt, Kind: "config untrust",
			Summary: "config untrust mcp.srv"}, Files: []view.HistoryFileJSON{{Path: "/h/.local/state/cairn/trust.json", Diff: "- mcp.srv\n"}}}},
		DoctorRes: doctorResults(),
		GitByDir:  map[string]view.GitInfo{"/src/api": {Branch: "main", Changed: 2, Lines: []string{" M internal/auth/login.go", "?? notes.txt"}}, "/src/web": {Branch: "dev"}},
		Cockpits: map[string]view.Cockpit{"api": {Path: "/v/25_Projects/Api-Gateway.md", Name: "Api-Gateway",
			Now: []string{"Сузить контекст до логина."}, Next: []string{"Добавить тест на редирект."}}},
		DailyNote: view.Daily{Found: true, Done: 2, Total: 3},
		SettingList: []view.SettingJSON{
			{Key: "knowledge.root", Value: "~/notes", Layer: "user", File: "/h/.config/cairn/cairn.toml", Changed: true},
			{Key: "tasks.branch_prefix", Value: "task", Layer: "defaults", File: "embedded"},
			{Key: "tasks.worktree_root", Value: "~/wt", Layer: "defaults", File: "embedded"},
		},
	}
}

func emptyFake() *viewtest.Fake {
	return &viewtest.Fake{WS: view.WorkspaceData{WS: &view.Workspace{}}, Root: "/notes", Host: view.HostPlanJSON{Blockers: []string{}}}
}

var errDenied = errors.New("open /h/.local/state/cairn: permission denied")

func errorFake() *viewtest.Fake {
	return &viewtest.Fake{WSErr: errDenied, TasksErr: errDenied, NotesErr: errDenied, HubErr: errDenied, HostErr: errDenied,
		HistErr: errDenied, DoctorErr: errDenied, SettingsErr: errDenied}
}

// partialFake has data and, where a screen has one, a load that failed
// without failing the screen.
func partialFake() *viewtest.Fake {
	f := dataFake()
	f.WS.SnapErr = view.ErrTmuxUnavailable
	f.TasksData.SnapErr = view.ErrTmuxUnavailable
	f.StaleErr = errors.New("git not found")
	f.HubData.InventoryCorrupt = true
	f.Host.Stale = true
	f.RegrantErr = errors.New("history.jsonl: line 3 unreadable")
	return f
}

// partialExtra is the problem added to a screen whose loads cannot fail
// partly (Doctor, Settings), so its partial frame still shows the layout.
var partialExtra = view.Problem{Msg: "2 checks could not run", Fix: "cairn doctor"}

// newModel is a model over src at clock c, opening on id, in colour or not.
func newModel(src view.Source, c *clock, id view.ScreenID, color bool) *tui.Model {
	m := tui.New(src, tui.Options{Modules: modules.All(), Start: id, Color: color, Now: c.now})
	m.SetInputs(view.NowInputs{Agents: &view.AgentsStatus{Counts: map[string]int{"waiting": 1, "working": 1}},
		Doctor: &view.DoctorVerdict{Word: view.VerdictAttention, At: t0}})
	return m
}

// run applies e: each load is fetched from the model's source now and
// handed back, as the event loop does.
func run(t *testing.T, m *tui.Model, c *clock, e tui.Effect) {
	t.Helper()
	for _, req := range e.Loads {
		if req.Screen == tui.ScreenTail {
			tl, err := m.FetchTail(context.Background(), req)
			m.SetTail(req.Params.ID, tl, err)
			continue
		}
		s, err := m.Fetch(context.Background(), req, func(p view.Screen) { m.Loaded(req, p, nil, c.now()) })
		m.Loaded(req, s, err, c.now())
	}
}

// press sends each key and runs its loads; it returns the last effect.
func press(t *testing.T, m *tui.Model, c *clock, keys ...term.Key) tui.Effect {
	t.Helper()
	var e tui.Effect
	for _, k := range keys {
		e = m.Key(k)
		run(t, m, c, e)
	}
	return e
}

// typed is s as rune keys.
func typed(s string) []term.Key {
	var ks []term.Key
	for _, r := range s {
		ks = append(ks, term.Key{Code: term.KeyRune, Rune: r})
	}
	return ks
}

func key(code term.KeyCode) term.Key { return term.Key{Code: code} }

// frame draws m at w×h and returns the buffer.
func frame(m *tui.Model, w, h int) *term.Buffer {
	b := term.NewBuffer(w, h)
	m.Draw(b)
	return b
}

// lines is the frame's text by row.
func lines(b *term.Buffer) []string { return strings.Split(b.Text(), "\n") }

// open is a model on id over src with its first load done.
func open(t *testing.T, src view.Source, id view.ScreenID, color bool) (*tui.Model, *clock) {
	t.Helper()
	c := &clock{t: t0}
	m := newModel(src, c, id, color)
	run(t, m, c, m.Init())
	return m, c
}
