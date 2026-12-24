//go:build windows

package runner

import (
	"time"

	"golang.org/x/sys/windows"
)

const stillActive = 259

func processGone(pid int, timeout time.Duration, _ bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			return true
		}
		var code uint32
		err = windows.GetExitCodeProcess(h, &code)
		_ = windows.CloseHandle(h)
		if err == nil && code != stillActive {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}
