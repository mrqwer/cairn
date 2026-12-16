package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

// The budgets of spec §9 on the reference data set, with 2× slack (the
// timing is gated: CAIRN_PERF=1, never under -race; just perf).
const (
	readyBudget = 2 * 300 * time.Millisecond
	pageBudget  = 2 * 100 * time.Millisecond
)

func perfOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("CAIRN_PERF") != "1" {
		t.Skip("timed performance test: set CAIRN_PERF=1 (just perf)")
	}
	if raceEnabled {
		t.Skip("timed performance test: skipped under -race")
	}
}

// TestPerfWebReady: cairn web from New to listening on the reference
// data set (and, logged, to its first answered status request).
func TestPerfWebReady(t *testing.T) {
	perfOnly(t)
	fx := viewtest.NewFixture(t, viewtest.Reference)
	src := fx.Source()
	var best, bestReady time.Duration
	for i := range 3 {
		start := time.Now()
		s, err := New(Options{}, Deps{Source: src, Dirs: testDirs(t), Now: time.Now, Stderr: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		ln, err := s.Listen()
		if err != nil {
			t.Fatal(err)
		}
		listening := time.Since(start)
		hs := s.HTTPServer()
		go func() { _ = hs.Serve(ln) }()
		req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)+"/api/v1/status", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+s.token)
		resp, err := noFollow.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		ready := time.Since(start)
		_ = hs.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status: %d", resp.StatusCode)
		}
		if i == 0 || listening < best {
			best = listening
		}
		if i == 0 || ready < bestReady {
			bestReady = ready
		}
	}
	t.Logf("PERF web listening %8s, first status answered %8s (budget %s)", best.Round(10*time.Microsecond),
		bestReady.Round(10*time.Microsecond), readyBudget)
	if best > readyBudget {
		t.Errorf("listening after %s, budget %s", best, readyBudget)
	}
}

// TestPerfPageServerTime: every page and detail kind on the reference
// data set, doctor and usage excluded (their probes are the user's
// request): the median of 3 warm requests each.
func TestPerfPageServerTime(t *testing.T) {
	perfOnly(t)
	fx := viewtest.NewFixture(t, viewtest.Reference)
	l := start(t, Options{}, fx.Source())
	pages := []string{"/workspaces", "/workspaces/project-07", "/tasks", "/tasks/" + fx.TaskIDs[0], "/tasks?tab=Conversations",
		"/knowledge", "/knowledge/" + fx.NoteRefs[7] + ".md", "/knowledge?more=1", "/config", "/config/mcp.corpus", "/config/skill.s100",
		"/host?fetch=1", "/history", "/history/000001", "/settings", "/workspaces?frag=main", "/tasks?frag=main"}
	for _, p := range pages {
		if resp, body := l.get(t, p); resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d\n%s", p, resp.StatusCode, body)
		}
		var ds []time.Duration
		for range 3 {
			start := time.Now()
			l.get(t, p)
			ds = append(ds, time.Since(start))
		}
		slices.Sort(ds)
		d := ds[1]
		t.Logf("PERF page %-32s %8s (budget %s)", p, d.Round(10*time.Microsecond), pageBudget)
		if d > pageBudget {
			t.Errorf("%s: %s, budget %s", p, d, pageBudget)
		}
	}
}

// TestIdleNoPolls: a web server with no client polls nothing: no watcher
// tick and no tmux snapshot in 5 minutes of its clock.
func TestIdleNoPolls(t *testing.T) {
	fx := viewtest.NewFixture(t, viewtest.Small)
	clk := &atomic.Int64{}
	clk.Store(viewtest.FixtureT0.UnixNano())
	now := func() time.Time { return time.Unix(0, clk.Load()) }
	ft := newFakeTicks()
	b := newBroker(view.NewWatcher(fx.Env, now), now, ft.tick)
	ticks := &atomic.Int64{}
	inner := b.poll
	b.poll = func(ctx context.Context, active view.ScreenID, detail bool) []view.ScreenID {
		ticks.Add(1)
		return inner(ctx, active, detail)
	}
	snaps := fx.Tmux.Snapshots()
	startWith(t, Options{}, fx.Source(), func(s *Server) { s.events = b })
	for range 5 * 60 {
		clk.Add(int64(time.Second))
		ft.fire(pollEvery)
	}
	if n, s := ticks.Load(), fx.Tmux.Snapshots()-snaps; n != 0 || s != 0 || ft.madeOf(pollEvery) != 0 {
		t.Fatalf("no client, 5 min: %d ticks, %d snapshots, %d tickers", n, s, ft.madeOf(pollEvery))
	}
}
