package execx

import (
	"syscall"

	"github.com/mrqwer/cairn/v3/internal/events"
)

// execve replaces the process (a seam for tests).
var execve = syscall.Exec

// Exec replaces the process with path argv env, after announcing on the
// change bus what this process wrote (an exec never returns to main's
// flush at exit). Every exec of cairn goes through it.
func Exec(path string, argv, env []string) error {
	events.FlushPending()
	return execve(path, argv, env)
}

// SetExecForTest replaces the exec itself (the bus flush still runs);
// the returned func restores it.
func SetExecForTest(f func(path string, argv, env []string) error) (restore func()) {
	old := execve
	execve = f
	return func() { execve = old }
}
