//go:build windows

package desk

import (
	"errors"
	"fmt"
	"strconv"
	"unsafe"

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
	at, ok := createdAt(h)
	return !ok || at == want
}

func createdAt(h windows.Handle) (int64, bool) {
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	return int64(created.HighDateTime)<<32 | int64(created.LowDateTime), true
}

// endProcess ends pid, only when it is surely the process created at started.
func endProcess(pid int, started string) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("end claude (pid %d): %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	want, err := strconv.ParseInt(started, 10, 64)
	if at, ok := createdAt(h); err != nil || !ok || at != want {
		return errors.New("cannot tell claude's process for sure; close it in the terminal")
	}
	if err := windows.TerminateProcess(h, 1); err != nil {
		return fmt.Errorf("end claude (pid %d): %w", pid, err)
	}
	return nil
}

// parentPIDs is the parent of every running process.
func parentPIDs() map[int]int {
	out := map[int]int{}
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer func() { _ = windows.CloseHandle(h) }()
	e := windows.ProcessEntry32{}
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(h, &e); err == nil; err = windows.Process32Next(h, &e) {
		out[int(e.ProcessID)] = int(e.ParentProcessID)
	}
	return out
}
