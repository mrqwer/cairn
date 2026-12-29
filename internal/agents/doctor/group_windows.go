package doctor

import "os/exec"

// killGroup: ponytail: Windows has no process groups to kill here; the
// probe alone is killed (exec's default) and WaitDelay bounds the wait.
func killGroup(*exec.Cmd) {}
