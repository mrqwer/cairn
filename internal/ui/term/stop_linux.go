//go:build linux && (amd64 || arm64)

package term

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// kernelSigaction is struct sigaction as rt_sigaction(2) takes it on
// linux/amd64 and linux/arm64.
type kernelSigaction struct {
	handler  uintptr
	flags    uintptr
	restorer uintptr
	mask     uint64
}

// stopSelf stops the process group with SIGTSTP. Once os/signal has
// watched SIGTSTP the Go runtime keeps its own handler, which would
// swallow the signal, so the default action is put back for the kill and
// the runtime's handler restored after it, when the process continues.
//
// kill(2) to the group may pick another thread of this process to take the
// stop and return first, which would re-enter raw mode before the shell
// gets the terminal; the extra tgkill(2) to the calling thread makes the
// stop happen before this function returns. The SIGCONT that ends the stop
// discards whichever of the two is still pending.
func stopSelf() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var dfl, old kernelSigaction // dfl.handler 0 is SIG_DFL
	if _, _, e := unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(unix.SIGTSTP), uintptr(unsafe.Pointer(&dfl)), uintptr(unsafe.Pointer(&old)), unsafe.Sizeof(dfl.mask), 0, 0); e != 0 {
		return e
	}
	err := unix.Kill(0, unix.SIGTSTP)
	if err == nil {
		err = unix.Tgkill(unix.Getpid(), unix.Gettid(), unix.SIGTSTP)
	}
	_, _, _ = unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(unix.SIGTSTP), uintptr(unsafe.Pointer(&old)), 0, unsafe.Sizeof(old.mask), 0, 0)
	return err
}
