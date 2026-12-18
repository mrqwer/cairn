package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/plan"
)

// Seams for tests.
var (
	// goos is the OS: what cairn web --phone and the services say differs
	// on macOS.
	goos    = runtime.GOOS
	exePath = os.Executable
	// hostRunner runs the user side's commands (systemctl --user, launchctl).
	hostRunner execx.Runner = execx.OSRunner{}
)

// sysRoot is the whole file system, read outside the user's directories.
var sysRoot = fsx.Root{Dir: "/"}

func ctxOf(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// selfPath is the cairn binary, symlinks resolved, checked to be safe to
// embed in a unit file.
func selfPath() (string, error) {
	exe, err := exePath()
	if err != nil {
		return "", err
	}
	p, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	if err := plan.CheckSelfPath(p); err != nil {
		return "", err
	}
	return p, nil
}

// stdinTTY reports whether cmd's standard input is a terminal that can
// answer a confirmation (a seam for tests).
var stdinTTY = func(*cobra.Command) bool { return isTerminal(os.Stdin) }

// resolveExisting is p with symlinks resolved in its longest existing
// prefix; the rest (a target not written yet) is kept as it is.
func resolveExisting(p string) string {
	rest := ""
	for dir := p; ; dir = filepath.Dir(dir) {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, rest)
		}
		if parent := filepath.Dir(dir); parent == dir {
			return p
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}
