//go:build !darwin

package conv

import (
	"os"
	"strings"
)

// readBootID is the Linux kernel's boot id.
func readBootID() string {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
