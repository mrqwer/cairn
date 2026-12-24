//go:build unix

package xdg

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

func homeDir(getenv func(string) string) (string, error) {
	home := getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return "", errors.New("xdg: HOME is not set to an absolute path")
	}
	return home, nil
}

// defaults are the XDG defaults under home.
func defaults(_ func(string) string, home string) Dirs {
	return Dirs{
		Config: filepath.Join(home, ".config", app),
		State:  filepath.Join(home, ".local/state", app),
		Data:   filepath.Join(home, ".local/share", app),
		Cache:  filepath.Join(home, ".cache", app),
	}
}

// fallbackRuntime is $TMPDIR/cairn-$UID (else /tmp/cairn-$UID), private.
func fallbackRuntime(getenv func(string) string, _ Dirs) (string, error) {
	dir := filepath.Join(fallbackBase(getenv), app+"-"+strconv.Itoa(getuid()))
	return dir, privateDir(dir)
}

// Seams for tests: the user id and the base used without a usable $TMPDIR.
var (
	getuid  = os.Getuid
	tmpBase = "/tmp"
)

// fallbackBase is $TMPDIR when it is an absolute, existing directory
// (a stale one passed over ssh is not), else /tmp.
func fallbackBase(getenv func(string) string) string {
	if t := getenv("TMPDIR"); filepath.IsAbs(t) {
		if fi, err := os.Stat(t); err == nil && fi.IsDir() {
			return t
		}
	}
	return tmpBase
}

// privateDir makes dir a directory only this user can enter: created 0700
// when missing, tightened to 0700 when this user owns it, refused when it
// is a symlink, not a directory or another user's (a shared /tmp).
func privateDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("xdg: runtime dir: %w", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("xdg: runtime dir: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("xdg: runtime dir %s is not a directory (a symlink or a file); remove it or set XDG_RUNTIME_DIR", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != getuid() {
		return fmt.Errorf("xdg: runtime dir %s belongs to another user; remove it or set XDG_RUNTIME_DIR", dir)
	}
	if fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("xdg: runtime dir: %w", err)
		}
	}
	return nil
}
