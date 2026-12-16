package term

import (
	"errors"
	"os"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/proc"
)

// TestParentOf reads /proc on Linux and ps elsewhere; both give this
// test's parent.
func TestParentOf(t *testing.T) {
	if hasProcFS {
		if got := parentOf(os.Getpid()); got != os.Getppid() {
			t.Fatalf("/proc: parentOf = %d, want %d", got, os.Getppid())
		}
	}
	oldHas, oldList := hasProcFS, psList
	t.Cleanup(func() { hasProcFS, psList = oldHas, oldList })
	hasProcFS = false
	if got := parentOf(os.Getpid()); got != os.Getppid() {
		t.Fatalf("real ps: parentOf = %d, want %d", got, os.Getppid())
	}
	psList = func() ([]proc.Proc, error) { return proc.Parse([]byte("  7  3  7  0  501 -zsh\n")), nil }
	if parentOf(7) != 3 || parentOf(8) != -1 {
		t.Fatal("parentOf from a listing")
	}
	psList = func() ([]proc.Proc, error) { return nil, errors.New("no ps") }
	if parentOf(7) != -1 {
		t.Fatal("a failed ps gives a parent")
	}
}
