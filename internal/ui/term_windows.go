//go:build windows

package ui

import (
	"os"

	"golang.org/x/sys/windows"
)

// termCols is f's console width in columns (0 when unknown).
func termCols(f *os.File) int {
	var info windows.ConsoleScreenBufferInfo
	if windows.GetConsoleScreenBufferInfo(windows.Handle(f.Fd()), &info) != nil {
		return 0
	}
	return int(info.Window.Right-info.Window.Left) + 1
}
