// Package xdg resolves cairn's per-user directories from the environment.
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

const app = "cairn"

// Dirs holds the cairn subdirectory under each XDG base directory.
// Home is the plain home directory.
type Dirs struct {
	Home, Config, State, Data, Cache, Runtime string
}

// Resolve computes Dirs using getenv. Relative XDG_* values are ignored
// per the XDG Base Directory spec. Without an absolute XDG_RUNTIME_DIR
// (macOS, ssh without a login session, env -i) the runtime dir is
// $TMPDIR/cairn-$UID (else /tmp/cairn-$UID): created 0700, and refused when
// it is a symlink, not a directory or owned by another user.
func Resolve(getenv func(string) string) (Dirs, error) {
	home := getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return Dirs{}, errors.New("xdg: HOME is not set to an absolute path")
	}
	base := func(env, def string) string {
		if v := getenv(env); filepath.IsAbs(v) {
			return filepath.Join(v, app)
		}
		return filepath.Join(home, def, app)
	}
	runtime := filepath.Join(getenv("XDG_RUNTIME_DIR"), app)
	if !filepath.IsAbs(getenv("XDG_RUNTIME_DIR")) {
		runtime = filepath.Join(fallbackBase(getenv), app+"-"+strconv.Itoa(getuid()))
		if err := privateDir(runtime); err != nil {
			return Dirs{}, err
		}
	}
	return Dirs{
		Home:    home,
		Config:  base("XDG_CONFIG_HOME", ".config"),
		State:   base("XDG_STATE_HOME", ".local/state"),
		Data:    base("XDG_DATA_HOME", ".local/share"),
		Cache:   base("XDG_CACHE_HOME", ".cache"),
		Runtime: runtime,
	}, nil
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
