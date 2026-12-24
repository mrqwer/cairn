//go:build unix

package ui

import (
	"os"

	"golang.org/x/sys/unix"
)

// termCols is f's terminal width in columns (0 when unknown).
func termCols(f *os.File) int {
	ws, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return 0
	}
	return int(ws.Col)
}
