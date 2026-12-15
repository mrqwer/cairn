//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// askyScript is a fake tool: in mode "approve" it shows a claude
// permission prompt, records the first key it gets (single-key input) and
// prints the call's output (the prompt leaves);
// in mode "send" it shows claude's input box and records one typed line.
const askyScript = `#!/bin/sh
d=ASKY_DIR
mode=$(cat "$d/mode")
if [ "$mode" = send ]; then
  cat "$d/input.txt"
  : > "$d/shown"
  IFS= read -r line
  printf '%s' "$line" > "$d/got.tmp"
else
  stty -icanon -echo min 1
  cat "$d/prompt.txt"
  : > "$d/shown"
  dd bs=1 count=1 of="$d/got.tmp" 2>/dev/null
  printf '\n● Bash(rm -rf build)\n  ⎿ done\n'
fi
mv "$d/got.tmp" "$d/got"
rm -f "$d/shown"
sleep 60
`

// TestApproveAndSendKeys drives the built binary against real panes on the
// private tmux server: approve with a stale fingerprint sends nothing and
// exits 3; approve with the shown fingerprint presses exactly "1"; the
// approval is recorded and cannot be undone; send types one line (ending
// in ";", which tmux would otherwise read as a separator) and Enter.
func TestApproveAndSendKeys(t *testing.T) {
	e := newEnv(t)
	before, had := defaultSessions()
	d := t.TempDir()
	for name, src := range map[string]string{"prompt.txt": "claude_bash_plain.txt", "input.txt": "claude_input.txt"} {
		b, err := os.ReadFile(filepath.Join("..", "agents", "approval", "testdata", src))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tool := filepath.Join(d, "asky")
	if err := os.WriteFile(tool, []byte(strings.Replace(askyScript, `d=ASKY_DIR`, `d='`+d+`'`, 1)), 0o755); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	claude, err := os.ReadFile(filepath.Join("..", "agents", "adapter", "builtin", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	approvalTable := string(claude[strings.Index(string(claude), "[approval]"):])
	approvalTable = approvalTable[:strings.Index(approvalTable, "\n# Several")]
	adapterFile := filepath.Join(e.home, "config/cairn/tools/asky.toml")
	if err := os.MkdirAll(filepath.Dir(adapterFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adapterFile, []byte(`name = "asky"
binary = "asky"

[capabilities]
preassign_id = true
resume_by_id = true
hooks = "settings-file"

[commands]
start = ["`+tool+`", "{id}"]
resume = ["`+tool+`", "{native_id}"]

[hooks]
flag = "--settings"
format = "claude-settings@1"

[hooks.events]
PreToolUse = "tool"
Notification = "waiting"
Stop = "idle"

`+approvalTable+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exists := func(n string) bool { _, err := os.Stat(filepath.Join(d, n)); return err == nil }
	event := func(id, kind, stdin string) {
		t.Helper()
		out, err := e.cmd("sh", "-c", `printf '%s' "$1" | "$0" event --conversation "$2" --kind "$3" --stdin-json`, binPath, stdin, id, kind)
		if err != nil {
			t.Fatalf("event: %v %s", err, out)
		}
	}
	convID := func(name string) string {
		for _, l := range strings.Split(e.cairn("agents", "ls", "--ids"), "\n") {
			if f := strings.Fields(l); len(f) > 2 && f[1] == name {
				return f[0]
			}
		}
		t.Fatalf("no conversation %s", name)
		return ""
	}

	e.cairn("project", "add", "demo", "--root", e.root)
	e.cairn("up")

	// Approve.
	if err := os.WriteFile(filepath.Join(d, "mode"), []byte("approve"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.cairn("agents", "new", "asky", "--project", "demo", "--name", "ask", "--now")
	waitFor(t, "the prompt", func() bool { return exists("shown") })
	id := convID("ask")
	event(id, "tool", `{"tool_name":"Bash","tool_input":{"command":"rm -rf build"}}`)
	event(id, "waiting", `{"message":"Claude needs your permission to use Bash","notification_type":"permission_prompt"}`)
	var shown struct {
		FP, Command string
		Approve     []string
	}
	waitFor(t, "the prompt on screen", func() bool {
		out, err := e.cmd(binPath, "agent", "approve", "ask", "--json")
		return err == nil && json.Unmarshal([]byte(out), &shown) == nil && shown.FP != ""
	})
	if !strings.HasPrefix(shown.Command, "rm -rf build") || strings.Join(shown.Approve, " ") != "cairn agent approve "+id+" --prompt "+shown.FP {
		t.Fatalf("shown %+v", shown)
	}
	out, err := e.cmd(binPath, "agent", "approve", "ask", "--prompt", "0123456789abcdef")
	if code := exitCode(err); code != 3 || !strings.Contains(out, "prompt changed — open it") {
		t.Fatalf("stale fp: exit %d\n%s", code, out)
	}
	time.Sleep(300 * time.Millisecond)
	if exists("got") {
		t.Fatal("a key was sent on a stale fingerprint")
	}
	contains(t, e.cairn("agent", "approve", "ask", "--prompt", shown.FP), "approved asky in ask: rm -rf build")
	waitFor(t, "the key", func() bool { return exists("got") })
	if b, _ := os.ReadFile(filepath.Join(d, "got")); string(b) != "1" {
		t.Fatalf("tool got %q", b)
	}
	var hist struct {
		Events []struct{ ID, Kind string }
	}
	if err := json.Unmarshal([]byte(e.cairn("history", "--json", "-n", "1")), &hist); err != nil || len(hist.Events) != 1 || hist.Events[0].Kind != "agent.approve" {
		t.Fatalf("history: %v %+v", err, hist)
	}
	if out, err := e.cmd(binPath, "undo", hist.Events[0].ID); err == nil || !strings.Contains(out, "not undoable") {
		t.Fatalf("undo of an approval: %v\n%s", err, out)
	}

	// Send.
	if err := os.WriteFile(filepath.Join(d, "mode"), []byte("send"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(d, "got"))
	e.cairn("agents", "new", "asky", "--project", "demo", "--name", "rep", "--now")
	waitFor(t, "the input box", func() bool { return exists("shown") })
	rid := convID("rep")
	if out, err := e.cmd(binPath, "agent", "send", "rep", "--", "too", "early"); exitCode(err) != 3 {
		t.Fatalf("send while starting: %v\n%s", err, out)
	}
	event(rid, "idle", `{}`)
	contains(t, e.cairn("agent", "send", "rep", "--", "fix it; then", "test;"), "sent to rep")
	waitFor(t, "the line", func() bool { return exists("got") })
	if b, _ := os.ReadFile(filepath.Join(d, "got")); string(b) != "fix it; then test;" {
		t.Fatalf("tool got %q", b)
	}
	assertDefaultUntouched(t, before, had)
}

func exitCode(err error) int {
	if ee, ok := err.(interface{ ExitCode() int }); ok {
		return ee.ExitCode()
	}
	if err == nil {
		return 0
	}
	return -1
}
