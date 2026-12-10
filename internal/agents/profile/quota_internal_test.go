package profile

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Review 4: a session file swapped for a FIFO or a symlink after the
// directory scan is refused on the open fd, never read or blocked on.
func TestReadTailRefusesFIFOAndSymlink(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo.jsonl")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	real := filepath.Join(dir, "real.jsonl")
	if err := os.WriteFile(real, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{fifo, link} {
		done := make(chan error, 1)
		go func() { _, err := readTail(p, MaxQuotaTail); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: read", p)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: readTail blocked", p)
		}
	}
	if b, err := readTail(real, MaxQuotaTail); err != nil || string(b) != "x\n" {
		t.Fatalf("regular file: %q %v", b, err)
	}
}
