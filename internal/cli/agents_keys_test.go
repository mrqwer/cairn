package cli

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
)

// TestAgentKeysAllowlist: an allowed key reaches the pane; anything else
// (a key outside the list, a second key, a tmux command smuggled after a
// key) is refused before tmux runs.
func TestAgentKeysAllowlist(t *testing.T) {
	_, keys := sendable(t, "kk", conv.StateIdle, "claude_input.txt")
	if out, err := runHost(t, "", "agent", "keys", "kk", "Enter"); err != nil || !strings.Contains(out, "sent Enter to kk") {
		t.Fatalf("%v %s", err, out)
	}
	if len(*keys) != 1 || (*keys)[0] != "Enter" {
		t.Fatalf("keys %q", *keys)
	}
	for _, bad := range []string{"C-d", "q", "Enter;kill-server", "enter", "", "-t", "Enter Enter", "Space", "10"} {
		if out, err := runHost(t, "", "agent", "keys", "kk", bad); err == nil {
			t.Errorf("%q sent: %s", bad, out)
		}
	}
	if out, err := runHost(t, "", "agent", "keys", "kk", "Enter", "Escape"); err == nil {
		t.Errorf("two keys sent: %s", out)
	}
	if len(*keys) != 1 {
		t.Fatalf("a refused key reached the pane: %q", *keys)
	}
	for _, k := range []string{"1", "9", "Escape", "Up", "Down", "Tab", "BTab", "C-c"} {
		if _, err := runHost(t, "", "agent", "keys", "kk", k); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
}

// TestAgentKeysNoPane: a conversation without a live pane is an
// ErrChanged refusal (exit 3), nothing sent.
func TestAgentKeysNoPane(t *testing.T) {
	dir, _ := wsTestEnv(t)
	putLive(t, testStore(dir), conv.Conversation{ID: "01JA00000000000000000000NP", Tool: "claude", Name: "np", State: conv.StateIdle, StateSource: "hook"}, false)
	keys := usePane(t, "claude_input.txt")
	out, err := runHost(t, "", "agent", "keys", "np", "Enter")
	if exitOf(err) != exitChanged || !strings.Contains(out, "no live pane") {
		t.Fatalf("%v %s", err, out)
	}
	if len(*keys) != 0 {
		t.Fatalf("keys %q", *keys)
	}
}
