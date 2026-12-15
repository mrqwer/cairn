package term

import "golang.org/x/sys/unix"

// stopSelf stops the process with SIGSTOP, which no handler can catch
// (darwin has no tgkill: the signal goes to the process). Stop calls it
// only when canStop says a shell can continue the process.
func stopSelf() error { return unix.Kill(unix.Getpid(), unix.SIGSTOP) }
