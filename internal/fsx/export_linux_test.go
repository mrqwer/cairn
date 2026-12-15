package fsx

import "golang.org/x/sys/unix"

// SetOpenat2 replaces the openat2 syscall and returns a restore function.
func SetOpenat2(f func(dirfd int, path string, how *unix.OpenHow) (int, error)) (restore func()) {
	old := openat2
	openat2 = f
	return func() { openat2 = old }
}
