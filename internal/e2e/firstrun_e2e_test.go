//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// bare runs cairn the way a fresh macOS shell or `ssh host cairn` does:
// env -i with HOME and an empty PATH (no tmux, no agent tool), no
// XDG_RUNTIME_DIR and no config (spec v3 §13 #1).
// tmp "" leaves TMPDIR unset (the runtime dir is then /tmp/cairn-<uid>).
func bare(t *testing.T, home, tmp string, args ...string) (string, error) {
	t.Helper()
	c := exec.Command(binPath, args...)
	c.Env = []string{"HOME=" + home, "PATH=" + filepath.Join(home, "bin")}
	if tmp != "" {
		c.Env = append(c.Env, "TMPDIR="+tmp)
	}
	c.Dir = home
	out, err := c.CombinedOutput()
	return string(out), err
}

func TestFirstRunAnywhere(t *testing.T) {
	home, tmp := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	module := regexp.MustCompile(`(?i)\b(host|devlog|nvim|neovim|servers|knowledge|confighub|config hub|module)\b`)
	for _, args := range [][]string{{"ls"}, {"agent", "ls"}, {"doctor"}, {"doctor", "--all"}, {"status"}, {"--version"}, {"--help"}, {}} {
		out, err := bare(t, home, tmp, args...)
		if err != nil {
			t.Fatalf("cairn %v: %v\n%s", args, err, out)
		}
		if len(args) > 0 && args[0] == "doctor" || len(args) == 0 || args[0] == "--help" {
			if m := module.FindAllString(out, -1); len(m) > 0 {
				t.Errorf("cairn %v names modules %q:\n%s", args, m, out)
			}
		}
	}
	// The runtime dir falls back to $TMPDIR/cairn-$UID, private.
	fi, err := os.Lstat(filepath.Join(tmp, "cairn-"+strconv.Itoa(os.Getuid())))
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("runtime fallback: %v %v", fi, err)
	}
	// Someone else's (here: a symlink planted in its place) is refused.
	if err := os.RemoveAll(filepath.Join(tmp, "cairn-"+strconv.Itoa(os.Getuid()))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, filepath.Join(tmp, "cairn-"+strconv.Itoa(os.Getuid()))); err != nil {
		t.Fatal(err)
	}
	if out, err := bare(t, home, tmp, "ls"); err == nil || !strings.Contains(out, "XDG_RUNTIME_DIR") {
		t.Fatalf("a symlinked runtime dir was used: %v\n%s", err, out)
	}
}

// TestFirstRunWithoutTMPDIR: the literal `env -i HOME=… PATH=…` shape; the
// runtime dir is /tmp/cairn-<uid> (removed afterwards when this made it).
func TestFirstRunWithoutTMPDIR(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	rt := filepath.Join("/tmp", "cairn-"+strconv.Itoa(os.Getuid()))
	if _, err := os.Lstat(rt); os.IsNotExist(err) {
		t.Cleanup(func() { _ = os.RemoveAll(rt) })
	}
	for _, args := range [][]string{{"ls"}, {"agent", "ls"}, {"doctor"}, {"status"}} {
		if out, err := bare(t, home, "", args...); err != nil {
			t.Fatalf("cairn %v: %v\n%s", args, err, out)
		}
	}
	if fi, err := os.Lstat(rt); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("runtime dir %s: %v %v", rt, fi, err)
	}
}

// TestFirstRunTUIWithoutTmux: the TUI runs with no tmux on PATH and no
// runtime dir, and q exits 0 (it runs in a pane of the private server only
// to get a terminal).
func TestFirstRunTUIWithoutTmux(t *testing.T) {
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	home, tmp := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.tmux("new-session", "-d", "-s", "ui", "-x", "120", "-y", "40")
	e.tmux("send-keys", "-t", "ui", "env -i HOME="+home+" PATH="+filepath.Join(home, "bin")+" TMPDIR="+tmp+
		" TERM=xterm-256color "+binPath+"; echo exit-$?", "Enter")
	e.waitPane("the home view", []string{uiMark})
	e.tmux("send-keys", "-t", "ui", "q")
	e.waitPane("the TUI to exit 0", []string{"exit-0"})
	assertDefaultUntouched(t, before, hadDefault)
}
