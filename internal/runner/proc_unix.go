//go:build unix

package runner

import (
	"os/exec"
	"sync"
	"syscall"
)

// procGroup puts the child in its own process group so Stop and cleanup
// reach every process it started.
type procGroup struct {
	mu   sync.Mutex
	pgid int
	done bool
}

func newProcGroup(cmd *exec.Cmd) *procGroup {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &procGroup{}
}

func (g *procGroup) attach(cmd *exec.Cmd) error {
	g.mu.Lock()
	g.pgid = cmd.Process.Pid
	g.mu.Unlock()
	return nil
}

func (g *procGroup) kill() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.done && g.pgid > 0 {
		_ = syscall.Kill(-g.pgid, syscall.SIGKILL)
	}
}

// release forgets the group so a later kill cannot hit a reused pgid.
func (g *procGroup) release() {
	g.mu.Lock()
	g.done = true
	g.mu.Unlock()
}
