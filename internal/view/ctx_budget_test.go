package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// A refresh reads a bounded amount of transcripts, the live and most
// recent conversations first: a big archived transcript waits for later
// refreshes (blank until then) and does not hold up the first one.
func TestConvCtxsBudgetReadsLiveFirst(t *testing.T) {
	home := t.TempDir()
	e := Env{Dirs: xdg.Dirs{Home: home, Cache: filepath.Join(home, ".cache", "cairn")}, Root: fsx.Root{Dir: "/"}}
	asst := `{"type":"assistant","timestamp":"2026-12-01T12:00:05Z","message":{"id":"m1","model":"claude-opus-5-5","usage":{"input_tokens":10,"cache_read_input_tokens":99990,"cache_creation_input_tokens":0}}}` + "\n"
	live, old := filepath.Join(home, "live.jsonl"), filepath.Join(home, "old.jsonl")
	if err := os.WriteFile(live, []byte(asst), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte(strings.Repeat(asst, 2000)), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	gone := now
	cs := []conv.Conversation{
		{ID: "old", Tool: "claude", ArchivedAt: &gone},
		{ID: "live", Tool: "claude"},
	}
	titles := map[string]index.TitleInfo{
		"old":  {Path: old, LastActive: now.Add(-time.Hour)},
		"live": {Path: live, LastActive: now.Add(-2 * time.Hour)},
	}
	got := convCtxs(e, cs, titles, int64(len(asst))*10)
	if _, ok := got["old"]; ok || got["live"].Pct != 10 {
		t.Fatalf("first refresh: %+v", got)
	}
	if got = convCtxs(e, cs, titles, 0); got["old"].Pct != 10 {
		t.Fatalf("unbounded: %+v", got)
	}
}
