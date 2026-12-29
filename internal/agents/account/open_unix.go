//go:build !windows

package account

import "golang.org/x/sys/unix"

const (
	oNoFollow = unix.O_NOFOLLOW
	oNonBlock = unix.O_NONBLOCK
)
