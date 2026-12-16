package agents

import (
	"reflect"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
)

var obsAdapters = []adapter.Adapter{{Name: "claude", Binary: "claude"}, {Name: "codex", Binary: "codex"}}

func TestToolOf(t *testing.T) {
	for argv, want := range map[string][]string{
		"claude": {"claude", "--resume", "x"},
		"codex":  {"/usr/lib/node_modules/@openai/codex/bin/codex.js"},
		"":       {"vim", "claude"},
	} {
		if got := ToolOf(obsAdapters, want); got != argv {
			t.Errorf("%v: %q, want %q", want, got, argv)
		}
	}
	if got := ToolOf(obsAdapters, []string{"node", "--no-warnings", "/x/codex.js", "resume"}); got != "codex" {
		t.Errorf("node script: %q", got)
	}
	if got := ToolOf(obsAdapters, nil); got != "" {
		t.Errorf("empty argv: %q", got)
	}
}

func TestObserveProcs(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	at := map[string]time.Time{
		"hand":    now.Add(-10 * time.Second), // claude in /a, written just now
		"old":     now.Add(-3 * time.Hour),    // claude in /a, an older one
		"resumed": now.Add(-10 * time.Minute), // claude, resumed by id
		"tracked": now,                        // cairn runs it
		"gone":    now,                        // archived
		"fresh":   now.Add(-time.Hour),        // codex in /b, older than its process
		"wrapped": now.Add(-5 * time.Minute),  // cairn's wrapper died, the tool runs
	}
	cs := []conv.Conversation{
		{ID: "hand", Tool: "claude", Cwd: "/a"},
		{ID: "old", Tool: "claude", Cwd: "/a/"},
		{ID: "resumed", Tool: "claude", NativeID: "n-1", Cwd: "/a"},
		{ID: "tracked", Tool: "claude", Cwd: "/a"},
		{ID: "gone", Tool: "claude", Cwd: "/c", State: conv.StateArchived},
		{ID: "fresh", Tool: "codex", Cwd: "/b"},
		{ID: "wrapped", Tool: "codex", Cwd: "/d"},
	}
	procs := []ToolProc{
		{PID: 50, Tool: "claude", Cwd: "/a", Start: now.Add(-time.Hour)},
		{PID: 10, Tool: "claude", Cwd: "/a", Args: []string{"--resume", "n-1"}},
		{PID: 20, Tool: "claude", Cwd: "/a", Conv: "tracked"},
		{PID: 30, Tool: "claude", Cwd: "/c"},
		{PID: 40, Tool: "codex", Cwd: "/b", Start: now.Add(-time.Minute)},
		{PID: 41, PPID: 40, Tool: "codex", Cwd: "/b"}, // the binary its launcher runs
		{PID: 60, Tool: "codex", Cwd: "/d", Conv: "wrapped"},
		{PID: 70, Tool: "claude", Cwd: "/a", Conv: "not-a-record"},
	}
	tracked := func(c conv.Conversation) bool { return c.ID == "tracked" }
	got := ObserveProcs(cs, tracked, procs, func(c conv.Conversation) time.Time { return at[c.ID] }, now)
	want := map[string]string{"hand": conv.StateWorking, "resumed": conv.StateIdle, "wrapped": conv.StateIdle}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
