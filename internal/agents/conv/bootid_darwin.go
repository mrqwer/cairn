//go:build darwin

package conv

import (
	"strings"

	"golang.org/x/sys/unix"
)

// readBootID is macOS's boot session UUID (a new one every boot).
func readBootID() string {
	s, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}
