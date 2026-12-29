//go:build !windows

package doctor

import (
	"os/exec"
	"syscall"
)

// killGroup runs cmd in its own process group, killed whole when ctx ends.
func killGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The group id is the child's pid (Setpgid).
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
