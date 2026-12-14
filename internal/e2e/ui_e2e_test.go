//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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

// uiMark is on every TUI frame (the footer's help key), never on the
// shell's or a handed-off child's screen.
const uiMark = "? help"

// titleRow is the screen named on the TUI's top strip, after "cairn › ";
// "Home" on the home view.
func titleRow(pane string) string {
	_, after, ok := strings.Cut(strings.Split(pane, "\n")[0], "› ")
	if !ok {
		return "Home"
	}
	return strings.TrimSpace(after)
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
	pane := e.waitPane("the home view", []string{"demo", "zeta", uiMark})
	if row := titleRow(pane); row != "Home" {
		t.Fatalf("title row %q, want Home", row)
	}
	if got := strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")); got != "1" {
		t.Fatalf("TUI not on the alternate screen: %q", got)
	}

	e.tmux("send-keys", "-t", "ui", "g", "t")
	pane = e.waitPane("the Tasks screen", []string{"No tasks. Start one"})
	if row := titleRow(pane); !strings.HasPrefix(row, "Tasks") {
		t.Fatalf("title row %q, want Tasks", row)
	}

	// q goes back home; typing filters it.
	e.tmux("send-keys", "-t", "ui", "q", "/", "d", "e", "m")
	pane = e.waitPane("the filtered list", []string{"demo", "/dem"}, "zeta")
	if row := titleRow(pane); row != "Home" {
		t.Fatalf("title row %q, want Home", row)
	}

	e.tmux("send-keys", "-t", "ui", "Escape")
	e.waitPane("the filter cleared", []string{"demo", "zeta"})
	e.tmux("send-keys", "-t", "ui", "q")
	waitFor(t, "the TUI to leave the alternate screen", func() bool {
		return strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")) == "0"
	})
	waitFor(t, "the shell to be back", func() bool {
		cmd := strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{pane_current_command}"))
		return cmd != "cairn" && !strings.Contains(e.capture(), uiMark)
	})
	// The shell takes input again.
	e.tmux("send-keys", "-t", "ui", "echo back-$((40+2))", "Enter")
	e.waitPane("the shell's answer", []string{"back-42"})

	assertDefaultUntouched(t, before, hadDefault)
}

// startUI runs cairn ui in a pane of the private server with the extra
// environment env (NAME=value words), on the home view with demo.
func (e *env) startUI(env string) {
	e.t.Helper()
	e.tmux("new-session", "-d", "-s", "ui", "-x", "120", "-y", "40")
	e.tmux("send-keys", "-t", "ui", env+" TERM=xterm-256color "+binPath+" ui", "Enter")
	e.waitPane("the home view", []string{"demo", uiMark})
}

func TestUIRunPlanAndHandoff(t *testing.T) {
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	e.cairn("project", "add", "demo", "--root", e.root, "--template", "dev")
	// The editor asks a question on the terminal and waits for the answer.
	editor := filepath.Join(e.home, "editor.sh")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\nprintf 'edit?\\n'\nread ans\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.startUI("VISUAL= EDITOR=" + editor)

	// The palette's "plan · demo" runs cairn sync demo --plan in the background:
	// the log (L) shows the command, its output and the exit word.
	e.tmux("send-keys", "-t", "ui", "L", ":", "plan demo", "Enter")
	e.waitPane("the plan in the command log", []string{"$ cairn sync demo --plan", "exit 0: done"})

	// e hands the terminal to cairn project edit demo: the editor's
	// question is on the main screen, its answer is typed there, then a key
	// brings the TUI back.
	e.tmux("send-keys", "-t", "ui", "e")
	e.waitPane("the editor's question", []string{"edit?"}, uiMark)
	if got := strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")); got != "0" {
		t.Fatalf("handoff still on the alternate screen: %q", got)
	}
	e.tmux("send-keys", "-t", "ui", "y", "Enter")
	e.waitPane("the key prompt", []string{"Press any key to return"})
	e.tmux("send-keys", "-t", "ui", "x")
	e.waitPane("the TUI frame back", []string{uiMark, "$ cairn project edit demo", "exit 0: done"})

	e.tmux("send-keys", "-t", "ui", "q")
	waitFor(t, "the TUI to leave the alternate screen", func() bool {
		return strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")) == "0"
	})
	assertDefaultUntouched(t, before, hadDefault)
}

func TestUIExecOpen(t *testing.T) {
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	e.cairn("project", "add", "demo", "--root", e.root, "--template", "dev")
	e.useSleepEditor("demo")
	e.startUI("")

	// Enter replaces the TUI with cairn open demo: the popup would close;
	// here the pane shows what open printed and the TUI is gone.
	e.tmux("send-keys", "-t", "ui", "Enter")
	waitFor(t, "the TUI to leave the alternate screen", func() bool {
		return strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")) == "0"
	})
	// open started the session; switching fails here only because the
	// test's session has no client attached.
	e.waitPane("cairn open's output", []string{"✓ demo: session demo"}, uiMark)
	waitFor(t, "the demo session to exist", func() bool {
		out, err := e.cmd("tmux", "-L", sock, "has-session", "-t", "demo")
		return err == nil && out == ""
	})
	assertDefaultUntouched(t, before, hadDefault)
}

// uiPID is the pid of cairn ui running in the ui pane (the shell's child).
func (e *env) uiPID() int {
	e.t.Helper()
	shell := strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{pane_pid}"))
	var pid int
	waitFor(e.t, "cairn ui to run in the pane", func() bool {
		b, err := os.ReadFile("/proc/" + shell + "/task/" + shell + "/children")
		f := strings.Fields(string(b))
		if err != nil || len(f) == 0 {
			return false
		}
		pid, err = strconv.Atoi(f[0])
		return err == nil
	})
	return pid
}

// intEditor is an editor that, like vim, ignores Ctrl-C: it asks, and
// ends only when a line is typed.
func (e *env) intEditor() string {
	e.t.Helper()
	editor := filepath.Join(e.home, "editor.sh")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\ntrap '' INT\nprintf 'edit?\\n'\nread ans\nprintf 'got %s\\n' \"$ans\"\n"), 0o755); err != nil {
		e.t.Fatal(err)
	}
	return editor
}

// Ctrl-C during a handoff is the child's: the TUI neither quits nor
// cancels, and comes back once the child ended and a key is pressed.
func TestUIHandoffCtrlCIsTheChilds(t *testing.T) {
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	e.cairn("project", "add", "demo", "--root", e.root, "--template", "dev")
	e.startUI("VISUAL= EDITOR=" + e.intEditor())
	pid := e.uiPID()

	e.tmux("send-keys", "-t", "ui", "e")
	e.waitPane("the editor's question", []string{"edit?"}, uiMark)
	e.tmux("send-keys", "-t", "ui", "C-c") // the terminal's SIGINT to the foreground group
	time.Sleep(300 * time.Millisecond)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("cairn ui is gone after Ctrl-C in the editor: %v", err)
	}
	e.tmux("send-keys", "-t", "ui", "ok", "Enter")
	e.waitPane("the editor's end and the key prompt", []string{"got ok", "Press any key to return"})
	e.tmux("send-keys", "-t", "ui", "x")
	e.waitPane("the TUI frame back", []string{uiMark})
	e.tmux("send-keys", "-t", "ui", "L")
	e.waitPane("the edit in the command log", []string{"$ cairn project edit demo"})

	e.tmux("send-keys", "-t", "ui", "q")
	waitFor(t, "the TUI to leave the alternate screen", func() bool {
		return strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")) == "0"
	})
	assertDefaultUntouched(t, before, hadDefault)
}

// SIGTERM during a handoff ends cairn ui with the terminal given back.
func TestUIHandoffSIGTERMRestores(t *testing.T) {
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	e.cairn("project", "add", "demo", "--root", e.root, "--template", "dev")
	e.startUI("VISUAL= EDITOR=" + e.intEditor())
	pid := e.uiPID()

	e.tmux("send-keys", "-t", "ui", "e")
	e.waitPane("the editor's question", []string{"edit?"}, uiMark)
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "cairn ui to end", func() bool { return syscall.Kill(pid, 0) != nil })
	if got := strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")); got != "0" {
		t.Fatalf("alternate screen left on: %q", got)
	}
	// The handoff child and its editor got the signal too (SIGKILL if they
	// went on): nothing of the UI's process group is left on the terminal,
	// and the shell is back, cooked, and answers the first line typed.
	waitFor(t, "the handoff child and editor to end", func() bool { return len(groupMembers(pid)) == 0 })
	e.tmux("send-keys", "-t", "ui", "echo back-$((40+2))", "Enter")
	e.waitPane("the shell's answer", []string{"back-42"})
	assertDefaultUntouched(t, before, hadDefault)
}

// groupMembers are the live processes of process group pgrp.
func groupMembers(pgrp int) []int {
	ents, _ := os.ReadDir("/proc")
	var out []int
	for _, en := range ents {
		pid, err := strconv.Atoi(en.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + en.Name() + "/stat")
		if err != nil {
			continue
		}
		i := strings.LastIndexByte(string(b), ')')
		f := strings.Fields(string(b[i+1:]))
		if len(f) > 2 && f[0] != "Z" && f[2] == strconv.Itoa(pgrp) {
			out = append(out, pid)
		}
	}
	return out
}
