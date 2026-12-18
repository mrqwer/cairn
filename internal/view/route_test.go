package view_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/usage"
	"github.com/mrqwer/cairn/v4/internal/config"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

func routeAcct(name string, pct float64) usage.Account {
	return usage.Account{Tool: "claude", Name: name, State: usage.StateOK, Windows: []usage.Window{{Label: "5h", Percent: pct}},
		FetchedAt: time.Date(2026, 12, 17, 8, 59, 0, 0, time.UTC)}
}

func TestLoadRoutesHintAndNewAccount(t *testing.T) {
	dirs := xdg.Dirs{Config: t.TempDir(), State: t.TempDir()}
	e := view.Env{Dirs: dirs, Root: fsx.Root{Dir: "/"}}
	if err := os.MkdirAll(filepath.Join(dirs.Config, "accounts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirs.Config, "accounts/accounts.json"), []byte(`{"claude":["work","spare"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	save := func(at time.Time) {
		t.Helper()
		if err := usage.Save(dirs, usage.Report{UpdatedAt: at, Accounts: []usage.Account{routeAcct("main", 93), routeAcct("work", 40), routeAcct("spare", 25)}}); err != nil {
			t.Fatal(err)
		}
	}
	save(now.Add(-time.Minute))
	cfg, err := config.Defaults()
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]bool{"claude": true, "agy": false}
	r := view.LoadRoutes(e, cfg, tools, now)
	if r == nil || !r.Suggest || len(r.Names["claude"]) != 3 || r.Names["agy"] != nil {
		t.Fatalf("routes %+v", r)
	}
	if h := r.Hint("claude", ""); h == nil || h.Text() != "↷ spare · limits 25%" {
		t.Fatalf("hint on main: %+v", h)
	}
	if h := r.Hint("claude", "work"); h != nil {
		t.Fatalf("work is below 90 %%, yet a hint: %+v", h)
	}
	if got := r.NewAccount("claude", nil); got != "spare" {
		t.Fatalf("new on the hot default: %s", got)
	}
	if got := r.NewAccount("claude", map[string]string{"claude": "work"}); got != "work" {
		t.Fatalf("project default work: %s", got)
	}
	cfg.Agents.Account = map[string]string{"claude": "work"}
	if got := view.LoadRoutes(e, cfg, tools, now).NewAccount("claude", nil); got != "work" {
		t.Fatalf("cairn.toml default work: %s", got)
	}

	// Off, or an old cache: no hints; defaults still preselect.
	cfg.Agents.Route = "off"
	if r := view.LoadRoutes(e, cfg, tools, now); r.Hint("claude", "") != nil || r.NewAccount("claude", nil) != "work" {
		t.Fatalf("off: %+v", r)
	}
	cfg.Agents.Route = "suggest"
	save(now.Add(-11 * time.Minute))
	if r := view.LoadRoutes(e, cfg, tools, now); r.Suggest || r.Hint("claude", "") != nil {
		t.Fatal("an 11-minute-old cache suggested")
	}
	if view.LoadRoutes(e, cfg, map[string]bool{"agy": false}, now) != nil {
		t.Fatal("routes without tools with accounts")
	}
	var nilRoutes *view.Routes
	if nilRoutes.Hint("claude", "") != nil || nilRoutes.NewAccount("claude", nil) != "main" || nilRoutes.Tools([]string{"claude"}) != nil {
		t.Fatal("nil routes")
	}
}

func TestConvActionsCarryTheSuggestion(t *testing.T) {
	c := view.HomeConv{ID: "01C1", Accounts: true, Route: &view.RouteHint{Account: "work", Pct: 31}}
	for _, a := range view.ConvActions(c) {
		if a.ID == view.ActionSwitch {
			if a.Value != "work" || a.Command() != "cairn agent switch 01C1" {
				t.Fatalf("switch %+v", a)
			}
			return
		}
	}
	t.Fatal("no switch action")
}

// A hint is judged by each account's own fetch time: in a cache written
// a minute ago, an account whose figures were kept from 3 hours ago is
// not suggested (review I1).
func TestRouteHintSkipsStaleAccounts(t *testing.T) {
	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	hot := routeAcct("main", 95)
	old := routeAcct("work", 10)
	old.State, old.Stale, old.FetchedAt = usage.StateError, true, now.Add(-3*time.Hour)
	r := &view.Routes{Suggest: true, Now: now, Names: map[string][]string{"claude": {"main", "work"}},
		Report: usage.Report{UpdatedAt: now.Add(-time.Minute), Accounts: []usage.Account{hot, old}}}
	if h := r.Hint("claude", ""); h != nil {
		t.Fatalf("stale account suggested: %+v", h)
	}
}
