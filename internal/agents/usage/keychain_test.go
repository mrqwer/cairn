package usage

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/keychain"
)

// No test reads a real Keychain (the macOS CI runner has one).
func init() {
	keychain.SetRunnerForTest(keychain.NotFoundRunner{})
}

// TestClaudeKeychainOnMacOS: on darwin a claude login without a
// credentials file comes from the Keychain item Claude Code writes: the
// plain service for main, the CLAUDE_CONFIG_DIR-hashed one for an
// account. Off darwin the Keychain is never asked.
func TestClaudeKeychainOnMacOS(t *testing.T) {
	s, _, _ := claudeServer(t, 200, `{"five_hour":{"utilization":10}}`)
	item := `{"claudeAiOauth":{"accessToken":"` + secret + `","expiresAt":` + strconv.FormatInt(now.Add(time.Hour).UnixMilli(), 10) + `,"subscriptionType":"pro"}}`
	var asked []string
	kc := func(_ context.Context, svc string) ([]byte, error) {
		asked = append(asked, svc)
		return []byte(item), nil
	}
	f := Fetcher{Client: s.Client(), ClaudeURL: s.URL, Now: func() time.Time { return now }, GOOS: "darwin", Keychain: kc}
	main := claudeTarget(t, "main")
	if a := f.Fetch(context.Background(), main); a.State != StateOK || a.Plan != "pro" {
		t.Fatalf("main: %+v", a)
	}
	work := claudeTarget(t, "work")
	work.EnvVar, work.Env = "CLAUDE_CONFIG_DIR", []string{"CLAUDE_CONFIG_DIR=" + work.Dir}
	a := f.Fetch(context.Background(), work)
	if a.State != StateOK || len(asked) != 2 || asked[0] != "Claude Code-credentials" || asked[1] != keychain.ClaudeService(work.Dir) {
		t.Fatalf("work: %+v asked %q", a, asked)
	}
	noSecret(t, a)
	// A credentials file still wins.
	creds(t, work, now.Add(time.Hour).UnixMilli(), 0o600)
	if a := f.Fetch(context.Background(), work); a.State != StateOK || len(asked) != 2 {
		t.Fatalf("file: %+v asked %q", a, asked)
	}
	// No item: logged out; another failure: an error without the item.
	f.Keychain = func(context.Context, string) ([]byte, error) { return nil, keychain.ErrNotFound }
	if a := f.Fetch(context.Background(), main); a.State != StateLoggedOut {
		t.Fatalf("no item: %+v", a)
	}
	f.Keychain = func(context.Context, string) ([]byte, error) {
		return nil, errors.New("keychain: security find-generic-password: exit status 51")
	}
	if a := f.Fetch(context.Background(), main); a.State != StateError || a.Note == "" {
		t.Fatalf("failure: %+v", a)
	}
	// Off macOS the Keychain is never asked.
	f.GOOS, asked = "linux", nil
	f.Keychain = kc
	if a := f.Fetch(context.Background(), claudeTarget(t, "main")); a.State != StateLoggedOut || len(asked) != 0 {
		t.Fatalf("linux: %+v asked %q", a, asked)
	}
}

// TestKeychainTimeoutBacksOff: a Keychain that does not answer (a prompt
// nobody sees in a background refresh) fails within keychainTimeout, and
// the next refreshes skip it for keychainBackoff instead of blocking again.
func TestKeychainTimeoutBacksOff(t *testing.T) {
	oldT := keychainTimeout
	t.Cleanup(func() { keychainTimeout = oldT; keychainLocked.Delete("svc-locked") })
	keychainTimeout = 20 * time.Millisecond
	calls := 0
	clock := now
	f := Fetcher{Now: func() time.Time { return clock }, Keychain: func(ctx context.Context, _ string) ([]byte, error) {
		calls++
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	start := time.Now()
	if _, err := f.keychain(context.Background(), "svc-locked"); !errors.Is(err, errKeychainLocked) || time.Since(start) > 2*time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
	if _, err := f.keychain(context.Background(), "svc-locked"); !errors.Is(err, errKeychainLocked) || calls != 1 {
		t.Fatalf("not backed off: %v, %d calls", err, calls)
	}
	clock = clock.Add(keychainBackoff + time.Second)
	f.Keychain = func(context.Context, string) ([]byte, error) { calls++; return []byte("x"), nil }
	if b, err := f.keychain(context.Background(), "svc-locked"); err != nil || string(b) != "x" || calls != 2 {
		t.Fatalf("after the backoff: %q %v %d", b, err, calls)
	}
}
