package web

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/view"
)

// TestMaybeImportThrottled: the auto-import runs in the background at
// most once per ImportEvery, never twice at once; its progress is the
// home strip's while it runs.
func TestMaybeImportThrottled(t *testing.T) {
	s, _ := newServer(t, Options{}, nil)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	s.d.Now = func() time.Time { return now }
	var calls atomic.Int32
	release, done := make(chan struct{}), make(chan struct{}, 4)
	s.d.Import = func(ctx context.Context, progress func(view.ImportProgress)) error {
		calls.Add(1)
		progress(view.ImportProgress{Done: 1, Total: 2})
		<-release
		done <- struct{}{}
		return nil
	}
	s.MaybeImport()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		p := s.importing
		s.mu.Unlock()
		if p != nil && p.Total == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no progress while the import runs")
		}
		time.Sleep(5 * time.Millisecond)
	}
	start := now
	now = start.Add(2 * ImportEvery)
	s.MaybeImport() // still running: not a second one
	close(release)
	<-done
	waitFor := func(cond func() bool) {
		for d := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(d) {
				t.Fatal("timed out")
			}
		}
	}
	waitFor(func() bool { s.mu.Lock(); defer s.mu.Unlock(); return !s.importRuns && s.importing == nil })
	now = start.Add(ImportEvery / 2)
	s.MaybeImport() // too soon after the last start
	time.Sleep(20 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("imports %d, want 1", calls.Load())
	}
	now = start.Add(2 * ImportEvery)
	s.MaybeImport()
	<-done
	if calls.Load() != 2 {
		t.Fatalf("imports %d, want 2", calls.Load())
	}
}

// TestServeWaitsForTheImport: Serve returns only after a running import,
// cancelled by the shutdown, has ended (it writes agent records).
func TestServeWaitsForTheImport(t *testing.T) {
	s, _ := newServer(t, Options{}, nil)
	var ended atomic.Bool
	started := make(chan struct{})
	s.d.Import = func(ctx context.Context, _ func(view.ImportProgress)) error {
		close(started)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond) // a last write after the cancel
		ended.Store(true)
		return ctx.Err()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx, ln) }()
	s.MaybeImport()
	<-started
	cancel()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	if !ended.Load() {
		t.Fatal("Serve returned while the import still ran")
	}
}
