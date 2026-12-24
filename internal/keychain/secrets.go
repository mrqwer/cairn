package keychain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Secrets is a store of small secrets in the OS keychain: the macOS Keychain through
// security(1), or the Secret Service (GNOME Keyring, KWallet) through secret-tool(1). A secret
// travels on stdin, never in argv. Windows has none here (its callers keep a file).
type Secrets interface {
	// Name says where secrets go, for status lines ("macOS Keychain").
	Name() string
	Set(ctx context.Context, service, account, label, secret string) error
	// Get returns ErrNotFound when there is no such item.
	Get(ctx context.Context, service, account string) (string, error)
	Delete(ctx context.Context, service, account string) error
}

var testSecrets Secrets

// SetSecretsForTest makes OSSecrets return s (nil: none); only _test.go files may call it. A
// test binary otherwise never reaches the real keychain.
func SetSecretsForTest(s Secrets) (restore func()) {
	old := testSecrets
	testSecrets = s
	return func() { testSecrets = old }
}

// OSSecrets returns this machine's keychain, or nil and why there is none.
func OSSecrets() (Secrets, string) {
	if testing.Testing() {
		if testSecrets == nil {
			return nil, "no keychain in tests"
		}
		return testSecrets, ""
	}
	switch runtime.GOOS {
	case "darwin":
		if p, err := exec.LookPath("security"); err == nil {
			return macSecrets{bin: p}, ""
		}
		return nil, "security(1) not found"
	case "windows":
		return nil, "the Windows Credential Manager is not used yet"
	}
	p, err := exec.LookPath("secret-tool")
	if err != nil {
		return nil, "secret-tool not installed (libsecret-tools / libsecret)"
	}
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		return nil, "no desktop session bus (DBUS_SESSION_BUS_ADDRESS) for the Secret Service"
	}
	return secretTool{bin: p}, ""
}

// runIn runs bin with stdin; a ctx without a deadline gets 20 s (an unlock prompt may show).
func runIn(ctx context.Context, stdin, bin string, args ...string) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		// Only stderr's first line: stdout may hold a secret.
		msg, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n")
		return out.Bytes(), fmt.Errorf("keychain: %s %s: %v %s", bin, args[0], err, msg)
	}
	return out.Bytes(), nil
}

type secretTool struct{ bin string }

func (secretTool) Name() string { return "the Secret Service (secret-tool)" }

func (s secretTool) Set(ctx context.Context, service, account, label, secret string) error {
	_, err := runIn(ctx, secret, s.bin, "store", "--label="+label, "service", service, "account", account)
	return err
}

func (s secretTool) Get(ctx context.Context, service, account string) (string, error) {
	out, err := runIn(ctx, "", s.bin, "lookup", "service", service, "account", account)
	if len(out) == 0 {
		// secret-tool exits 1 with no output for a missing item.
		var ee *exec.ExitError
		if err == nil || errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", ErrNotFound
		}
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (s secretTool) Delete(ctx context.Context, service, account string) error {
	_, err := runIn(ctx, "", s.bin, "clear", "service", service, "account", account)
	return err
}

type macSecrets struct{ bin string }

func (macSecrets) Name() string { return "the macOS Keychain" }

// quoted refuses what security -i's command line cannot carry as is.
func quoted(vs ...string) error {
	for _, v := range vs {
		if v == "" || strings.ContainsAny(v, "\"'\\\n\r") {
			return fmt.Errorf("keychain: value %q cannot be stored", v)
		}
	}
	return nil
}

func (m macSecrets) Set(ctx context.Context, service, account, label, secret string) error {
	if err := quoted(service, account, label, secret); err != nil {
		return err
	}
	// security -i reads the command from stdin, so the secret is not in argv.
	line := fmt.Sprintf("add-generic-password -U -s \"%s\" -a \"%s\" -l \"%s\" -w \"%s\"\n", service, account, label, secret)
	_, err := runIn(ctx, line, m.bin, "-i")
	return err
}

func (m macSecrets) Get(ctx context.Context, service, account string) (string, error) {
	out, err := runIn(ctx, "", m.bin, "find-generic-password", "-s", service, "-a", account, "-w")
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == notFound {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (m macSecrets) Delete(ctx context.Context, service, account string) error {
	_, err := runIn(ctx, "", m.bin, "delete-generic-password", "-s", service, "-a", account)
	return err
}

// MapSecrets is an in-memory Secrets for tests.
type MapSecrets struct {
	mu  sync.Mutex
	M   map[string]string
	Err error // returned by every call when set
}

// Name implements Secrets.
func (*MapSecrets) Name() string { return "the test keychain" }

// Set implements Secrets.
func (s *MapSecrets) Set(_ context.Context, service, account, _, secret string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Err != nil {
		return s.Err
	}
	if s.M == nil {
		s.M = map[string]string{}
	}
	s.M[service+"/"+account] = secret
	return nil
}

// Get implements Secrets.
func (s *MapSecrets) Get(_ context.Context, service, account string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Err != nil {
		return "", s.Err
	}
	v, ok := s.M[service+"/"+account]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

// Delete implements Secrets.
func (s *MapSecrets) Delete(_ context.Context, service, account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.M, service+"/"+account)
	return s.Err
}
