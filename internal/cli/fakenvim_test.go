package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// maybeRunFakeNvim makes the test binary, run under the name "nvim", act
// as cat: it waits on the terminal like an editor, so the real-tmux tests
// see a pane running "nvim" without starting a real editor or reading the
// user's configuration. TestMain calls it first.
func maybeRunFakeNvim() {
	if filepath.Base(os.Args[0]) != "nvim" {
		return
	}
	_, _ = io.Copy(os.Stdout, os.Stdin)
	os.Exit(0)
}

// fakeNvim puts a stand-in "nvim" (this test binary, see maybeRunFakeNvim)
// first on PATH. A copy of cat is no stand-in everywhere: a multi-call
// coreutils (uutils, Ubuntu 25.10 and later) picks the program by its
// name and exits at once as "nvim".
func fakeNvim(t *testing.T) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	dst := filepath.Join(bin, "nvim")
	if err := os.Link(exe, dst); err != nil {
		b, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o755); err != nil { //nolint:gosec // the stand-in must be executable
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}
