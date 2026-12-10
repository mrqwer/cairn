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

// startUI runs cairn ui in a pane of the private server with the extra
// environment env (NAME=value words), on the Workspaces screen with demo.
func (e *env) startUI(env string) {
	e.t.Helper()
	e.tmux("new-session", "-d", "-s", "ui", "-x", "120", "-y", "40")
	e.tmux("send-keys", "-t", "ui", env+" TERM=xterm-256color "+binPath+" ui", "Enter")
	e.waitPane("the Workspaces screen", []string{"Workspaces", "demo", "One project is one tmux session"})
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

	// p runs cairn plan demo in the background: the log shows the command,
	// its output and the exit word.
	e.tmux("send-keys", "-t", "ui", "p")
	e.waitPane("the plan in the command log", []string{"$ cairn plan demo", "exit 0: done"})

	// e hands the terminal to cairn project edit demo: the editor's
	// question is on the main screen, its answer is typed there, then a key
	// brings the TUI back.
	e.tmux("send-keys", "-t", "ui", "e")
	e.waitPane("the editor's question", []string{"edit?"}, "One project is one tmux session")
	if got := strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")); got != "0" {
		t.Fatalf("handoff still on the alternate screen: %q", got)
	}
	e.tmux("send-keys", "-t", "ui", "y", "Enter")
	e.waitPane("the key prompt", []string{"Press any key to return"})
	e.tmux("send-keys", "-t", "ui", "x")
	e.waitPane("the TUI frame back", []string{"One project is one tmux session", "$ cairn project edit demo", "exit 0: done"})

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

	// o replaces the TUI with cairn open demo: the popup would close; here
	// the pane shows what open printed and the TUI is gone.
	e.tmux("send-keys", "-t", "ui", "o")
	waitFor(t, "the TUI to leave the alternate screen", func() bool {
		return strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{alternate_on}")) == "0"
	})
	// open started the session; switching fails here only because the
	// test's session has no client attached.
	e.waitPane("cairn open's output", []string{"✓ demo: session demo"}, "One project is one tmux session")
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
	e.waitPane("the editor's question", []string{"edit?"}, "One project is one tmux session")
	e.tmux("send-keys", "-t", "ui", "C-c") // the terminal's SIGINT to the foreground group
	time.Sleep(300 * time.Millisecond)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("cairn ui is gone after Ctrl-C in the editor: %v", err)
	}
	e.tmux("send-keys", "-t", "ui", "ok", "Enter")
	e.waitPane("the editor's end and the key prompt", []string{"got ok", "Press any key to return"})
	e.tmux("send-keys", "-t", "ui", "x")
	e.waitPane("the TUI frame back", []string{"One project is one tmux session", "$ cairn project edit demo"})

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
	e.waitPane("the editor's question", []string{"edit?"}, "One project is one tmux session")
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
