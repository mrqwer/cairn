package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/xdg"
)

// cairn undo must take the knowledge write lock and confine writes below
// the knowledge roots: the history store the CLI builds carries both.
func TestHistoryStoreTakesKnowledgeLockAndConfines(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	h := historyStore(dirs)
	if len(h.Confined) == 0 || h.Confined[0] != filepath.Join(dirs.Data, "knowledge") {
		t.Fatalf("confined %v", h.Confined)
	}
	if h.Lock == nil {
		t.Fatal("no writer lock")
	}
	release, err := h.Lock()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(knowledge.LockPath(dirs), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("knowledge lock not held by the history Lock: %v", err)
	}
	release()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("not released: %v", err)
	}
}
