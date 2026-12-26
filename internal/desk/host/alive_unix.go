//go:build unix

package host

import (
	"errors"

	"golang.org/x/sys/unix"
)

// alive reports whether pid runs and, when start is known, is the process
// that started then.
func alive(pid int, start string) bool {
	if pid <= 0 {
		return false
	}
	if err := unix.Kill(pid, 0); err != nil && !errors.Is(err, unix.EPERM) {
		return false
	}
	return start == "" || procStart(pid) == start
}
