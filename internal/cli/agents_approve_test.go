package cli

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/approval"
	"github.com/mrqwer/cairn/internal/agents/conv"
)

// screenPane is a fixture pane: a fixed screen, keys recorded.
type screenPane struct {
	screen string
	keys   *[]string
}

func (p screenPane) Capture(context.Context) (string, error) { return p.screen, nil }
func (p screenPane) Keys(_ context.Context, keys ...string) error {
	*p.keys = append(*p.keys, strings.Join(keys, " "))
	return nil
}
func (p screenPane) Line(_ context.Context, text string) error {
	*p.keys = append(*p.keys, "line:"+text)
	return nil
}

// usePane makes every live pane show the approval fixture screen file and
// returns the keys sent to it.
func usePane(t *testing.T, file string) *[]string {
	t.Helper()
	b, err := os.ReadFile("../agents/approval/testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	keys := &[]string{}
	old := approvalPane
	t.Cleanup(func() { approvalPane = old })
	approvalPane = func(string, string) approval.Pane { return screenPane{screen: string(b), keys: keys} }
	return keys
}

// permissionPrompt (a JSON golden setup) makes the waiting conversation
// wait on a Bash permission prompt shown in a live pane.
func permissionPrompt(t *testing.T, f *jsonFix) {
	t.Helper()
	waitOnPrompt(t, f.dir, f.fd, jsonConvWaiting, "rm -rf build")
	usePane(t, "claude_bash_plain.txt")
}

// waitOnPrompt records id as waiting for permission on a Bash call with
// summary, in a live pane %9.
func waitOnPrompt(t *testing.T, dir string, fd *fakeDriver, id, summary string) {
	t.Helper()
	if _, err := testStore(dir).Update(id, func(c *conv.Conversation) error {
		c.State, c.WaitingFor = conv.StateWaiting, conv.WaitingPermission
		c.PendingTool = &conv.PendingTool{Tool: "Bash", Summary: summary, At: c.LastActivityAt}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fd.sessions = append(fd.sessions, &fSession{id: "$9", name: "ask", key: "ask", windows: []*fWindow{{id: "@9", key: "ask/agent", name: "agent",
		panes: []*fPane{{id: "%9", key: "ask/agent/1", pid: 109, cmd: "claude", agent: id}}}}})
}

func TestApproveCLI(t *testing.T) {
	dir, fd := wsTestEnv(t)
	s := testStore(dir)
	id := "01JA0000000000000000000ASK"
	putLive(t, s, conv.Conversation{ID: id, Tool: "claude", Name: "ask", State: conv.StateWorking, StateSource: "hook"}, true)
	keys := usePane(t, "claude_bash_plain.txt")

	// Working, not waiting for permission: refused, exit 3, nothing sent.
	fd.sessions = nil
	if out, err := runHost(t, "", "agent", "approve", "ask", "--prompt", "0123456789abcdef"); exitOf(err) != exitChanged || !strings.Contains(out, "prompt changed — open it") {
		t.Fatalf("not waiting: %v %s", err, out)
	}
	waitOnPrompt(t, dir, fd, id, "rm -rf build")
	out := mustRun(t, "", "agent", "approve", "ask")
	fp := strings.Fields(out[strings.Index(out, "--prompt ")+len("--prompt "):])[0]
	for _, bad := range [][]string{
		{"agent", "approve", "ask", "--prompt", "0123456789abcdef"},
		{"agent", "deny", "ask", "--prompt", "0123456789abcdef"},
		{"agent", "send", "ask", "--", "1"}, // waiting for permission, not input
	} {
		if out, err := runHost(t, "", bad...); exitOf(err) != exitChanged {
			t.Fatalf("%v: %v %s", bad, err, out)
		}
	}
	// The hook recorded another command: refused with the right fp.
	waitOnPrompt(t, dir, fd, id, "rm -rf /")
	if out, err := runHost(t, "", "agent", "approve", "ask", "--prompt", fp); exitOf(err) != exitChanged {
		t.Fatalf("summary mismatch: %v %s", err, out)
	}
	if len(*keys) != 0 {
		t.Fatalf("keys sent on a refusal: %v", *keys)
	}
	waitOnPrompt(t, dir, fd, id, "rm -rf build")
	if out := mustRun(t, "", "agent", "approve", "ask", "--prompt", fp); !strings.Contains(out, "approved claude in ask: rm -rf build") {
		t.Fatalf("approve: %s", out)
	}
	// The fixture screen still shows the prompt: answering it again is
	// refused (it was just answered), so 1 is pressed once.
	if out, err := runHost(t, "", "agent", "deny", "ask", "--prompt", fp); exitOf(err) != exitChanged {
		t.Fatalf("second answer: %v %s", err, out)
	}
	if strings.Join(*keys, ",") != "1" {
		t.Fatalf("keys %v", *keys)
	}
	hist := mustRun(t, "", "history", "--json")
	if !strings.Contains(hist, `"agent.approve"`) {
		t.Fatalf("history %s", hist)
	}
	if out, err := runHost(t, "", "undo"); err != nil || strings.Contains(out, "agent.approve") {
		t.Fatalf("bare undo picked the approval: %v %s", err, out)
	}
}

func TestApproveRefusesToolWithoutTable(t *testing.T) {
	dir, fd := wsTestEnv(t)
	id := "01JA0000000000000000000AGY"
	putLive(t, testStore(dir), conv.Conversation{ID: id, Tool: "agy", Name: "ag", State: conv.StateWaiting, StateSource: "hook"}, true)
	waitOnPrompt(t, dir, fd, id, "x")
	keys := usePane(t, "claude_bash_plain.txt")
	out, err := runHost(t, "", "agent", "approve", "ag", "--prompt", "0123456789abcdef")
	if err == nil || !strings.Contains(err.Error(), "no [approval] table") || len(*keys) != 0 {
		t.Fatalf("%v %s %v", err, out, *keys)
	}
}

func TestSendCLI(t *testing.T) {
	dir, fd := wsTestEnv(t)
	id := "01JA0000000000000000000REP"
	putLive(t, testStore(dir), conv.Conversation{ID: id, Tool: "claude", Name: "rep", State: conv.StateIdle, StateSource: "hook"}, true)
	waitOnPrompt(t, dir, fd, id, "")
	if _, err := testStore(dir).Update(id, func(c *conv.Conversation) error { c.State, c.WaitingFor = conv.StateIdle, ""; return nil }); err != nil {
		t.Fatal(err)
	}
	keys := usePane(t, "claude_input.txt")
	if out := mustRun(t, "", "agent", "send", "rep", "--", "go", "on;"); !strings.Contains(out, "sent to rep") {
		t.Fatal(out)
	}
	if strings.Join(*keys, ",") != "line:go on;" {
		t.Fatalf("keys %v", *keys)
	}
	if hist := mustRun(t, "", "history", "--json"); strings.Contains(hist, "go on") || !strings.Contains(hist, `"agent.send"`) {
		t.Fatalf("history %s", hist)
	}
}

func exitOf(err error) int {
	if ee, ok := err.(*ExitError); ok {
		return ee.Code
	}
	if err == nil {
		return 0
	}
	return 1
}
