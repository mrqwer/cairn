package tui_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/ui/tui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

// The budgets of spec §9 on the reference data set, with 2× slack (the
// timing is gated: CAIRN_PERF=1, never under -race; just perf).
const (
	firstFrameBudget = 2 * 150 * time.Millisecond
	keyFrameBudget   = 2 * 16 * time.Millisecond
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

// firstFrame is the time from tui.New to the first frame of screen id
// with its data: the model is made, its loads run against the real
// Source, and the frame is drawn at 120×40.
func firstFrame(t *testing.T, src view.Source, id view.ScreenID) time.Duration {
	start := time.Now()
	m := tui.New(src, tui.Options{Modules: modules.All(), Start: id, Color: true})
	loads := m.Init().Loads
	for _, req := range loads {
		s, err := m.Fetch(context.Background(), req, func(view.Screen) {})
		m.Loaded(req, s, err, time.Now())
	}
	b := term.NewBuffer(120, 40)
	m.Draw(b)
	d := time.Since(start)
	if len(loads) == 0 || !strings.Contains(b.Text(), "project-00") {
		t.Fatalf("%s: %d loads, frame without the data:\n%s", id, len(loads), b.Text())
	}
	return d
}

func median(ds []time.Duration) time.Duration {
	s := slices.Clone(ds)
	slices.Sort(s)
	return s[len(s)/2]
}

func pct(ds []time.Duration, p int) time.Duration {
	s := slices.Clone(ds)
	slices.Sort(s)
	return s[min(len(s)-1, len(s)*p/100)]
}

// TestPerfFirstFrame: cairn to its first frame on the reference data set
// (warm caches), for both start screens (Tasks when an agent waits, else
// Workspaces): the median of 5 runs.
func TestPerfFirstFrame(t *testing.T) {
	perfOnly(t)
	fx := viewtest.NewFixture(t, viewtest.Reference)
	src := fx.Source()
	for _, id := range []view.ScreenID{view.ScreenTasks, view.ScreenWorkspaces} {
		firstFrame(t, src, id) // warm the caches
		var ds []time.Duration
		for range 5 {
			ds = append(ds, firstFrame(t, src, id))
		}
		d := median(ds)
		t.Logf("PERF first frame %-10s %8s (budget %s)", id, d.Round(100*time.Microsecond), firstFrameBudget)
		if d > firstFrameBudget {
			t.Errorf("first frame of %s: %s, budget %s", id, d, firstFrameBudget)
		}
	}
}

// TestPerfKeyToFrame: a key to its redrawn frame on every screen of the
// reference data set: moving through the list with the detail open (the
// frame drawn right after the key; the loads it starts run between keys,
// as the event loop runs them off the key path). The 95th percentile.
func TestPerfKeyToFrame(t *testing.T) {
	perfOnly(t)
	fx := viewtest.NewFixture(t, viewtest.Reference)
	src := fx.Source()
	var all []time.Duration
	for _, id := range view.Screens {
		m, c := open(t, src, id, true)
		b := term.NewBuffer(120, 40)
		keys := []term.Key{key(term.KeyEnter)}
		for range 40 {
			keys = append(keys, key(term.KeyDown))
		}
		keys = append(keys, key(term.KeyEsc), term.Key{Code: term.KeyRune, Rune: '/'}, term.Key{Code: term.KeyRune, Rune: '1'},
			key(term.KeyBackspace), key(term.KeyEsc), key(term.KeyEnd), key(term.KeyHome))
		var ds, loaded []time.Duration
		for _, k := range keys {
			start := time.Now()
			e := m.Key(k)
			m.Draw(b)
			ds = append(ds, time.Since(start))
			run(t, m, c, e)
			m.Draw(b)
			loaded = append(loaded, time.Since(start))
		}
		t.Logf("PERF key to frame %-10s p95 %8s max %8s (with its loads: p95 %8s)", id, pct(ds, 95).Round(10*time.Microsecond),
			slices.Max(ds).Round(10*time.Microsecond), pct(loaded, 95).Round(10*time.Microsecond))
		all = append(all, ds...)
	}
	if p := pct(all, 95); p > keyFrameBudget {
		t.Errorf("key to frame p95 %s, budget %s", p, keyFrameBudget)
	}
}
