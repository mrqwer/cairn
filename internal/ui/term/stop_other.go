//go:build !(linux && (amd64 || arm64))

package term

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// stopSelf stops the process. Without a known sigaction layout the
// runtime's SIGTSTP handler cannot be set aside, so SIGSTOP is used, which
// no handler can catch. Stop calls it only when canStop says a shell can
// continue the process; the signal goes to the calling thread so the stop
// happens before it returns.
func stopSelf() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	return unix.Tgkill(unix.Getpid(), unix.Gettid(), unix.SIGSTOP)
}
