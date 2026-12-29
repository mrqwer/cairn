//go:build !windows

package account_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v4/internal/agents/account"
	agentsdoctor "github.com/mrqwer/cairn/v4/internal/agents/doctor"
)

// TestPrivateFilesNeverOpened makes every private file a FIFO: opening
// one for reading would block, so the operations finishing proves they only
// check existence.
func TestPrivateFilesNeverOpened(t *testing.T) {
	h, dirs := home(t)
	a := fakeAdapter()
	dir := account.Dir(dirs, "fake", "work")
	must(t, account.Refresh(a, h, dir))
	for _, p := range []string{filepath.Join(h, ".fake", ".credentials.json"), filepath.Join(h, ".fake", "policy-limits.json"),
		filepath.Join(dir, ".credentials.json"), filepath.Join(dir, ".claude.json"), filepath.Join(dir, "policy-limits.x")} {
		_ = os.Remove(p)
		must(t, unix.Mkfifo(p, 0o600))
	}
	done := make(chan []agentsdoctor.Finding, 1)
	go func() {
		_ = account.Refresh(a, h, dir)
		_ = account.Seed(a, h, dir)
		in := account.LoggedIn(a, dir) && account.LoggedIn(a, filepath.Join(h, ".fake"))
		fs := account.Check(a, h, "work", dir)
		if !in {
			fs = nil
		}
		_ = account.Remove(fakeAdapter(), dirs, dir)
		done <- fs
	}()
	select {
	case fs := <-done:
		if fs == nil {
			t.Fatal("a FIFO login file must count as logged in")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a private file was opened (blocked on a FIFO)")
	}
}
