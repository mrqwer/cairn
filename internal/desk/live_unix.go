//go:build unix

package desk

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// processLive reports whether pid runs; a reused pid is not told apart here.
func processLive(pid int, _ string) bool {
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}

// endProcess asks pid to end, only when its command line is claude's.
func endProcess(pid int, _ string) error {
	b, err := exec.Command("ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil || !strings.Contains(string(b), "claude") {
		return errors.New("cannot tell claude's process for sure; close it in the terminal")
	}
	if err := unix.Kill(pid, unix.SIGTERM); err != nil {
		return fmt.Errorf("end claude (pid %d): %w", pid, err)
	}
	return nil
}

// parentPIDs is the parent of every running process.
func parentPIDs() map[int]int {
	out := map[int]int{}
	b, _ := exec.Command("ps", "-axo", "pid=,ppid=").Output()
	for l := range strings.Lines(string(b)) {
		var pid, up int
		if _, err := fmt.Sscan(l, &pid, &up); err == nil {
			out[pid] = up
		}
	}
	return out
}
