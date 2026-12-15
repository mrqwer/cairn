//go:build e2e && !linux

package e2e

import (
	"os"
	"testing"
)

// openPTY: the pty tests run on linux only.
func openPTY(t *testing.T) (ptmx, pts *os.File) {
	t.Helper()
	t.Skip("pty tests run on linux only")
	return nil, nil
}
