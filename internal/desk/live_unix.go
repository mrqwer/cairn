//go:build unix

package desk

import (
	"errors"

	"golang.org/x/sys/unix"
)

// processLive reports whether pid runs; a reused pid is not told apart here.
func processLive(pid int, _ string) bool {
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}
