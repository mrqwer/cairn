package events

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBumpSeqAndRing(t *testing.T) {
	rt := t.TempDir()
	if s, err := Seq(rt); err != nil || s != 0 {
		t.Fatalf("fresh seq = %d, %v", s, err)
	}
	s1, err := Bump(rt, ChangeConv, "a1")
	if err != nil || s1 < uint64(time.Now().Add(-time.Hour).UnixMicro()) {
		t.Fatalf("a new bus starts at the time: %d, %v", s1, err)
	}
	b := s1 - 1
	s2, _ := Bump(rt, ChangeProject, "api", "web")
	if s2 != b+2 {
		t.Fatalf("second bump = %d", s2)
	}
	if s, _ := Seq(rt); s != b+2 {
		t.Fatalf("seq = %d", s)
	}
	if _, complete, _ := Since(rt, 0); complete {
		t.Fatal("a reader that saw nothing of this bus missed its start")
	}
	cs, complete, err := Since(rt, b)
	if err != nil || !complete || len(cs) != 2 {
		t.Fatalf("since base = %+v %v %v", cs, complete, err)
	}
	if cs[1].Seq != b+2 || cs[1].Kind != ChangeProject || strings.Join(cs[1].IDs, ",") != "api,web" || cs[1].TS.IsZero() {
		t.Fatalf("change = %+v", cs[1])
	}
	if cs, complete, _ := Since(rt, b+1); !complete || len(cs) != 1 || cs[0].Seq != b+2 {
		t.Fatalf("since base+1 = %+v %v", cs, complete)
	}
	st, err := os.Stat(BusDir(rt))
	if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
		t.Fatalf("bus dir %v %v", st, err)
	}
}

func TestRingKeepsLast(t *testing.T) {
	rt := t.TempDir()
	var b uint64
	for i := range RingSize + 5 {
		s, err := Bump(rt, ChangeTmux)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			b = s - 1
		}
	}
	cs, complete, err := Since(rt, b)
	if err != nil || complete {
		t.Fatalf("since base after overflow must be incomplete: %v %v", complete, err)
	}
	if len(cs) != RingSize || cs[0].Seq != b+6 || cs[len(cs)-1].Seq != b+RingSize+5 {
		t.Fatalf("ring holds %d from %d", len(cs), cs[0].Seq)
	}
	if _, complete, _ := Since(rt, b+5); !complete {
		t.Fatal("since 5 is still in the ring")
	}
}

func TestConcurrentBumpsUnique(t *testing.T) {
	rt := t.TempDir()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := Bump(rt, ChangeConv); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	cs, _, _ := Since(rt, 0)
	if len(cs) != 20 {
		t.Fatalf("got %d changes", len(cs))
	}
	for i, c := range cs {
		if c.Seq != cs[0].Seq+uint64(i) {
			t.Fatalf("seq %d at %d", c.Seq, i)
		}
	}
}

func TestBumpRefusesSymlinkedBus(t *testing.T) {
	rt := t.TempDir()
	other := t.TempDir()
	if err := os.Symlink(other, BusDir(rt)); err != nil {
		t.Fatal(err)
	}
	if _, err := Bump(rt, ChangeConv); err == nil {
		t.Fatal("a symlinked bus dir must be refused")
	}
	if ents, _ := os.ReadDir(other); len(ents) != 0 {
		t.Fatalf("wrote through the link: %v", ents)
	}
}

func TestBumpRejectsBadKind(t *testing.T) {
	if _, err := Bump(t.TempDir(), "nope"); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestNoteFlush(t *testing.T) {
	rt := t.TempDir()
	Note(ChangeConv, "a")
	Note(ChangeHistory, "000001")
	Note(ChangeConv, "b", "a")
	s, err := Flush(rt)
	if err != nil || s == 0 {
		t.Fatalf("flush = %d %v", s, err)
	}
	cs, _, _ := Since(rt, s-2)
	if len(cs) != 2 || cs[0].Kind != ChangeConv || strings.Join(cs[0].IDs, ",") != "a,b" || cs[1].Kind != ChangeHistory {
		t.Fatalf("flushed %+v", cs)
	}
	if s, err := Flush(rt); s != 0 || err != nil {
		t.Fatalf("empty flush = %d %v", s, err)
	}
	for i := range maxNoteIDs + 1 {
		Note(ChangeConv, strings.Repeat("x", i+1))
	}
	_, _ = Flush(rt)
	cs, _, _ = Since(rt, s)
	if len(cs) != 1 || cs[0].IDs != nil {
		t.Fatalf("over the cap the ids are dropped: %+v", cs)
	}
}

func TestWatchSeesBump(t *testing.T) {
	for name, poll := range map[string]bool{"native": false, "poll": true} {
		t.Run(name, func(t *testing.T) {
			rt := filepath.Join(t.TempDir(), "cairn") // missing: Watch creates it
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ch, err := watch(ctx, rt, 0, poll)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			want, err := Bump(rt, ChangeConv)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case s := <-ch:
				if s != want {
					t.Fatalf("seq %d", s)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no notification")
			}
			if d := time.Since(start); d > time.Second {
				t.Fatalf("took %v", d)
			}
			cancel()
			for range ch { // closed when ctx ends
			}
		})
	}
}

func TestWatchReportsMissedSinceFrom(t *testing.T) {
	rt := t.TempDir()
	want, _ := Bump(rt, ChangeConv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := Watch(ctx, rt, 0)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-ch:
		if s != want {
			t.Fatalf("seq %d", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a bump before the watch began was not reported")
	}
}

// The bus dir removed under a running watch (a new login clears the
// runtime dir): the watch keeps reporting once it is back.
func TestWatchSurvivesDirRemoval(t *testing.T) {
	rt := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := Watch(ctx, rt, 0)
	if err != nil {
		t.Fatal(err)
	}
	expect := func(want uint64) {
		t.Helper()
		select {
		case s := <-ch:
			if s != want {
				t.Fatalf("seq %d, want %d", s, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no notification of seq %d", want)
		}
	}
	s1, _ := Bump(rt, ChangeConv)
	expect(s1)
	if err := os.RemoveAll(BusDir(rt)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	s2, _ := Bump(rt, ChangeConv) // a fresh bus, past the old one
	if s2 <= s1 {
		t.Fatalf("a new bus restarted at %d after %d", s2, s1)
	}
	expect(s2)
	time.Sleep(2 * pollEvery) // re-armed by now
	s3, _ := Bump(rt, ChangeConv)
	expect(s3)
}

// A bus reset (the runtime dir cleared) that grew past a reader's last
// seq is reported as missed changes, never as complete.
func TestSinceAfterReset(t *testing.T) {
	rt := t.TempDir()
	s1, _ := Bump(rt, ChangeConv)
	if err := os.RemoveAll(BusDir(rt)); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_, _ = Bump(rt, ChangeConv)
	}
	if cs, complete, err := Since(rt, s1); complete || err != nil || len(cs) != 3 {
		t.Fatalf("after a reset: %d changes, complete %v, %v", len(cs), complete, err)
	}
}

func TestBumpCapsIDs(t *testing.T) {
	rt := t.TempDir()
	many := make([]string, maxNoteIDs+1)
	for i := range many {
		many[i] = "x"
	}
	s, _ := Bump(rt, ChangeConv, many...)
	_, _ = Bump(rt, ChangeConv, strings.Repeat("y", maxIDLen+1))
	_, _ = Bump(rt, ChangeConv, "ok")
	cs, _, _ := Since(rt, s-1)
	if len(cs) != 3 || cs[0].IDs != nil || cs[1].IDs != nil || len(cs[2].IDs) != 1 {
		t.Fatalf("ids not capped: %+v", cs)
	}
}
