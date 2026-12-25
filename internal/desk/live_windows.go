//go:build windows

package desk

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// processLive reports whether pid runs. started is its creation time as claude
// writes it (100 ns units since 1601): another one means a reused pid.
func processLive(pid int, started string) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var code uint32
	const stillActive = 259
	if windows.GetExitCodeProcess(h, &code) != nil || code != stillActive {
		return false
	}
	want, err := strconv.ParseInt(started, 10, 64)
	if err != nil {
		return true
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return true
	}
	return int64(created.HighDateTime)<<32|int64(created.LowDateTime) == want
}
