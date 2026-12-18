package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/tmux"
)

// fakeHandoff records the handoffs; client "" is no client attached.
type fakeHandoff struct {
	client string
	calls  []string
}

func (f *fakeHandoff) LastClient(context.Context) (string, string, error) {
	if f.client == "" {
		return "", "", tmux.ErrNoClient
	}
	return f.client, "$9", nil
}

func (f *fakeHandoff) SwitchClient(_ context.Context, name, sid string) error {
	f.calls = append(f.calls, "switch "+name+" "+sid)
	return nil
}

func (f *fakeHandoff) OpenWindow(_ context.Context, sid, name, dir string, env, argv []string) error {
	f.calls = append(f.calls, "window "+sid+" "+name+" "+strings.Join(argv, " "))
	return nil
}

// setHandoff makes the owner's tmux a fake with client attached.
func setHandoff(t *testing.T, client string) *fakeHandoff {
	t.Helper()
	f := &fakeHandoff{client: client}
	old := handoffTmux
	handoffTmux = func(string) handoffClient { return f }
	t.Cleanup(func() { handoffTmux = old })
	return f
}

// TestOpenWithoutTerminalSwitchesTheLastClient: a web job opening a
// project switches the owner's tmux client used last to it.
func TestOpenWithoutTerminalSwitchesTheLastClient(t *testing.T) {
	_, fd := wsTestEnv(t)
	setAttachTTY(t, false)
	h := setHandoff(t, "/dev/pts/7")
	mustRun(t, "", "project", "add", "demo", "--root", t.TempDir(), "--template", "shell")
	out := mustRun(t, "", "open", "demo")
	if len(h.calls) != 1 || !strings.HasPrefix(h.calls[0], "switch /dev/pts/7 $") || !strings.Contains(out, "switched tmux client /dev/pts/7 to demo") {
		t.Fatalf("calls %v, driver %v\n%s", h.calls, fd.calls, out)
	}
}

// TestOpenNote: cairn open <p> --note opens the registry's note (the
// config key wins) in the editor here on a terminal, in a tmux popup
// inside tmux, in a new window of the owner's client without either, and
// prints the path with no client; no note is exit 1 naming the fix.
func TestOpenNote(t *testing.T) {
	dir, _ := wsTestEnv(t)
	t.Setenv("EDITOR", "nvim")
	t.Setenv("VISUAL", "")
	mustRun(t, "", "project", "add", "demo", "--root", t.TempDir(), "--template", "shell")
	mustRun(t, "", "project", "add", "other", "--root", t.TempDir(), "--template", "shell")
	note := filepath.Join(dir, "DevLog", "25_Projects", "Demo Note.md")
	writeFile(t, filepath.Join(dir, "DevLog", "99_System", "system", "project_registry.json"),
		`{"projects":[{"id":"x","tmux_session":"demo","devlog_note":"~/DevLog/25_Projects/Demo Note.md"}]}`)
	var ran [][]string
	runEditor = func(argv []string) error { ran = append(ran, argv); return nil }

	setAttachTTY(t, true)
	mustRun(t, "", "open", "demo", "--note")
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	mustRun(t, "", "open", "demo", "--note")
	t.Setenv("TMUX", "")
	want := [][]string{{"nvim", note}, {"tmux", "display-popup", "-E", "-w", "90%", "-h", "85%", "nvim '" + note + "'"}}
	if fmt.Sprint(ran) != fmt.Sprint(want) {
		t.Fatalf("ran %q\nwant %q", ran, want)
	}

	setAttachTTY(t, false)
	h := setHandoff(t, "/dev/pts/3")
	out := mustRun(t, "", "open", "demo", "--note")
	if len(h.calls) != 1 || h.calls[0] != "window $9 note demo nvim "+note || !strings.Contains(out, `opened in tmux window "note demo"`) {
		t.Fatalf("handoff %v\n%s", h.calls, out)
	}
	setHandoff(t, "")
	if out := mustRun(t, "", "open", "demo", "--note"); !strings.Contains(out, "note: "+note) {
		t.Fatalf("no client:\n%s", out)
	}
	_, errOut, err := runSplit(t, "open", "other", "--note")
	if err == nil || !strings.Contains(errOut, "no DevLog note for other") || !strings.Contains(errOut, "cairn project edit other") {
		t.Fatalf("no note: %v\n%s", err, errOut)
	}
}

// TestProjectEditWithoutTerminalOpensATmuxWindow: from cairn web, the
// project file opens in a new window of the owner's tmux client.
func TestProjectEditWithoutTerminalOpensATmuxWindow(t *testing.T) {
	_, _ = wsTestEnv(t)
	mustRun(t, "", "project", "add", "demo", "--root", t.TempDir(), "--template", "shell")
	self := filepath.Join(t.TempDir(), "cairn")
	writeFile(t, self, "x")
	oldExe := exePath
	t.Cleanup(func() { exePath = oldExe })
	exePath = func() (string, error) { return self, nil }
	setAttachTTY(t, false)
	h := setHandoff(t, "/dev/pts/2")
	out := mustRun(t, "", "project", "edit", "demo")
	if len(h.calls) != 1 || h.calls[0] != "window $9 edit demo "+self+" project edit demo" || !strings.Contains(out, `"edit demo"`) {
		t.Fatalf("calls %v\n%s", h.calls, out)
	}
	setHandoff(t, "")
	if _, errOut, err := runSplit(t, "project", "edit", "demo"); err == nil || !strings.Contains(errOut, "run: cairn project edit demo") {
		t.Fatalf("no client: %v\n%s", err, errOut)
	}
}
