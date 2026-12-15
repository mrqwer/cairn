package term

import "golang.org/x/sys/unix"

// IoctlGetTermios and IoctlSetTermios are the termios get and set ioctl
// requests of this OS.
const (
	IoctlGetTermios = unix.TCGETS
	IoctlSetTermios = unix.TCSETS
)

// wakePipe opens a close-on-exec, non-blocking pipe.
func wakePipe(p *[2]int) error { return unix.Pipe2(p[:], unix.O_CLOEXEC|unix.O_NONBLOCK) }
