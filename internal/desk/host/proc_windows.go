package host

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// stillActive is GetExitCodeProcess's code of a running process.
const stillActive = 259

// procStart is pid's creation time in 100 ns units since 1601, or "".
func procStart(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if at, ok := createdAt(h); ok {
		return strconv.FormatInt(at, 10)
	}
	return ""
}

// alive reports whether pid runs and, when start is known, is the process
// that started then.
func alive(pid int, start string) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != stillActive {
		return false
	}
	if start == "" {
		return true
	}
	at, ok := createdAt(h)
	return ok && strconv.FormatInt(at, 10) == start
}

// createdAt is h's creation time in 100 ns units since 1601.
func createdAt(h windows.Handle) (int64, bool) {
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	return int64(created.HighDateTime)<<32 | int64(created.LowDateTime), true
}
