package term

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// IoctlGetTermios and IoctlSetTermios are the termios get and set ioctl
// requests of this OS.
const (
	IoctlGetTermios = unix.TIOCGETA
	IoctlSetTermios = unix.TIOCSETA
)

// wakePipe opens a close-on-exec, non-blocking pipe (darwin has no pipe2;
// the fork lock keeps a concurrent exec from inheriting the ends).
func wakePipe(p *[2]int) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := unix.Pipe(p[:]); err != nil {
		return err
	}
	for _, fd := range p {
		unix.CloseOnExec(fd)
		if err := unix.SetNonblock(fd, true); err != nil {
			_ = unix.Close(p[0])
			_ = unix.Close(p[1])
			return err
		}
	}
	return nil
}
