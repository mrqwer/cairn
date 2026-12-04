//go:build linux

package fsx

import "golang.org/x/sys/unix"

// SetLink replaces the hard-link function and returns a restore function.
func SetLink(f func(oldname, newname string) error) (restore func()) {
	old := link
	link = f
	return func() { link = old }
}

// SetOpenat2 replaces the openat2 syscall and returns a restore function.
func SetOpenat2(f func(dirfd int, path string, how *unix.OpenHow) (int, error)) (restore func()) {
	old := openat2
	openat2 = f
	return func() { openat2 = old }
}

// SetRenameat replaces the renameat syscall and returns a restore function.
func SetRenameat(f func(olddirfd int, oldpath string, newdirfd int, newpath string) error) (restore func()) {
	old := renameat
	renameat = f
	return func() { renameat = old }
}
