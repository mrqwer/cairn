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

// stopSelf stops the process with SIGTSTP. Once os/signal has watched
// SIGTSTP the Go runtime keeps its own handler, which would swallow the
// signal, so the default action is put back for the stop and the runtime's
// handler restored after it, when the process continues.
//
// The signal goes to the calling thread only (tgkill): a stop signal to one
// thread stops the whole process, and the caller stops before the syscall
// returns, so raw mode is never re-entered before the shell has the
// terminal. kill(2) to the group could hand the stop to another thread and
// return first, and a second signal sent after it would stop the process
// again once it is continued.
func stopSelf() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var dfl, old kernelSigaction // dfl.handler 0 is SIG_DFL
	if _, _, e := unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(unix.SIGTSTP), uintptr(unsafe.Pointer(&dfl)), uintptr(unsafe.Pointer(&old)), unsafe.Sizeof(dfl.mask), 0, 0); e != 0 {
		return e
	}
	err := unix.Tgkill(unix.Getpid(), unix.Gettid(), unix.SIGTSTP)
	_, _, _ = unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(unix.SIGTSTP), uintptr(unsafe.Pointer(&old)), 0, unsafe.Sizeof(old.mask), 0, 0)
	return err
}
