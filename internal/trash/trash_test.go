package trash

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func put(t *testing.T, content string) (dir, path string, it Item) {
	t.Helper()
	base := t.TempDir()
	dir = filepath.Join(base, "trash")
	path = filepath.Join(base, "home/.claude/projects/p/abc.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	it, err := Put(dir, path, Item{Conv: "01ABC", Tool: "claude", Title: "t"}, now)
	if err != nil {
		t.Fatal(err)
	}
	return dir, path, it
}

func TestPutRestoreByteIdentical(t *testing.T) {
	dir, path, it := put(t, "line1\nline2\n")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("original still there: %v", err)
	}
	if !ValidID(it.ID) || it.Path != path || it.Size != 12 {
		t.Fatalf("item %+v", it)
	}
	ls, err := List(dir)
	if err != nil || len(ls) != 1 || ls[0].ID != it.ID || ls[0].SHA256 != it.SHA256 {
		t.Fatalf("ls %+v %v", ls, err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("trash mode %v", fi.Mode())
	}
	if err := SetEvent(dir, it.ID, "000007"); err != nil {
		t.Fatal(err)
	}
	if g, _ := Get(dir, it.ID); g.Event != "000007" {
		t.Fatalf("event not kept: %+v", g)
	}
	if err := os.RemoveAll(filepath.Dir(path)); err != nil { // its directory went too
		t.Fatal(err)
	}
	if _, err := Restore(dir, it.ID); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "line1\nline2\n" {
		t.Fatalf("restored %q %v", b, err)
	}
	if ls, _ := List(dir); len(ls) != 0 {
		t.Fatalf("entry kept: %+v", ls)
	}
}

func TestRestoreNeverOverwrites(t *testing.T) {
	dir, path, it := put(t, "old")
	if err := os.WriteFile(path, []byte("new work"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(dir, it.ID); !errors.Is(err, ErrExists) {
		t.Fatalf("want ErrExists, got %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new work" {
		t.Fatalf("overwritten: %q", b)
	}
	if ls, _ := List(dir); len(ls) != 1 {
		t.Fatal("trashed copy lost")
	}
	// The same bytes back already: the duplicate goes, nothing else.
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(dir, it.ID); err != nil {
		t.Fatal(err)
	}
	if ls, _ := List(dir); len(ls) != 0 {
		t.Fatalf("entry kept: %+v", ls)
	}
}

// Review I2: a hand-started tool kept the moved inode open and appended
// to the trashed copy; the old bytes reappear at the path. The longer copy
// must never be deleted.
func TestRestoreKeepsACopyThatGrew(t *testing.T) {
	dir, path, it := put(t, "old\n")
	f, err := os.OpenFile(filepath.Join(dir, it.ID, it.File), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("appended turn\n")
	_ = f.Close()
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Check(dir, it.ID, it.Path, it.SHA256); !errors.Is(err, ErrExists) {
		t.Fatalf("check: %v", err)
	}
	if _, err := Restore(dir, it.ID); !errors.Is(err, ErrExists) {
		t.Fatalf("want ErrExists, got %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, it.ID, it.File)); string(b) != "old\nappended turn\n" {
		t.Fatalf("copy %q", b)
	}
	// With the path free the grown copy comes back whole.
	_ = os.Remove(path)
	if _, err := Restore(dir, it.ID); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "old\nappended turn\n" {
		t.Fatalf("restored %q", b)
	}
}

func TestDamagedEntryIsListed(t *testing.T) {
	dir, _, it := put(t, "12345")
	if err := os.WriteFile(filepath.Join(dir, it.ID, manifestFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ls, err := List(dir)
	if err != nil || len(ls) != 1 || ls[0].Damaged == "" || ls[0].Size != 5 {
		t.Fatalf("ls %+v %v", ls, err)
	}
	if n, size, _ := Usage(dir); n != 1 || size != 5 {
		t.Fatalf("usage %d %d", n, size)
	}
}

func TestCheck(t *testing.T) {
	dir, path, it := put(t, "x")
	if err := Check(dir, it.ID, it.Path, it.SHA256); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dir, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := Check(dir, it.ID, path, it.SHA256); err == nil {
		t.Fatal("emptied entry passes")
	}
	_ = os.WriteFile(path, []byte("x"), 0o600)
	if err := Check(dir, it.ID, path, it.SHA256); err != nil {
		t.Fatalf("content back: %v", err)
	}
}

func TestEntryNames(t *testing.T) {
	dir, _, it := put(t, "x")
	if it.ID != "2026-12-15/100000-01abc-1" {
		t.Fatalf("id %q", it.ID)
	}
	base := filepath.Dir(dir)
	p2 := filepath.Join(base, "second")
	_ = os.WriteFile(p2, []byte("y"), 0o600)
	it2, err := Put(dir, p2, Item{Conv: "01ABC"}, now)
	if err != nil || it2.ID != "2026-12-15/100000-01abc-2" {
		t.Fatalf("id %q %v", it2.ID, err)
	}
}

func TestPutReusesFreeID(t *testing.T) {
	dir, path, it := put(t, "x")
	if _, err := Restore(dir, it.ID); err != nil {
		t.Fatal(err)
	}
	again, err := Put(dir, path, Item{ID: it.ID}, now.Add(time.Hour))
	if err != nil || again.ID != it.ID {
		t.Fatalf("id %q want %q (%v)", again.ID, it.ID, err)
	}
}

func TestPutRefusesNonRegular(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "real")
	_ = os.WriteFile(target, []byte("x"), 0o600)
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Put(filepath.Join(base, "trash"), link, Item{}, now); err == nil {
		t.Fatal("symlink trashed")
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal("link removed")
	}
}

func TestRemoveAndUsage(t *testing.T) {
	dir, _, it := put(t, "12345")
	n, size, err := Usage(dir)
	if err != nil || n != 1 || size != 5 {
		t.Fatalf("usage %d %d %v", n, size, err)
	}
	if err := Remove(dir, it.ID); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := Usage(dir); n != 0 {
		t.Fatal("not removed")
	}
	if err := Remove(dir, "../../etc"); err == nil {
		t.Fatal("bad id accepted")
	}
}

func TestCopyAcrossFilesystemsChecksContent(t *testing.T) {
	base := t.TempDir()
	src, dst := filepath.Join(base, "a"), filepath.Join(base, "b")
	_ = os.WriteFile(src, []byte("data"), 0o600)
	sum, _ := hashFile(src)
	if err := copyThenRemove(src, dst, "0000"); err == nil {
		t.Fatal("wrong sum accepted")
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal("source removed after a failed copy")
	}
	if _, err := os.Stat(dst); err == nil {
		t.Fatal("bad copy kept")
	}
	if err := copyThenRemove(src, dst, sum); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "data" {
		t.Fatalf("copy %q", b)
	}
}

// Across filesystems (trash on /dev/shm, transcript in TMPDIR): copy,
// sync, compare, then remove; the round trip is byte-identical.
func TestPutRestoreAcrossFilesystems(t *testing.T) {
	shm, err := os.MkdirTemp("/dev/shm", "cairn-trash-test-")
	if err != nil {
		t.Skip("no /dev/shm")
	}
	t.Cleanup(func() { _ = os.RemoveAll(shm) })
	base := t.TempDir()
	var a, b syscall.Stat_t
	if syscall.Stat(shm, &a) != nil || syscall.Stat(base, &b) != nil || a.Dev == b.Dev {
		t.Skip("/dev/shm and TMPDIR are one filesystem")
	}
	path := filepath.Join(base, "t.jsonl")
	if err := os.WriteFile(path, []byte("across\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	it, err := Put(filepath.Join(shm, "trash"), path, Item{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("original kept")
	}
	if _, err := Restore(filepath.Join(shm, "trash"), it.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "across\n" {
		t.Fatalf("restored %q", got)
	}
}

// A symlink at the original path that points at the trashed copy must not
// count as "already back": removing the copy would lose the bytes.
func TestRestoreRefusesALinkToTheCopy(t *testing.T) {
	dir, path, it := put(t, "keep me\n")
	src := filepath.Join(dir, it.ID, it.File)
	if err := os.Symlink(src, path); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(dir, it.ID); !errors.Is(err, ErrExists) {
		t.Fatalf("Restore = %v, want ErrExists", err)
	}
	if b, err := os.ReadFile(src); err != nil || string(b) != "keep me\n" {
		t.Fatalf("trashed copy lost: %q %v", b, err)
	}
}
