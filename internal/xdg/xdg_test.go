//go:build unix

package xdg

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	d, err := Resolve(env(map[string]string{"HOME": "/h", "XDG_RUNTIME_DIR": "/run/user/1"}))
	if err != nil {
		t.Fatal(err)
	}
	want := Dirs{
		Home:    "/h",
		Config:  "/h/.config/cairn",
		State:   "/h/.local/state/cairn",
		Data:    "/h/.local/share/cairn",
		Cache:   "/h/.cache/cairn",
		Runtime: "/run/user/1/cairn",
	}
	if d != want {
		t.Fatalf("got %+v want %+v", d, want)
	}
}

func TestRuntimeFallbackCreatesPrivateDir(t *testing.T) {
	tmp := t.TempDir()
	d, err := Resolve(env(map[string]string{"HOME": "/h", "TMPDIR": tmp}))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(tmp, "cairn-"+strconv.Itoa(os.Getuid()))
	if d.Runtime != want {
		t.Fatalf("runtime %q, want %q", d.Runtime, want)
	}
	fi, err := os.Lstat(want)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("fallback dir: %v %v", fi, err)
	}
	// A second resolve accepts the dir it made.
	if _, err := Resolve(env(map[string]string{"HOME": "/h", "TMPDIR": tmp})); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeFallbackTightensOwnLooseDir(t *testing.T) {
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "cairn-"+strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(env(map[string]string{"HOME": "/h", "TMPDIR": tmp})); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v, want 0700", fi.Mode().Perm())
	}
}

func TestRuntimeFallbackRefusesSymlinkAndFile(t *testing.T) {
	for _, mk := range []func(string) error{
		func(p string) error { return os.Symlink(filepath.Dir(p), p) },
		func(p string) error { return os.WriteFile(p, nil, 0o600) },
	} {
		tmp := t.TempDir()
		if err := mk(filepath.Join(tmp, "cairn-"+strconv.Itoa(os.Getuid()))); err != nil {
			t.Fatal(err)
		}
		if _, err := Resolve(env(map[string]string{"HOME": "/h", "TMPDIR": tmp})); err == nil {
			t.Fatal("expected a refusal")
		}
	}
}

// withTmpBase points the no-$TMPDIR base at a temp dir.
func withTmpBase(t *testing.T) string {
	t.Helper()
	dir, old := t.TempDir(), tmpBase
	tmpBase = dir
	t.Cleanup(func() { tmpBase = old })
	return dir
}

// TestRuntimeFallbackDefaultTmp: no $TMPDIR, a relative one or one that
// does not exist (stale, passed over ssh) all fall back to /tmp.
func TestRuntimeFallbackDefaultTmp(t *testing.T) {
	base := withTmpBase(t)
	for _, tmp := range []string{"", "rel", filepath.Join(base, "gone")} {
		d, err := Resolve(env(map[string]string{"HOME": "/h", "TMPDIR": tmp}))
		if err != nil || d.Runtime != filepath.Join(base, "cairn-"+strconv.Itoa(os.Getuid())) {
			t.Fatalf("TMPDIR %q: %+v %v", tmp, d, err)
		}
	}
}

// TestRuntimeFallbackRefusesOtherUsersDir: a dir another user made in a
// shared /tmp is never used.
func TestRuntimeFallbackRefusesOtherUsersDir(t *testing.T) {
	tmp := t.TempDir()
	old := getuid
	t.Cleanup(func() { getuid = old })
	getuid = func() int { return os.Getuid() + 1 }
	// The dir exists and is owned by the real uid: "another user" to the seam.
	if err := os.Mkdir(filepath.Join(tmp, "cairn-"+strconv.Itoa(getuid())), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(env(map[string]string{"HOME": "/h", "TMPDIR": tmp}))
	if err == nil || !strings.Contains(err.Error(), "another user") {
		t.Fatalf("got %v", err)
	}
}

func TestAbsoluteXDGOverrides(t *testing.T) {
	d, err := Resolve(env(map[string]string{
		"HOME": "/h", "XDG_RUNTIME_DIR": "/r",
		"XDG_CONFIG_HOME": "/c", "XDG_STATE_HOME": "/s",
		"XDG_DATA_HOME": "/d", "XDG_CACHE_HOME": "/k",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if d.Config != "/c/cairn" || d.State != "/s/cairn" || d.Data != "/d/cairn" || d.Cache != "/k/cairn" {
		t.Fatalf("got %+v", d)
	}
}

func TestRelativeXDGIgnored(t *testing.T) {
	d, err := Resolve(env(map[string]string{
		"HOME": "/h", "XDG_RUNTIME_DIR": "/r",
		"XDG_CONFIG_HOME": "rel/path", "XDG_CACHE_HOME": "rel",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if d.Config != "/h/.config/cairn" || d.Cache != "/h/.cache/cairn" {
		t.Fatalf("got %+v", d)
	}
}

func TestRelativeRuntimeFallsBack(t *testing.T) {
	tmp := t.TempDir()
	d, err := Resolve(env(map[string]string{"HOME": "/h", "XDG_RUNTIME_DIR": "rel", "TMPDIR": tmp}))
	if err != nil || filepath.Dir(d.Runtime) != tmp {
		t.Fatalf("got %+v, %v", d, err)
	}
}

func TestMissingHomeErrors(t *testing.T) {
	if _, err := Resolve(env(map[string]string{"XDG_RUNTIME_DIR": "/r"})); err == nil {
		t.Fatal("expected error when HOME unset")
	}
}
