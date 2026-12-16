//go:build e2e && linux

package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestDemoSignals: a TERM while the demo builds, and a hangup of the
// terminal while attached to it, remove the demo and leave no process of
// it.
func TestDemoSignals(t *testing.T) {
	needTmux(t)
	before, hadDefault := defaultSessions()
	caller := t.TempDir()

	t.Run("TERM while building", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "demo")
		c := exec.Command(binPath, "system", "demo", "--no-attach", "--dir", dir)
		c.Env, c.Dir = demoEnv(caller), caller
		var out bytes.Buffer
		c.Stdout, c.Stderr = &out, &out
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		// Its tmux server and a stand-in are up: the build is half done.
		waitFor(t, "the first stand-in", func() bool {
			_, err := os.Stat(filepath.Join(dir, "home", ".demo", "approve-taken"))
			return err == nil
		})
		_ = c.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-done:
			if err == nil || !strings.Contains(out.String(), "interrupted") {
				t.Fatalf("after TERM: %v\n%s", err, out.String())
			}
		case <-time.After(30 * time.Second):
			_ = c.Process.Kill()
			t.Fatalf("demo did not stop on TERM:\n%s", out.String())
		}
		assertDemoGone(t, dir)
	})

	t.Run("hangup while attached", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "demo")
		ptmx, pts := openPTY(t)
		c := exec.Command(binPath, "system", "demo", "--dir", dir)
		c.Env, c.Dir = demoEnv(caller), caller
		c.Stdin, c.Stdout, c.Stderr = pts, pts, pts
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		_ = pts.Close()
		var mu sync.Mutex
		var screen bytes.Buffer
		go func() {
			b := make([]byte, 4096)
			for {
				n, err := ptmx.Read(b)
				mu.Lock()
				screen.Write(b[:n])
				mu.Unlock()
				if err != nil {
					return
				}
			}
		}()
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		waitFor(t, "a client attached to the demo", func() bool {
			if _, err := os.Stat(filepath.Join(dir, "in-demo")); err != nil {
				return false
			}
			cl := exec.Command(filepath.Join(dir, "in-demo"), "tmux", "-L", "demo", "list-clients", "-F", "x")
			cl.Env = []string{"PATH=" + os.Getenv("PATH")}
			o, _ := cl.Output()
			return len(o) > 0
		})
		_ = ptmx.Close() // the terminal goes away: SIGHUP
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			_ = c.Process.Kill()
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("demo did not end on hangup:\n%s", screen.String())
		}
		assertDemoGone(t, dir)
	})
	assertDefaultUntouched(t, before, hadDefault)
}
