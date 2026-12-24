//go:build windows

package conv

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// holderStamp is written after the pid in a lock file: this process's
// creation time. Windows has no boot id; the creation time tells a reused
// pid apart from the holder, across reboots too.
func holderStamp() string { return startStamp(windows.CurrentProcess()) }

// holderLive reports whether pid is a running process created at stamp.
func holderLive(pid int, stamp string) bool {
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
	return stamp != "" && startStamp(h) == stamp
}

// startStamp is the creation time of process h in nanoseconds ("" when
// unknown).
func startStamp(h windows.Handle) string {
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return ""
	}
	return strconv.FormatInt(created.Nanoseconds(), 10)
}
