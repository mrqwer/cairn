package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDemoFixture: the demo's home holds 120 claude and 30 codex
// transcripts in 6 repositories, the stand-in tools and cairn on its PATH;
// in-demo is valid sh that sets every place to the demo's and drops the
// caller's cairn, tmux and tool variables.
func TestDemoFixture(t *testing.T) {
	p := demoAt(filepath.Join(t.TempDir(), "demo"))
	if err := writeDemoFixture(p, "/usr/bin/true", time.Now()); err != nil {
		t.Fatal(err)
	}
	count := func(glob string) int {
		n := 0
		_ = filepath.Walk(p.home, func(path string, fi os.FileInfo, err error) error {
			if ok, _ := filepath.Match(glob, filepath.Base(path)); err == nil && ok && !fi.IsDir() {
				n++
			}
			return nil
		})
		return n
	}
	if c, x := count("0*.jsonl"), count("rollout-*.jsonl"); c != demoClaude || x != demoCodex {
		t.Fatalf("claude %d codex %d", c, x)
	}
	repos, _ := filepath.Glob(filepath.Join(p.home, "code", "*", ".git"))
	if len(repos) != 6 {
		t.Fatalf("repos %v", repos)
	}
	for _, f := range []string{"bin/claude", "bin/codex"} {
		if fi, err := os.Stat(filepath.Join(p.home, f)); err != nil || fi.Mode().Perm()&0o100 == 0 {
			t.Fatalf("%s: %v %v", f, fi, err)
		}
	}
	if l, err := os.Readlink(filepath.Join(p.home, "bin", "cairn")); err != nil || l != "/usr/bin/true" {
		t.Fatalf("cairn link %q %v", l, err)
	}
	in := filepath.Join(p.dir, demoInDemo)
	if out, err := exec.Command("sh", "-n", in).CombinedOutput(); err != nil {
		t.Fatalf("in-demo: %v %s", err, out)
	}
	c := exec.Command(in, "env")
	c.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nope", "TMUX=/x,1,0", "CAIRN_TMUX_SOCKET=mine", "CAIRN_UI_WEB_PORT=1", "CLAUDE_CONFIG_DIR=/c",
		"XDG_CONFIG_HOME=/real"}
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("in-demo env: %v %s", err, out)
	}
	env := "\n" + string(out)
	for _, w := range []string{"\nHOME=" + p.home + "\n", "\nXDG_CONFIG_HOME=" + p.home + "/.config\n", "\nXDG_RUNTIME_DIR=" + p.rt + "\n",
		"\nTMUX_TMPDIR=" + p.tmux + "\n", "\nCAIRN_TMUX_SOCKET=demo\n", "\nPATH=" + p.home + "/bin:/usr/bin:/bin\n"} {
		if !strings.Contains(env, w) {
			t.Errorf("in-demo env lacks %q:\n%s", w, out)
		}
	}
	for _, bad := range []string{"\nTMUX=", "CAIRN_UI_WEB_PORT", "CLAUDE_CONFIG_DIR", "/real", "/nope"} {
		if strings.Contains(env, bad) {
			t.Errorf("in-demo env keeps %q:\n%s", bad, out)
		}
	}
	// --clean removes only a demo.
	other := t.TempDir()
	if err := cleanDemo(other); err == nil {
		t.Fatal("cleaned a directory without the marker")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
	if err := cleanDemo(p.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.dir); !os.IsNotExist(err) {
		t.Fatalf("demo dir left: %v", err)
	}
}
