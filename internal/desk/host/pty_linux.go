package host

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

const (
	ioctlGetTermios = unix.TCGETS
	ioctlSetTermios = unix.TCSETS
)

// openPty opens a new pty master and returns it with its slave's path.
func openPty() (*os.File, string, error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, "", err
	}
	var n uint32
	ctl(m, func(fd int) {
		if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err == nil { // unlockpt
			n, err = unix.IoctlGetUint32(fd, unix.TIOCGPTN) // ptsname
		}
	})
	if err != nil {
		_ = m.Close()
		return nil, "", err
	}
	return m, "/dev/pts/" + strconv.FormatUint(uint64(n), 10), nil
}
