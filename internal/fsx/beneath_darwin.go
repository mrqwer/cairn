package fsx

import (
	"io/fs"

	"golang.org/x/sys/unix"
)

// openAt2: darwin has no openat2; OpenBeneath then walks the components
// with O_NOFOLLOW.
func openAt2(int, string, int, fs.FileMode) (int, error) { return -1, unix.ENOSYS }
