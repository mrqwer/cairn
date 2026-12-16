//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/testtool"
)

// TestAgentsForkJumpWatch drives the built binary: a conversation runs once
// in a pane, is forked with the tool's fork command, jump selects its pane,
// and watch sends one notification through a fake notify-send when a
// conversation finishes. The tool and notify-send are fakes; tmux is the
// private server.
func TestAgentsForkJumpWatch(t *testing.T) {
	e := newEnv(t)
	before, had := defaultSessions()

	// Fakes: the notifiers first on PATH (notify-send; terminal-notifier
	// and osascript on macOS), and a tool with a native fork.
	fakes := t.TempDir()
	notifyLog := filepath.Join(fakes, "notify-send.log")
	script := "#!/bin/sh\nprintf '%s|' \"$@\" | tr '\\n' '~' >> '" + notifyLog + "'\necho >> '" + notifyLog + "'\n"
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, n := range []string{"notify-send", "terminal-notifier", "osascript"} {
		if err := os.WriteFile(filepath.Join(fakes, n), []byte(script), 0o755); err != nil { //nolint:gosec // test executable
			t.Fatal(err)
		}
		if p, err := exec.LookPath(n); err != nil || p != filepath.Join(fakes, n) {
			t.Fatalf("the fake %s is not first on PATH (%q, %v): a real notification would be sent", n, p, err)
		}
	}
	tool := testtool.Write(t, fakes, testtool.Spec{Name: "forky"})
	adapterFile := filepath.Join(e.home, "config/cairn/tools/forky.toml")
	if err := os.MkdirAll(filepath.Dir(adapterFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adapterFile, []byte(`name = "forky"
binary = "forky"

[capabilities]
preassign_id = true
resume_by_id = true
fork = true
hooks = "none"

[commands]
start = ["`+tool+`", "start", "{id}"]
resume = ["`+tool+`", "resume", "{native_id}"]
fork = ["`+tool+`", "fork", "{id}", "{new_id}"]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	toolCalls := func() string { b, _ := os.ReadFile(filepath.Join(fakes, "forky.log")); return string(b) }

	e.cairn("project", "add", "demo", "--root", e.root)
	e.cairn("up")
	e.cairn("agents", "new", "forky", "--project", "demo", "--name", "one", "--now")
	waitFor(t, "the first start", func() bool { return strings.Contains(toolCalls(), "ARGV:\n  start\n") })
	waitFor(t, "the launch to be recorded", func() bool {
		return strings.Contains(e.cairn("agents", "ls", "--json"), `"state": "stopped"`)
	})

	// Fork.
	e.cairn("agents", "fork", "one", "--name", "two", "--now")
	waitFor(t, "the fork command", func() bool { return strings.Contains(toolCalls(), "ARGV:\n  fork\n") })
	contains(t, e.cairn("agents", "ls", "--json"), `"forked_from"`)
	if calls := toolCalls(); strings.Count(calls, "ARGV:\n  fork\n") != 1 {
		t.Fatalf("tool calls:\n%s", calls)
	}

	// Jump: the pane of one becomes the active pane of the active window.
	e.tmux("select-window", "-t", "=demo:^")
	jumpOut := e.cairn("agents", "jump", "one")
	contains(t, jumpOut, "attach with")
	active := ""
	for _, l := range strings.Split(e.tmux("list-panes", "-s", "-t", "=demo", "-F", "#{window_active}#{pane_active} #{@cairn_p}"), "\n") {
		if k, ok := strings.CutPrefix(l, "11 "); ok {
			active = k
		}
	}
	if !strings.HasPrefix(active, "demo/agent-") || !strings.Contains(e.tmux("list-windows", "-t", "=demo", "-F", "#{window_active} #{@cairn_w}"), "1 demo/agent-") {
		t.Fatalf("active pane after jump: %q\n%s", active, e.tmux("list-windows", "-t", "=demo", "-F", "#{window_active} #{window_name}"))
	}

	// Watch: the first run only records; a conversation that finishes
	// afterwards notifies once.
	e.cairn("agents", "new", "forky", "--project", "demo", "--name", "three")
	e.cairn("agents", "watch", "--once")
	if b, err := os.ReadFile(notifyLog); err == nil && len(b) > 0 {
		t.Fatalf("the first watch notified: %s", b)
	}
	id := ""
	for _, l := range strings.Split(e.cairn("agents", "ls", "--ids"), "\n") {
		if f := strings.Fields(l); len(f) > 2 && f[1] == "three" {
			id = f[0]
		}
	}
	if id == "" {
		t.Fatal("conversation three not listed")
	}
	e.cairn("event", "--conversation", id, "--kind", "done")
	e.cairn("agents", "watch", "--once")
	e.cairn("agents", "watch", "--once")
	b, err := os.ReadFile(notifyLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "cairn: three finished") || !strings.Contains(lines[0], "cairn agent open "+id) {
		t.Fatalf("notifications: %q", lines)
	}

	contains(t, e.cairn("agents", "quota"), "forky: unknown")
	assertDefaultUntouched(t, before, had)
}
