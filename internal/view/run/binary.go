// Package run runs cairn itself as a child process for the UI surfaces:
// in the background with its output in a bounded command log (run mode),
// attached to the terminal (handoff) or in place of the UI (exec). Writes
// are the CLI: the argv comes from a view.Action and never passes through
// a shell.
package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ErrBinaryChanged is returned when the cairn binary on disk is no longer
// the one that is running (an upgrade, or the file is gone).
var ErrBinaryChanged = errors.New("cairn was updated")

// Binary is the running cairn executable and the identity of its file
// when the UI started.
type Binary struct {
	Path  string
	dev   uint64
	ino   uint64
	size  int64
	mtime time.Time
}

// ResolveBinary finds the running executable, resolves symlinks and keeps
// the file's identity.
func ResolveBinary() (Binary, error) {
	p, err := os.Executable()
	if err != nil {
		return Binary{}, err
	}
	return resolveBinary(p)
}

func resolveBinary(p string) (Binary, error) {
	p, err := filepath.EvalSymlinks(p)
	if err != nil {
		return Binary{}, err
	}
	p, err = filepath.Abs(p)
	if err != nil {
		return Binary{}, err
	}
	b := Binary{Path: p}
	if err := b.stat(&b); err != nil {
		return Binary{}, err
	}
	return b, nil
}

func (b Binary) stat(into *Binary) error {
	fi, err := os.Stat(b.Path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: no file identity", b.Path)
	}
	into.dev, into.ino = uint64(st.Dev), st.Ino // Dev is not uint64 on every platform
	into.size, into.mtime = fi.Size(), fi.ModTime()
	return nil
}

// Check refuses when the file at Path is not the file the UI started
// from, with the sentence that tells the user to restart surface
// ("ui" or "web").
func (b Binary) Check(surface string) error {
	var now Binary
	if b.Path == "" || b.stat(&now) != nil ||
		now.dev != b.dev || now.ino != b.ino || now.size != b.size || !now.mtime.Equal(b.mtime) {
		return fmt.Errorf("%w; restart cairn %s", ErrBinaryChanged, surface)
	}
	return nil
}
