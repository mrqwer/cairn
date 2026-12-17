//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/testtool"
)

// TestUIResumeOutsideTmux: spec v3 §3.3, §13 #2. Outside tmux, Enter on a
// conversation ends the TUI and resumes it in this terminal, in the
// conversation's own directory: the tool runs here, not in a tmux pane.
func TestUIResumeOutsideTmux(t *testing.T) {
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	fakes := t.TempDir()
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
hooks = "none"

[commands]
start = ["`+tool+`", "start", "{id}"]
resume = ["`+tool+`", "resume", "{native_id}"]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	calls := func() string { b, _ := os.ReadFile(filepath.Join(fakes, "forky.log")); return string(b) }
	sub := filepath.Join(e.root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	e.cairn("project", "add", "demo", "--root", e.root)
	e.cairn("up")
	e.cairn("agents", "new", "forky", "--project", "demo", "--name", "one", "--cwd", sub, "--now")
	waitFor(t, "the first start", func() bool { return strings.Contains(calls(), "ARGV:\n  start\n") })
	waitFor(t, "the launch to end", func() bool {
		return strings.Contains(e.cairn("agents", "ls", "--json"), `"state": "stopped"`)
	})

	e.tmux("new-session", "-d", "-s", "ui", "-x", "120", "-y", "40")
	e.tmux("send-keys", "-t", "ui", "env -u TMUX -u TMUX_PANE TERM=xterm-256color "+binPath+" ui", "Enter")
	e.waitPane("the home view", []string{"demo", uiMark})
	e.tmux("send-keys", "-t", "ui", "/", "one")
	e.waitPane("the filter on the conversation", []string{"/one"})
	e.tmux("send-keys", "-t", "ui", "Enter")
	// The tool writes its record line by line: wait for the record's END.
	resumeRecord := func() string {
		c := calls()
		i := strings.LastIndex(c, "ARGV:\n  resume\n")
		if i < 0 || !strings.Contains(c[i:], "\nEND\n") {
			return ""
		}
		return c[i:]
	}
	waitFor(t, "the resume", func() bool { return resumeRecord() != "" })
	resume := resumeRecord()
	if !strings.Contains(resume, "\nPWD="+sub+"\n") {
		t.Fatalf("resumed outside its directory %s:\n%s", sub, resume)
	}
	if strings.Contains(resume, "\nTMUX=") || strings.Contains(resume, "\nTMUX_PANE=") {
		t.Fatalf("resumed in a tmux pane, not in this terminal:\n%s", resume)
	}
	assertDefaultUntouched(t, before, hadDefault)
}
