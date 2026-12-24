//go:build unix

package conv

import (
	"errors"

	"golang.org/x/sys/unix"
)

// holderStamp is written after the pid in a lock file: the boot id, so a
// pid from an earlier boot is not mistaken for a live holder.
func holderStamp() string { return bootID() }

// holderLive reports whether the lock file's pid and stamp name a running
// process of this boot (kill -0).
func holderLive(pid int, stamp string) bool {
	if stamp != bootID() {
		return false
	}
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}
