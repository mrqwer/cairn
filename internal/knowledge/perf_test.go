package knowledge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Spec section 13 targets. The asserted limits are the targets times
// perfMargin (CI machines are slower and noisier than a workstation); the
// measured numbers are always logged, run with -v to see them.
const perfMargin = 3

// genVault writes n notes of about size bytes under the store root, in 100
// directories. Every note holds the word "needle" in its title, and every
// 20th (the first of each twenty) is anchored to one of ten files of repo.
func genVault(t *testing.T, root string, n, size int, anchorLines []string) {
	t.Helper()
	filler := strings.Repeat("lorem ipsum dolor sit amet consectetur adipiscing elit ", size/55+1)
	for i := 0; i < n; i++ {
		var b strings.Builder
		fmt.Fprintf(&b, "---\ncairn: 1\nid: n%05d\ntitle: note %d needle%d\ntype: note\nproject: p\n", i, i, i%97)
		if i%20 == 0 && len(anchorLines) > 0 {
			b.WriteString("anchors:\n  - " + anchorLines[(i/20)%len(anchorLines)] + "\n")
		}
		b.WriteString("created: 2026-11-01T10:00:00Z\nupdated: 2026-11-02T10:00:00Z\n---\n")
		b.WriteString(filler[:size])
		b.WriteString("\n")
		dir := filepath.Join(root, "p", fmt.Sprintf("d%02d", i%100))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("n%05d.md", i)), []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// perfOnly skips unless CAIRN_PERF=1 (run them with `just perf`) and under
// -race, whose slowdown makes timings meaningless.
func perfOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("CAIRN_PERF") != "1" {
		t.Skip("timed performance test: set CAIRN_PERF=1 (just perf)")
	}
	if raceEnabled {
		t.Skip("timed performance test skipped under -race")
	}
}

func measure(f func()) time.Duration {
	start := time.Now()
	f()
	return time.Since(start)
}

// best is the fastest of runs executions of f (warm numbers, noise removed).
func best(runs int, f func()) time.Duration {
	d := time.Duration(1<<62 - 1)
	for i := 0; i < runs; i++ {
		if x := measure(f); x < d {
			d = x
		}
	}
	return d
}

func perfStore(t *testing.T, n, size int) (Store, *testRepo) {
	t.Helper()
	perfOnly(t)
	r := newTestRepo(t)
	var lines []string
	for i := 0; i < 10; i++ {
		r.write(fmt.Sprintf("src/f%d.go", i), strings.Repeat("package x\n", 50))
	}
	r.commit("one")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	for i := 0; i < 10; i++ {
		done, missing, err := s.Baseline(context.Background(), anchors(t, fmt.Sprintf("p:src/f%d.go", i)), "p", "")
		if err != nil || len(missing) > 0 {
			t.Fatal(missing, err)
		}
		lines = append(lines, done[0].String())
	}
	genVault(t, s.Root.Resolved, n, size, lines)
	return s, r
}

func within(t *testing.T, what string, got, target time.Duration) {
	t.Helper()
	t.Logf("PERF %-34s %8s  (target < %s, asserted < %s)", what, got.Round(time.Microsecond), target, target*perfMargin)
	if got > target*perfMargin {
		t.Errorf("%s took %s, over %s (target %s x %d)", what, got, target*perfMargin, target, perfMargin)
	}
}

func TestPerfTargets10k(t *testing.T) {
	s, _ := perfStore(t, 10000, 5000) // 10 000 notes, about 50 MB
	ctx := context.Background()

	// cold index build: reported, no spec target
	var rep Report
	cold := measure(func() {
		var err error
		if rep, err = s.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("PERF %-34s %8s  (10000 notes, no target; read %d)", "cold index build", cold.Round(time.Millisecond), rep.Read)
	if rep.Notes != 10000 {
		t.Fatalf("indexed %d notes, want 10000", rep.Notes)
	}

	within(t, "refresh 10k unchanged (warm)", best(5, func() {
		if _, err := s.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}), 200*time.Millisecond)

	within(t, "find 10k / 50 MB (warm)", best(5, func() {
		hits, err := s.Find(ctx, Query{Words: "lorem needle42"})
		if err != nil || len(hits) == 0 {
			t.Fatal(len(hits), err)
		}
	}), 500*time.Millisecond)

	// status: 500 anchored notes over 10 files, HEAD unchanged
	within(t, "status 500 anchored notes, HEAD same", best(5, func() {
		sums, err := s.Status(ctx, Filter{Stale: true})
		if err != nil || len(sums) != 0 {
			t.Fatal(len(sums), err)
		}
	}), 100*time.Millisecond)

	// the same without the refresh share: only the anchor evaluation
	var anchored []Summary
	for _, e := range s.Entries() {
		if len(e.Summary.Anchors) > 0 {
			anchored = append(anchored, e.Summary)
		}
	}
	t.Logf("PERF %-34s %8s  (%d anchored notes)", "staleness evaluation only", best(5, func() {
		if _, err := s.Evaluate(ctx, anchored); err != nil {
			t.Fatal(err)
		}
	}).Round(time.Microsecond), len(anchored))
}
