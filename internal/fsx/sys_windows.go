//go:build windows

package fsx

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// ONonblock is O_NONBLOCK (0 on Windows): opening a FIFO does not hang.
const ONonblock = 0

// OpenNoFollow is os.OpenFile refusing a symlink, junction or other reparse
// point as the last component with an error matching syscall.ELOOP, as
// O_NOFOLLOW does on Unix.
//
// ponytail: Lstat then open, so a same-user process can swap the file for a
// link in between (see the note in beneath_windows.go).
func OpenNoFollow(name string, flag int, perm fs.FileMode) (*os.File, error) {
	if fi, err := os.Lstat(name); err == nil && reparse(fi) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: syscall.ELOOP}
	}
	return os.OpenFile(name, flag, perm)
}

// Flock operations (flock(2) semantics; see Flock).
const (
	LockSh = 1
	LockEx = 2
	LockNB = 4
	LockUn = 8
)

// ErrWouldBlock is what Flock returns when LockNB finds the lock taken.
var ErrWouldBlock error = windows.ERROR_LOCK_VIOLATION

// lockOffsetHigh places the one locked byte far past any real content:
// Windows locks are mandatory, so locking the content itself would stop
// other handles from reading the file (lock files that hold a pid, the
// history file appended under its lock).
const lockOffsetHigh = 0x7fffffff

// Flock emulates flock(2) on f with LockFileEx: one byte at a fixed offset,
// shared or exclusive, failing at once with ErrWouldBlock under LockNB. As
// with flock, closing f (or the process dying) releases it.
func Flock(f *os.File, how int) error {
	h := windows.Handle(f.Fd())
	ol := windows.Overlapped{OffsetHigh: lockOffsetHigh}
	if how&LockUn != 0 {
		return windows.UnlockFileEx(h, 0, 1, 0, &ol)
	}
	var flags uint32
	if how&LockEx != 0 {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if how&LockNB != 0 {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	return windows.LockFileEx(h, flags, 0, 1, 0, &ol)
}

// OwnedByOther is always false on Windows: per-user dirs live under the
// user's profile, whose ACL already keeps other users out.
func OwnedByOther(fs.FileInfo) bool { return false }

// SyncDir is a no-op: Windows cannot fsync a directory (NTFS journals
// the rename itself).
func SyncDir(string) error { return nil }

// Path joins Dir with the absolute path p, never escaping Dir. With Dir
// "/" or "" (the real system) an absolute p (C:\x, \\host\share\x) is
// used as is; under any other Dir p's volume is dropped, so C:\x and \x
// both land at Dir\x.
func (r Root) Path(p string) string {
	if (r.Dir == "" || r.Dir == "/" || r.Dir == `\`) && filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	// Clean with slash semantics after dropping the volume: filepath.Clean
	// would read a leading `\/` or `//` as a UNC volume and keep its "..".
	rest := path.Clean("/" + filepath.ToSlash(p[len(filepath.VolumeName(p)):]))
	return filepath.Join(r.Dir, filepath.FromSlash(rest))
}
