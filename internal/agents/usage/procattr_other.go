//go:build !linux

package usage

import "syscall"

// groupKilledWithParent: its own process group (no parent-death signal off
// linux; the group is still killed when done or when ctx ends).
func groupKilledWithParent() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
