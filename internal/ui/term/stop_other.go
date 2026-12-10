//go:build !(linux && (amd64 || arm64))

package term

import "golang.org/x/sys/unix"

// stopSelf stops the process group. Without a known sigaction layout the
// runtime's SIGTSTP handler cannot be set aside, so SIGSTOP is used, which
// no handler can catch.
func stopSelf() error { return unix.Kill(0, unix.SIGSTOP) }
