//go:build unix

package fsx

import (
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ONonblock is O_NONBLOCK (0 on Windows): opening a FIFO does not hang.
const ONonblock = unix.O_NONBLOCK

// OpenNoFollow is os.OpenFile refusing a symlink as the last component
// (O_NOFOLLOW: the error matches syscall.ELOOP).
func OpenNoFollow(name string, flag int, perm fs.FileMode) (*os.File, error) {
	return os.OpenFile(name, flag|unix.O_NOFOLLOW, perm)
}

// Flock operations (flock(2) semantics; see Flock).
const (
	LockSh = unix.LOCK_SH
	LockEx = unix.LOCK_EX
	LockNB = unix.LOCK_NB
	LockUn = unix.LOCK_UN
)

// ErrWouldBlock is what Flock returns when LockNB finds the lock taken.
var ErrWouldBlock error = unix.EWOULDBLOCK

// Flock is flock(2) on f, retried on EINTR.
func Flock(f *os.File, how int) error {
	for {
		if err := unix.Flock(int(f.Fd()), how); err != unix.EINTR {
			return err
		}
	}
}

// OwnedByOther reports whether fi belongs to a user other than this
// process's effective user.
func OwnedByOther(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*unix.Stat_t)
	return ok && int(st.Uid) != os.Geteuid()
}

// SyncDir fsyncs the directory dir, making a rename or link in it
// durable.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// Path joins Dir with the absolute path p, never escaping Dir.
func (r Root) Path(p string) string {
	return filepath.Join(r.Dir, filepath.Clean("/"+p))
}
