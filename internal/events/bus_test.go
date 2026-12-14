package events

import (
	"context"
	"os"
	"path/filepath"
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
	if err != nil || s1 != 1 {
		t.Fatalf("bump = %d, %v", s1, err)
	}
	s2, _ := Bump(rt, ChangeProject, "api", "web")
	if s2 != 2 {
		t.Fatalf("second bump = %d", s2)
	}
	if s, _ := Seq(rt); s != 2 {
		t.Fatalf("seq = %d", s)
	}
	cs, complete, err := Since(rt, 0)
	if err != nil || !complete || len(cs) != 2 {
		t.Fatalf("since 0 = %+v %v %v", cs, complete, err)
	}
	if cs[1].Seq != 2 || cs[1].Kind != ChangeProject || strings.Join(cs[1].IDs, ",") != "api,web" || cs[1].TS.IsZero() {
		t.Fatalf("change = %+v", cs[1])
	}
	if cs, complete, _ := Since(rt, 1); !complete || len(cs) != 1 || cs[0].Seq != 2 {
		t.Fatalf("since 1 = %+v %v", cs, complete)
	}
	st, err := os.Stat(BusDir(rt))
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("bus dir %v %v", st, err)
	}
}

func TestRingKeepsLast(t *testing.T) {
	rt := t.TempDir()
	for range RingSize + 5 {
		if _, err := Bump(rt, ChangeTmux); err != nil {
			t.Fatal(err)
		}
	}
	cs, complete, err := Since(rt, 0)
	if err != nil || complete {
		t.Fatalf("since 0 after overflow must be incomplete: %v %v", complete, err)
	}
	if len(cs) != RingSize || cs[0].Seq != 6 || cs[len(cs)-1].Seq != RingSize+5 {
		t.Fatalf("ring holds %d from %d", len(cs), cs[0].Seq)
	}
	if _, complete, _ := Since(rt, 5); !complete {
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
		if c.Seq != uint64(i+1) {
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
	if err != nil || s != 2 {
		t.Fatalf("flush = %d %v", s, err)
	}
	cs, _, _ := Since(rt, 0)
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
	cs, _, _ = Since(rt, 2)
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
			if _, err := Bump(rt, ChangeConv); err != nil {
				t.Fatal(err)
			}
			select {
			case s := <-ch:
				if s != 1 {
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
	_, _ = Bump(rt, ChangeConv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := Watch(ctx, rt, 0)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-ch:
		if s != 1 {
			t.Fatalf("seq %d", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a bump before the watch began was not reported")
	}
}
