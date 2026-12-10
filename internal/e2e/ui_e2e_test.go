//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

// capture is the visible text of the ui session's pane.
func (e *env) capture() string {
	e.t.Helper()
	return e.tmux("capture-pane", "-p", "-t", "ui")
}

// waitPane waits until the pane shows every one of subs and none of nots.
func (e *env) waitPane(what string, subs []string, nots ...string) string {
	e.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var s string
	for time.Now().Before(deadline) {
		s = e.capture()
		ok := true
		for _, sub := range subs {
			ok = ok && strings.Contains(s, sub)
		}
		for _, not := range nots {
			ok = ok && !strings.Contains(s, not)
		}
		if ok {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for %s; pane:\n%s", what, s)
	return ""
}

// titleRow is the screen title row of the TUI (row 3).
func titleRow(pane string) string {
	rows := strings.Split(pane, "\n")
	if len(rows) < 3 {
		return ""
	}
	return strings.TrimSpace(rows[2])
}

func TestUINavigateAndFilter(t *testing.T) {
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	e.cairn("project", "add", "demo", "--root", e.root, "--template", "dev")
	e.cairn("project", "add", "zeta", "--root", e.root, "--template", "dev")

	// cairn ui runs in a pane of the private server; its environment names
	// that server (CAIRN_TMUX_SOCKET, TMUX_TMPDIR) and the temp home.
	e.tmux("new-session", "-d", "-s", "ui", "-x", "120", "-y", "40")
	e.tmux("send-keys", "-t", "ui", "TERM=xterm-256color "+binPath+" ui", "Enter")
	e.waitPane("the Workspaces screen", []string{"Workspaces", "demo", "zeta", "One project is one tmux session"})
	if got := strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")); got != "1" {
		t.Fatalf("TUI not on the alternate screen: %q", got)
	}

	e.tmux("send-keys", "-t", "ui", "2")
	pane := e.waitPane("the Tasks screen", []string{"No tasks. Start one"})
	if row := titleRow(pane); !strings.HasPrefix(row, "Tasks") {
		t.Fatalf("title row %q, want Tasks", row)
	}

	e.tmux("send-keys", "-t", "ui", "1", "/", "d", "e", "m", "Enter")
	pane = e.waitPane("the filtered list", []string{"demo"}, "zeta")
	if row := titleRow(pane); !strings.HasPrefix(row, "Workspaces") {
		t.Fatalf("title row %q, want Workspaces", row)
	}

	e.tmux("send-keys", "-t", "ui", "q")
	waitFor(t, "the TUI to leave the alternate screen", func() bool {
		return strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")) == "0"
	})
	waitFor(t, "the shell to be back", func() bool {
		cmd := strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{pane_current_command}"))
		return cmd != "cairn" && !strings.Contains(e.capture(), "One project is one tmux session")
	})
	// The shell takes input again.
	e.tmux("send-keys", "-t", "ui", "echo back-$((40+2))", "Enter")
	e.waitPane("the shell's answer", []string{"back-42"})

	assertDefaultUntouched(t, before, hadDefault)
}
