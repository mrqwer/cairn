//go:build unix

package runner

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// processGone reports whether pid is dead within timeout. With reaped it must
// be gone entirely (no zombie): our own child must have been waited for.
// Without it, a zombie waiting on some other parent counts as dead.
func processGone(pid int, timeout time.Duration, reaped bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return true
		}
		if !reaped {
			if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
				if f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:])); len(f) > 0 && f[0] == "Z" {
					return true
				}
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}
