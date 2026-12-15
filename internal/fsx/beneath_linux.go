package fsx

import (
	"io/fs"

	"golang.org/x/sys/unix"
)

// Test seam.
var openat2 = unix.Openat2

func openAt2(bfd int, rel string, flag int, perm fs.FileMode) (int, error) {
	how := unix.OpenHow{
		Flags:   uint64(flag | unix.O_CLOEXEC),
		Mode:    uint64(perm.Perm()),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS,
	}
	for {
		fd, err := openat2(bfd, rel, &how)
		if err != unix.EINTR {
			return fd, err
		}
	}
}
