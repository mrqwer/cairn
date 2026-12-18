// Package keychain reads generic passwords from the macOS Keychain through
// security(1): argv only (no shell), the password only in the returned
// bytes, never in an error or on a terminal.
package keychain

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/execx"
)

// ErrNotFound is a service the Keychain holds no item for.
var ErrNotFound = errors.New("not in the keychain")

// notFound is security's exit status for a missing item
// (errSecItemNotFound).
const notFound = 44

// ClaudeService is the Keychain service Claude Code keeps a login under on
// macOS: "Claude Code-credentials", followed by "-" and the first 8 hex
// digits of the SHA-256 of CLAUDE_CONFIG_DIR when that is set (configDir
// not empty).
func ClaudeService(configDir string) string {
	s := "Claude Code-credentials"
	if configDir != "" {
		sum := sha256.Sum256([]byte(configDir))
		s += "-" + hex.EncodeToString(sum[:])[:8]
	}
	return s
}

// FindArgs is the security argv (after the binary) printing the password
// of service; HasArgs the one that only finds the item (its attributes
// are printed, never the password, and discarded).
func FindArgs(service string) []string {
	return []string{"find-generic-password", "-s", service, "-w"}
}

// HasArgs: see FindArgs.
func HasArgs(service string) []string { return []string{"find-generic-password", "-s", service} }

// testRunner, when set, replaces every runner (SetRunnerForTest).
var testRunner execx.Runner

// SetRunnerForTest makes every lookup use r, so no test reaches a real
// Keychain; only _test.go files may call it. It returns a restore func.
func SetRunnerForTest(r execx.Runner) (restore func()) {
	old := testRunner
	testRunner = r
	return func() { testRunner = old }
}

// NotFoundRunner answers every lookup "no such item" (for tests).
type NotFoundRunner struct{}

// Run implements execx.Runner.
func (NotFoundRunner) Run(context.Context, string, ...string) ([]byte, error) {
	return nil, fmt.Errorf("exit status %d", notFound)
}

// run asks security; a ctx without a deadline gets 30 s (macOS may ask
// the user first).
func run(ctx context.Context, r execx.Runner, args []string) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	if testRunner != nil {
		r = testRunner
	}
	out, err := r.Run(ctx, "security", args...)
	if err == nil {
		return out, nil
	}
	var ee *exec.ExitError
	if (errors.As(err, &ee) && ee.ExitCode() == notFound) || strings.HasSuffix(err.Error(), fmt.Sprintf("exit status %d", notFound)) {
		return nil, ErrNotFound
	}
	// Only the error itself: the output may hold part of an item.
	return nil, fmt.Errorf("keychain: security %s %q: %v", args[0], args[2], err)
}

// Find returns the password of service, without the trailing newline
// security prints; ErrNotFound when there is no item.
func Find(ctx context.Context, r execx.Runner, service string) ([]byte, error) {
	out, err := run(ctx, r, FindArgs(service))
	if err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out, []byte("\n")), nil
}

// Has reports whether the Keychain holds an item for service.
func Has(ctx context.Context, r execx.Runner, service string) bool {
	_, err := run(ctx, r, HasArgs(service))
	return err == nil
}
