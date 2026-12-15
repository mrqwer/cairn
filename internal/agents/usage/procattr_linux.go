package usage

import "syscall"

// groupKilledWithParent: its own process group, killed when cairn dies.
func groupKilledWithParent() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}
