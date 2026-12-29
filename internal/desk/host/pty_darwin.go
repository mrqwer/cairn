package host

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	ioctlGetTermios = unix.TIOCGETA
	ioctlSetTermios = unix.TIOCSETA
)

func ioctl(fd, req, arg uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg); e != 0 {
		return e
	}
	return nil
}

// openPty opens a new pty master (posix_openpt, grantpt, unlockpt) and
// returns it with its slave's path (ptsname).
func openPty() (*os.File, string, error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, "", err
	}
	var name [128]byte
	ctl(m, func(f int) {
		fd := uintptr(f)
		err = ioctl(fd, unix.TIOCPTYGRANT, 0)
		if err == nil {
			err = ioctl(fd, unix.TIOCPTYUNLK, 0)
		}
		if err == nil {
			err = ioctl(fd, unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0])))
		}
	})
	if i := bytes.IndexByte(name[:], 0); err == nil && i > 0 {
		return m, string(name[:i]), nil
	}
	if err == nil {
		err = syscall.EINVAL
	}
	_ = m.Close()
	return nil, "", err
}
