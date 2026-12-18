//go:build linux

package fsx_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v4/internal/fsx"
)

func TestCleanRel(t *testing.T) {
	ok := []string{"a/b.md", "a", "a b/c.md"}
	bad := []string{"", "/a", "../a", "a/../b", "a//b", "./a", "a/./b", "a/", "a\x1b", "a\x00b", "a\x7f", "a\nb", ".."}
	for _, s := range ok {
		if err := fsx.CleanRel(s); err != nil {
			t.Errorf("CleanRel(%q) = %v, want nil", s, err)
		}
	}
	for _, s := range bad {
		if err := fsx.CleanRel(s); !errors.Is(err, fsx.ErrUnsafePath) {
			t.Errorf("CleanRel(%q) = %v, want ErrUnsafePath", s, err)
		}
	}
}

// hostile builds base/{real.md, link.md->outside/secret, dangling.md->nowhere,
// dir->outside, sub/} and outside/secret.
func hostile(t *testing.T) (base, outside string) {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base = filepath.Join(tmp, "base")
	outside = filepath.Join(tmp, "outside")
	for _, d := range []string{base, outside, filepath.Join(base, "sub")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0o644))
	must(os.WriteFile(filepath.Join(base, "real.md"), []byte("real"), 0o644))
	must(os.Symlink(filepath.Join(outside, "secret"), filepath.Join(base, "link.md")))
	must(os.Symlink(filepath.Join(tmp, "nowhere"), filepath.Join(base, "dangling.md")))
	must(os.Symlink(outside, filepath.Join(base, "dir")))
	must(os.Symlink(outside, filepath.Join(base, "sub", "dir")))
	return base, outside
}

func checkSymlinkTable(t *testing.T) {
	base, outside := hostile(t)
	r := fsx.Root{Dir: "/"}
	for _, rel := range []string{"link.md", "dir/secret", "sub/dir/secret", "dangling.md", "dir/new.md", "sub/dir/new.md"} {
		t.Run(rel, func(t *testing.T) {
			if f, err := r.OpenBeneath(base, rel, os.O_RDONLY, 0); !errors.Is(err, fsx.ErrSymlink) {
				if f != nil {
					_ = f.Close()
				}
				t.Errorf("Open: %v", err)
			}
			if _, _, err := r.ReadFileBeneath(base, rel, 1<<20); !errors.Is(err, fsx.ErrSymlink) {
				t.Errorf("Read: %v", err)
			}
			if err := r.WriteAtomicBeneath(base, rel, []byte("pwn"), 0o644); !errors.Is(err, fsx.ErrSymlink) {
				t.Errorf("Write: %v", err)
			}
			if err := r.CreateExclusiveBeneath(base, rel, []byte("pwn"), 0o644); !errors.Is(err, fsx.ErrSymlink) {
				t.Errorf("Create: %v", err)
			}
			if err := r.RemoveBeneath(base, rel); !errors.Is(err, fsx.ErrSymlink) {
				t.Errorf("Remove: %v", err)
			}
		})
	}
	if _, err := r.ReadDirBeneath(base, "dir"); !errors.Is(err, fsx.ErrSymlink) {
		t.Errorf("ReadDir: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(outside, "secret"))
	if err != nil || string(got) != "secret" {
		t.Fatalf("outside secret changed: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.md")); err == nil {
		t.Fatal("file created outside")
	}
	if _, err := os.Lstat(filepath.Join(base, "link.md")); err != nil {
		t.Fatalf("symlink removed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(base, "dangling.md")); err != nil {
		t.Fatalf("dangling symlink removed: %v", err)
	}
	ents, _ := os.ReadDir(outside)
	if len(ents) != 1 {
		t.Fatalf("outside has extra entries: %v", ents)
	}
}

func TestBeneathRefusesSymlinkComponents(t *testing.T) { checkSymlinkTable(t) }

func TestBeneathFallbackSameResults(t *testing.T) {
	calls := 0
	restore := fsx.SetOpenat2(func(int, string, *unix.OpenHow) (int, error) {
		calls++
		return -1, unix.ENOSYS
	})
	defer restore()
	checkSymlinkTable(t)
	if calls == 0 {
		t.Fatal("openat2 seam never used")
	}
	r := fsx.Root{Dir: "/"}
	base, _ := hostile(t)
	b, _, err := r.ReadFileBeneath(base, "real.md", 100)
	if err != nil || string(b) != "real" {
		t.Fatalf("fallback read: %q %v", b, err)
	}
}

func TestBaseMayBeSymlinkResolvedByCaller(t *testing.T) {
	tmp := t.TempDir()
	real := filepath.Join(tmp, "real")
	if err := os.MkdirAll(filepath.Join(real, "kb"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(tmp, "link")); err != nil {
		t.Fatal(err)
	}
	r := fsx.Root{Dir: filepath.Join(tmp, "link")}
	base, err := filepath.EvalSymlinks(r.Path("/kb"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.WriteAtomicBeneath(base, "n/a.md", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, _, err := r.ReadFileBeneath(base, "n/a.md", 10)
	if err != nil || string(got) != "x" {
		t.Fatalf("%q %v", got, err)
	}
	ents, err := r.ReadDirBeneath(base, ".")
	if err != nil || len(ents) != 1 || ents[0].Name() != "n" {
		t.Fatalf("%v %v", ents, err)
	}
	if err := r.RemoveBeneath(base, "n/a.md"); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveBeneath(base, "n/a.md"); err != nil {
		t.Fatalf("missing remove: %v", err)
	}
	if err := r.RemoveBeneath(base, "gone/a.md"); err != nil {
		t.Fatalf("missing parent remove: %v", err)
	}
}

func TestReadFileBeneathTooLarge(t *testing.T) {
	base, _ := hostile(t)
	r := fsx.Root{Dir: "/"}
	max := int64(1 << 20)
	if err := os.WriteFile(filepath.Join(base, "big.md"), bytes.Repeat([]byte("a"), int(max)+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.ReadFileBeneath(base, "big.md", max); !errors.Is(err, fsx.ErrTooLarge) {
		t.Fatalf("got %v", err)
	}
	if err := os.WriteFile(filepath.Join(base, "ok.md"), bytes.Repeat([]byte("a"), int(max)), 0o644); err != nil {
		t.Fatal(err)
	}
	b, info, err := r.ReadFileBeneath(base, "ok.md", max)
	if err != nil || int64(len(b)) != max || info.Size() != max {
		t.Fatalf("exact size: %d %v", len(b), err)
	}
}

func TestWriteAtomicBeneathKeepsMode(t *testing.T) {
	base, _ := hostile(t)
	r := fsx.Root{Dir: "/"}
	p := filepath.Join(base, "m.md")
	if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteAtomicBeneath(base, "m.md", []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteAtomicBeneath(base, "fresh/n.md", []byte("n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]fs.FileMode{p: 0o600, filepath.Join(base, "fresh", "n.md"): 0o644} {
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm() != want {
			t.Fatalf("%s mode %v err %v want %v", p, st.Mode().Perm(), err, want)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != "new" {
		t.Fatalf("content %q", b)
	}
	st, _ := os.Stat(filepath.Join(base, "fresh"))
	if st.Mode().Perm() != 0o755 {
		t.Fatalf("dir mode %v", st.Mode().Perm())
	}
}

func TestWriteAtomicBeneathCrashLeavesNoPartial(t *testing.T) {
	base, _ := hostile(t)
	r := fsx.Root{Dir: "/"}
	restore := fsx.SetRenameat(func(int, string, int, string) error { return unix.EIO })
	defer restore()
	if err := r.WriteAtomicBeneath(base, "real.md", []byte("partial"), 0o644); err == nil {
		t.Fatal("expected error")
	}
	if b, _ := os.ReadFile(filepath.Join(base, "real.md")); string(b) != "real" {
		t.Fatalf("target changed: %q", b)
	}
	ents, _ := os.ReadDir(base)
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temp left: %s", e.Name())
		}
	}
}

func TestWriteAtomicBeneathRemovesOldTemps(t *testing.T) {
	base, _ := hostile(t)
	r := fsx.Root{Dir: "/"}
	old, recent := filepath.Join(base, ".x.md.tmp0123456789ab"), filepath.Join(base, ".x.md.tmp0123456789cd")
	for _, p := range []string{old, recent} {
		if err := os.WriteFile(p, []byte("t"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if err := os.Chtimes(old, now, now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(recent, now, now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	lookalikes := []string{".foo.tmpl", ".x.md.tmp123", ".x.md.tmp0123456789abc", "x.md.tmp0123456789ab"}
	for _, n := range lookalikes {
		p := filepath.Join(base, n)
		if err := os.WriteFile(p, []byte("t"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now, now.Add(-2*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.WriteAtomicBeneath(base, "x.md", []byte("v"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, n := range lookalikes {
		if _, err := os.Lstat(filepath.Join(base, n)); err != nil {
			t.Fatalf("lookalike %s removed: %v", n, err)
		}
	}
	if _, err := os.Lstat(old); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old temp kept: %v", err)
	}
	if _, err := os.Lstat(recent); err != nil {
		t.Fatalf("recent temp removed: %v", err)
	}
}

func TestCreateExclusiveBeneathExisting(t *testing.T) {
	base, _ := hostile(t)
	r := fsx.Root{Dir: "/"}
	if err := r.CreateExclusiveBeneath(base, "real.md", []byte("other"), 0o644); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(base, "real.md")); string(b) != "real" {
		t.Fatalf("changed: %q", b)
	}
	if err := r.CreateExclusiveBeneath(base, "deep/new.md", []byte("n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(base, "deep", "new.md")); string(b) != "n" {
		t.Fatalf("new: %q", b)
	}
	ents, _ := os.ReadDir(filepath.Join(base, "deep"))
	if len(ents) != 1 {
		t.Fatalf("temp left: %v", ents)
	}
}

func TestBeneathRejectsUnsafeRel(t *testing.T) {
	base, _ := hostile(t)
	r := fsx.Root{Dir: "/"}
	if _, _, err := r.ReadFileBeneath(base, "../outside/secret", 10); !errors.Is(err, fsx.ErrUnsafePath) {
		t.Fatalf("got %v", err)
	}
	if err := r.WriteAtomicBeneath(base, "/etc/x", nil, 0o644); !errors.Is(err, fsx.ErrUnsafePath) {
		t.Fatalf("got %v", err)
	}
}

func TestWriteAtomicBeneathDropsSpecialBits(t *testing.T) {
	base, _ := hostile(t)
	r := fsx.Root{Dir: "/"}
	p := filepath.Join(base, "s.md")
	if err := os.WriteFile(p, []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o640|os.ModeSetgid|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteAtomicBeneath(base, "s.md", []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil || st.Mode() != 0o640 {
		t.Fatalf("mode %v err %v, want -rw-r-----", st.Mode(), err)
	}
}

// RemoveEmptyDirBeneath removes an empty directory only: a non-empty one,
// a file and a symlink are left alone; a missing one is not an error.
func TestRemoveEmptyDirBeneath(t *testing.T) {
	base := t.TempDir()
	for _, d := range []string{"empty", "full"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "full", "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "empty"), filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	r := fsx.Root{}
	if err := r.RemoveEmptyDirBeneath(base, "empty"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "empty")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("empty dir kept: %v", err)
	}
	if err := r.RemoveEmptyDirBeneath(base, "missing/x"); err != nil {
		t.Fatalf("missing: %v", err)
	}
	for _, rel := range []string{"full", "file", "link"} {
		if err := r.RemoveEmptyDirBeneath(base, rel); err == nil {
			t.Fatalf("%s removed", rel)
		}
		if _, err := os.Lstat(filepath.Join(base, rel)); err != nil {
			t.Fatalf("%s gone: %v", rel, err)
		}
	}
}

func TestCreateExclusiveBeneathDirsMode(t *testing.T) {
	base := t.TempDir()
	if err := (fsx.Root{}).CreateExclusiveBeneathDirs(base, "a/b/f", []byte("x"), 0o600, 0o700); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]os.FileMode{"a": 0o700, "a/b": 0o700, "a/b/f": 0o600} {
		st, err := os.Stat(filepath.Join(base, rel))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s: %o, want %o", rel, st.Mode().Perm(), want)
		}
	}
}
