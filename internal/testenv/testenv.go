// Package testenv makes a test binary's temporary directory behave the
// same on macOS as on Linux. It is imported by tests only.
package testenv

import (
	"os"
	"path/filepath"
	"testing"
)

// ShortTempDir points TMPDIR (and so t.TempDir and os.MkdirTemp) at a
// fresh directory below /tmp with symlinks resolved, and returns the
// function that removes it. The macOS default, /var/folders/xx/<random>/T,
// differs from Linux's /tmp three ways tests trip over: it is reached
// through a symlink (/var is /private/var, so the paths tmux, git and
// filepath.EvalSymlinks report differ from the ones a test built), it is
// too long for a tmux socket below a test's directory, and its random
// component reads as a secret to the redactor. Tests that mean to cover
// symlinks make their own.
//
// On failure TMPDIR is left alone (the tests then run as before).
func ShortTempDir() (cleanup func()) {
	dir, err := os.MkdirTemp("/tmp", "cairn")
	if err != nil {
		return func() {}
	}
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	if err := os.Setenv("TMPDIR", dir); err != nil {
		_ = os.RemoveAll(dir)
		return func() {}
	}
	return func() { _ = os.RemoveAll(dir) }
}

// SocketDir is a fresh directory for tmux sockets (TMUX_TMPDIR), short
// enough for the socket path limit (104 bytes on macOS, 108 on Linux)
// whatever the test's name; it is removed when the test ends.
func SocketDir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cairn-s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// Main is a TestMain that runs m with ShortTempDir.
func Main(m *testing.M) {
	cleanup := ShortTempDir()
	code := m.Run()
	cleanup()
	os.Exit(code)
}
