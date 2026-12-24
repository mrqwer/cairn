//go:build windows

package fsx_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/fsx"
)

// hostileWin is base with in/ok.txt, a directory link "dl" to an outside
// directory and a file link "fl" to an outside file; link is how the
// directory link is made.
func hostileWin(t *testing.T, link func(target, name string) error) (base string) {
	t.Helper()
	root := t.TempDir()
	base, outside := filepath.Join(root, "base"), filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(base, "in"), outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(base, "in", "ok.txt"), filepath.Join(outside, "secret.txt")} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := link(outside, filepath.Join(base, "dl")); err != nil {
		t.Skipf("cannot make a directory link here: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(base, "fl")); err != nil {
		t.Skipf("cannot make a symlink here: %v", err)
	}
	return base
}

func checkRefused(t *testing.T, base string) {
	t.Helper()
	r := fsx.Root{}
	if _, _, err := r.ReadFileBeneath(base, "in/ok.txt", 10); err != nil {
		t.Fatalf("plain read: %v", err)
	}
	for _, rel := range []string{"dl/secret.txt", "fl"} {
		if _, _, err := r.ReadFileBeneath(base, rel, 10); !errors.Is(err, fsx.ErrSymlink) {
			t.Errorf("ReadFileBeneath %s: %v, want ErrSymlink", rel, err)
		}
		if err := r.WriteAtomicBeneath(base, rel, []byte("y"), 0o600); !errors.Is(err, fsx.ErrSymlink) {
			t.Errorf("WriteAtomicBeneath %s: %v, want ErrSymlink", rel, err)
		}
		if err := r.RemoveBeneath(base, rel); !errors.Is(err, fsx.ErrSymlink) {
			t.Errorf("RemoveBeneath %s: %v, want ErrSymlink", rel, err)
		}
	}
	if _, err := r.ReadDirBeneath(base, "dl"); !errors.Is(err, fsx.ErrSymlink) {
		t.Errorf("ReadDirBeneath dl: %v, want ErrSymlink", err)
	}
	if err := r.CreateExclusiveBeneath(base, "dl/new.txt", []byte("y"), 0o600); !errors.Is(err, fsx.ErrSymlink) {
		t.Errorf("CreateExclusiveBeneath dl/new.txt: %v, want ErrSymlink", err)
	}
}

func TestBeneathRefusesSymlinkComponentsWindows(t *testing.T) {
	checkRefused(t, hostileWin(t, os.Symlink))
}

func TestBeneathRefusesJunctionWindows(t *testing.T) {
	checkRefused(t, hostileWin(t, func(target, name string) error {
		return exec.Command("cmd", "/c", "mklink", "/J", name, target).Run()
	}))
}

func TestBeneathRoundTripWindows(t *testing.T) {
	base, r := t.TempDir(), fsx.Root{}
	if err := r.WriteAtomicBeneath(base, "a/b.txt", []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteAtomicBeneath(base, "a/b.txt", []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _, err := r.ReadFileBeneath(base, "a/b.txt", 10); err != nil || string(b) != "two" {
		t.Fatalf("read %q %v", b, err)
	}
	if err := r.CreateExclusiveBeneath(base, "a/b.txt", []byte("3"), 0o600); !errors.Is(err, os.ErrExist) {
		t.Fatalf("CreateExclusiveBeneath existing: %v", err)
	}
	if ents, err := r.ReadDirBeneath(base, "a"); err != nil || len(ents) != 1 {
		t.Fatalf("ReadDirBeneath: %v %v", ents, err)
	}
	if err := r.RemoveBeneath(base, "a/b.txt"); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveEmptyDirBeneath(base, "a"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{`a\b`, "c:x", "a/../b"} {
		if err := r.WriteAtomicBeneath(base, rel, nil, 0o600); !errors.Is(err, fsx.ErrUnsafePath) {
			t.Errorf("%q: %v, want ErrUnsafePath", rel, err)
		}
	}
}
