package cli

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
)

const multiText = "line one\n\tline \"two\"; ünï\n"

// sendable records conversation id named name in a live pane %9 with the
// given state (waiting: on input), and makes the pane show file.
func sendable(t *testing.T, name, state, file string) (id string, keys *[]string) {
	t.Helper()
	dir, fd := wsTestEnv(t)
	id = "01JA0000000000000000000" + strings.ToUpper(name)
	putLive(t, testStore(dir), conv.Conversation{ID: id, Tool: "claude", Name: name, State: conv.StateIdle, StateSource: "hook"}, true)
	waitOnPrompt(t, dir, fd, id, "")
	if _, err := testStore(dir).Update(id, func(c *conv.Conversation) error {
		c.State, c.WaitingFor, c.PendingTool = state, "", nil
		if state == conv.StateWaiting {
			c.WaitingFor = conv.WaitingInput
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return id, usePane(t, file)
}

// TestSendStdinMultiline: --stdin pastes the whole text verbatim (the
// pane pastes and presses Enter once); history keeps no text.
func TestSendStdinMultiline(t *testing.T) {
	_, keys := sendable(t, "rep", conv.StateIdle, "claude_input.txt")
	if out, err := runHost(t, multiText, "agent", "send", "rep", "--stdin"); err != nil || !strings.Contains(out, "sent to rep") {
		t.Fatalf("%v %s", err, out)
	}
	if len(*keys) != 1 || (*keys)[0] != "paste:"+multiText {
		t.Fatalf("keys %q", *keys)
	}
	hist := mustRun(t, "", "history", "--json")
	if strings.Contains(hist, "line one") || !strings.Contains(hist, `"agent.send"`) {
		t.Fatalf("history %s", hist)
	}
}

// TestSendStdinRefusals: bad text, text with arguments, and no text are
// refused before anything is sent.
func TestSendStdinRefusals(t *testing.T) {
	_, keys := sendable(t, "bad", conv.StateIdle, "claude_input.txt")
	for _, tc := range []struct {
		stdin string
		args  []string
	}{
		{"", []string{"agent", "send", "bad", "--stdin"}},
		{" \n\t\n", []string{"agent", "send", "bad", "--stdin"}},
		{"a\x1b[31mb", []string{"agent", "send", "bad", "--stdin"}},
		{strings.Repeat("x", 32<<10+1), []string{"agent", "send", "bad", "--stdin"}},
		{"x", []string{"agent", "send", "bad", "--stdin", "--", "more"}},
		// Over the limit with CRLFs: never cut to the first 32 KiB.
		{strings.Repeat("ab\r\n", (32<<10+100)/4), []string{"agent", "send", "bad", "--stdin"}},
	} {
		if out, err := runHost(t, tc.stdin, tc.args...); err == nil {
			t.Errorf("%q %v: sent: %s", tc.stdin[:min(len(tc.stdin), 20)], tc.args, out)
		}
	}
	if len(*keys) != 0 {
		t.Fatalf("keys %q", *keys)
	}
}

// TestSendRefusesOnPermissionPrompt: a permission prompt on screen the
// record has not caught yet (the state still says working) refuses the
// send with exit 3: the text or its Enter could answer the prompt.
func TestSendRefusesOnPermissionPrompt(t *testing.T) {
	for _, state := range []string{conv.StateWorking, conv.StateIdle} {
		t.Run(state, func(t *testing.T) {
			_, keys := sendable(t, "perm", state, "claude_bash_plain.txt")
			for _, args := range [][]string{{"agent", "send", "perm", "--stdin"}, {"agent", "send", "perm", "--", "1"}} {
				if out, err := runHost(t, multiText, args...); exitOf(err) != exitChanged || !strings.Contains(out, "permission prompt is on screen") {
					t.Fatalf("%v: %v %s", args, err, out)
				}
			}
			if len(*keys) != 0 {
				t.Fatalf("keys %q", *keys)
			}
		})
	}
}

// TestSendAllowedWhileWorking: claude and codex queue what is typed
// during a turn, so a working conversation whose input prompt shows takes
// a send (both forms).
func TestSendAllowedWhileWorking(t *testing.T) {
	_, keys := sendable(t, "busy", conv.StateWorking, "claude_input.txt")
	if out, err := runHost(t, multiText, "agent", "send", "busy", "--stdin"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if out, err := runHost(t, "", "agent", "send", "busy", "--", "and", "then"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if strings.Join(*keys, "|") != "paste:"+multiText+"|line:and then" {
		t.Fatalf("keys %q", *keys)
	}
}

// TestSendRefusesStates: a conversation waiting on a permission prompt,
// or not running (done, stopped), is refused whatever the pane shows.
func TestSendRefusesStates(t *testing.T) {
	for _, state := range []string{conv.StateDone, conv.StateStopped} {
		t.Run(state, func(t *testing.T) {
			_, keys := sendable(t, "st", state, "claude_input.txt")
			if out, err := runHost(t, "hi", "agent", "send", "st", "--stdin"); exitOf(err) != exitChanged || !strings.Contains(out, "not running") {
				t.Fatalf("%v %s", err, out)
			}
			if len(*keys) != 0 {
				t.Fatalf("keys %q", *keys)
			}
		})
	}
}
