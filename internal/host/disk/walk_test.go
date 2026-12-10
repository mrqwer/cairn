package disk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func writeSized(t *testing.T, p string, n int, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
}

// withDevOf swaps the device seam for one test.
func withDevOf(t *testing.T, f func(string, fs.FileInfo) uint64) {
	t.Helper()
	old := devOf
	devOf = func(fi fs.FileInfo) uint64 { return f("", fi) }
	t.Cleanup(func() { devOf = old })
}

func paths(fs []FileInfo) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Path)
	}
	sort.Strings(out)
	return out
}

func TestWalkerSkipsSymlinksAndOtherDevices(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "cache")
	writeSized(t, filepath.Join(root, "a"), 10, time.Time{})
	writeSized(t, filepath.Join(root, "sub/b"), 20, time.Time{})
	writeSized(t, filepath.Join(root, "mnt/c"), 30, time.Time{})
	writeSized(t, filepath.Join(dir, "projects/keep"), 40, time.Time{})
	if err := os.Symlink(filepath.Join(dir, "projects"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "projects/keep"), filepath.Join(root, "filelink")); err != nil {
		t.Fatal(err)
	}
	real := devOf
	withDevOf(t, func(_ string, fi fs.FileInfo) uint64 {
		if fi.IsDir() && fi.Name() == "mnt" {
			return real(fi) + 1
		}
		return real(fi)
	})
	got, err := Walker{}.Files(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(root, "a"), filepath.Join(root, "sub/b")}
	if g := paths(got); len(g) != 2 || g[0] != want[0] || g[1] != want[1] {
		t.Fatalf("files = %v, want %v", g, want)
	}
}

func TestWalkerRefusesSymlinkRoot(t *testing.T) {
	dir := t.TempDir()
	writeSized(t, filepath.Join(dir, "projects/keep"), 1, time.Time{})
	link := filepath.Join(dir, "cache")
	if err := os.Symlink(filepath.Join(dir, "projects"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := (Walker{}).Files(link); err == nil {
		t.Fatal("walk of a symlink root succeeded")
	}
}

func TestWalkerLimit(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"a", "b", "c", "d"} {
		writeSized(t, filepath.Join(root, n), 1, time.Time{})
	}
	got, err := Walker{MaxEntries: 2}.Files(root)
	if !errors.Is(err, ErrWalkLimit) {
		t.Fatalf("err = %v, want ErrWalkLimit", err)
	}
	if len(got) > 2 {
		t.Fatalf("got %d files past the limit", len(got))
	}
	if _, err := (Walker{Deadline: time.Now().Add(-time.Second)}).Files(root); !errors.Is(err, ErrWalkLimit) {
		t.Fatalf("past deadline err = %v", err)
	}
}

func TestDirSizes(t *testing.T) {
	root := t.TempDir()
	writeSized(t, filepath.Join(root, "a/x"), 10, time.Time{})
	writeSized(t, filepath.Join(root, "a/b/y"), 20, time.Time{})
	writeSized(t, filepath.Join(root, "c/z"), 5, time.Time{})
	writeSized(t, filepath.Join(root, "top"), 1, time.Time{})
	got, err := Walker{}.DirSizes(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got[filepath.Join(root, "a")] != 30 || got[filepath.Join(root, "c")] != 5 || got[root] != 36 {
		t.Fatalf("sizes = %v", got)
	}
	if _, ok := got[filepath.Join(root, "a/b")]; ok {
		t.Fatalf("depth 2 dir reported at depth 1: %v", got)
	}
}
