package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/execx"
)

// runHost runs cairn args with stdin and returns its combined output.
func runHost(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	return runHostCtx(t, context.Background(), strings.NewReader(stdin), args...)
}

func runHostCtx(t *testing.T, ctx context.Context, in io.Reader, args ...string) (string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetIn(in)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	return buf.String(), err
}

// hostTestEnv points HOME and the XDG directories at a fresh temp dir.
func hostTestEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	for env, sub := range map[string]string{
		"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data",
		"XDG_CACHE_HOME": "cache", "XDG_RUNTIME_DIR": "run",
	} {
		t.Setenv(env, filepath.Join(dir, sub))
	}
	// A change-bus write of a goroutine still finishing (a server's last
	// event) can land while t.TempDir is removed; on macOS that fails the
	// test with "directory not empty". Clear the runtime dir first, until
	// it stays gone.
	t.Cleanup(func() {
		rt := filepath.Join(dir, "run")
		for range 20 {
			if os.RemoveAll(rt) == nil {
				if _, err := os.Stat(rt); os.IsNotExist(err) {
					return
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	// cairn up reads the user manager's environment: never the real one.
	old := sessionEnvRunner
	t.Cleanup(func() { sessionEnvRunner = old })
	sessionEnvRunner = &execx.FakeRunner{Responses: map[string]execx.Response{
		"systemctl --user show-environment": {Out: []byte("WAYLAND_DISPLAY=wayland-test\n")}}}
	return dir
}

func setTTY(t *testing.T, v bool) {
	t.Helper()
	old := stdinTTY
	stdinTTY = func(*cobra.Command) bool { return v }
	t.Cleanup(func() { stdinTTY = old })
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exitCode(err error) int {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	if err != nil {
		return -1
	}
	return 0
}

// hubExit is err's exit code: 0 for nil, 1 for a plain error.
func hubExit(err error) int {
	var ee *ExitError
	if err == nil {
		return 0
	}
	if errors.As(err, &ee) {
		return ee.Code
	}
	return 1
}
