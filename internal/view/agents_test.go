package view

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

func writeTestFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadAgentsStatusStoppedWhenLockDead(t *testing.T) {
	e := testEnv(t)
	s := AgentStore(e.Dirs, e.Root)
	now := time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC)
	for _, c := range []conv.Conversation{
		{ID: "01DEAD", Tool: "fake", State: conv.StateWorking, Risk: true, LastActivityAt: now},
		{ID: "01LIVE", Tool: "fake", State: conv.StateWaiting, Name: "live", WaitingReason: "permission", LastActivityAt: now},
	} {
		if err := s.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	rel, err := s.AcquireLock("fake", "cairn-01LIVE")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rel)
	st, err := ReadAgentsStatus(s, false)
	if err != nil {
		t.Fatal(err)
	}
	if st.Counts[conv.StateStopped] != 1 || st.Counts[conv.StateWorking] != 0 || st.Counts[conv.StateWaiting] != 1 {
		t.Fatalf("counts %v: a working record whose lock is dead counts as stopped", st.Counts)
	}
	if len(st.Risky) != 0 {
		t.Fatalf("risky %+v: a stopped conversation is not risky", st.Risky)
	}
	if len(st.Waiting) != 1 || st.Waiting[0].ID != "01LIVE" || st.Waiting[0].Reason != "permission" {
		t.Fatalf("waiting %+v", st.Waiting)
	}
	if got := st.Badge(); got != "1 waiting" {
		t.Fatalf("badge %q", got)
	}
	if st.Total() != 2 {
		t.Fatalf("total %d", st.Total())
	}
}

func TestConversationsPaneFromBinding(t *testing.T) {
	e := testEnv(t)
	p := workspace.Project{ID: "demo", Root: e.Dirs.Home, Windows: []workspace.Window{{Key: "main"}}}
	key := p.AddAgentPane("01BOUND")
	b, err := workspace.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(e.Dirs.Config, "projects", "demo.toml"), string(b))
	s := AgentStore(e.Dirs, e.Root)
	// Both records carry a stale pane: the bindings decide.
	for _, c := range []conv.Conversation{
		{ID: "01BOUND", Tool: "fake", Project: "demo", Pane: "demo/old/7", State: conv.StateIdle},
		{ID: "01FREE", Tool: "fake", Project: "demo", Pane: "demo/old/8", State: conv.StateIdle},
	} {
		if err := s.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := Conversations(e, conv.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	panes := map[string]string{}
	for _, r := range rows {
		panes[r.ID] = r.Pane
		if r.Tags == nil {
			t.Fatalf("%s: tags must encode as [], not null", r.ID)
		}
	}
	if panes["01BOUND"] != key || panes["01FREE"] != "" {
		t.Fatalf("panes %v, want 01BOUND at %s and 01FREE unbound", panes, key)
	}
	w, err := LoadWorkspace(e)
	if err != nil {
		t.Fatal(err)
	}
	if bp, k, ok := BindingOf(w, "01BOUND"); !ok || bp.ID != "demo" || k != key {
		t.Fatalf("binding %v %q %v", bp.ID, k, ok)
	}
}

func TestUsageBadBy(t *testing.T) {
	_, err := Usage(context.Background(), testEnv(t), "day")
	if err == nil || err.Error() != `--by must be tool, project or task, not "day"` {
		t.Fatalf("got %v", err)
	}
}

func TestQuoteArgv(t *testing.T) {
	if got, want := QuoteArgv([]string{"git", "commit", "-m", "a b", "", "x;y"}), `git commit -m "a b" "" "x;y"`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
