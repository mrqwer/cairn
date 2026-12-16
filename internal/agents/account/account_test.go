package account_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	agentsdoctor "github.com/mrqwer/cairn/v3/internal/agents/doctor"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func fakeAdapter() adapter.Adapter {
	return adapter.Adapter{Name: "fake", Account: adapter.Account{
		Env: "FAKE_HOME", Base: "~/.fake", Private: []string{".credentials.json", ".claude.json", "policy-limits*"},
		Login: []string{"fake", "login"}, LoggedIn: ".credentials.json", SharedDirs: []string{"sessions"},
		Copy: adapter.AccountCopy{From: "~/.fake.json", To: ".claude.json", KeepKeys: []string{"mcpServers", "projects", "theme"}}}}
}

// home makes a temp HOME with a base dir holding shared entries and a
// login file.
func home(t *testing.T) (string, xdg.Dirs) {
	t.Helper()
	h := t.TempDir()
	base := filepath.Join(h, ".fake")
	must(t, os.MkdirAll(filepath.Join(base, "projects", "p1"), 0o700))
	must(t, os.WriteFile(filepath.Join(base, "projects", "p1", "s.jsonl"), []byte("transcript\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(base, "settings.json"), []byte("{}"), 0o600))
	must(t, os.WriteFile(filepath.Join(base, "policy-limits.json"), []byte("{}"), 0o600))
	must(t, os.WriteFile(filepath.Join(base, ".credentials.json"), []byte("secret"), 0o600))
	return h, xdg.Dirs{Home: h, Data: filepath.Join(h, ".local/share/cairn")}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRefreshLinksSharedEntriesOnly(t *testing.T) {
	h, dirs := home(t)
	a := fakeAdapter()
	dir := account.Dir(dirs, "fake", "work")
	must(t, account.Refresh(a, h, dir))
	if fi, err := os.Stat(filepath.Join(h, ".fake", "sessions")); err != nil || !fi.IsDir() {
		t.Fatalf("missing shared dir not made in base: %v", err)
	}
	for _, n := range []string{"projects", "settings.json", "sessions"} {
		got, err := os.Readlink(filepath.Join(dir, n))
		if err != nil || got != filepath.Join(h, ".fake", n) {
			t.Fatalf("%s: link %q %v", n, got, err)
		}
	}
	for _, n := range []string{".credentials.json", "policy-limits.json"} {
		if _, err := os.Lstat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			t.Fatalf("private %s must not be linked: %v", n, err)
		}
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v %v", fi, err)
	}
	// A new base entry gets its link; an existing private file is kept.
	must(t, os.WriteFile(filepath.Join(h, ".fake", "CLAUDE.md"), []byte("x"), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "settings.json.mine"), []byte("x"), 0o600))
	must(t, os.Remove(filepath.Join(dir, "settings.json")))
	must(t, os.WriteFile(filepath.Join(dir, "settings.json"), []byte("own"), 0o600))
	must(t, account.Refresh(a, h, dir))
	if _, err := os.Readlink(filepath.Join(dir, "CLAUDE.md")); err != nil {
		t.Fatal("new entry not linked")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "settings.json")); string(b) != "own" {
		t.Fatalf("existing entry replaced: %q", b)
	}
}

func TestRemoveKeepsLinkTargets(t *testing.T) {
	h, dirs := home(t)
	a := fakeAdapter()
	dir := account.Dir(dirs, "fake", "work")
	must(t, account.Refresh(a, h, dir))
	must(t, os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte("work login"), 0o600))
	// A link to a directory outside the base too.
	outside := t.TempDir()
	must(t, os.WriteFile(filepath.Join(outside, "keep"), []byte("k"), 0o600))
	must(t, os.Symlink(outside, filepath.Join(dir, "elsewhere")))
	must(t, account.Remove(fakeAdapter(), dirs, dir))
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("dir still there: %v", err)
	}
	for _, p := range []string{".fake/projects/p1/s.jsonl", ".fake/settings.json", ".fake/.credentials.json"} {
		if _, err := os.Stat(filepath.Join(h, p)); err != nil {
			t.Fatalf("link target %s gone: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Fatal("outside target gone")
	}
}

func TestRemoveRefusesOutsideAccountsAndSymlinkDir(t *testing.T) {
	h, dirs := home(t)
	if err := account.Remove(fakeAdapter(), dirs, filepath.Join(h, ".fake")); err == nil {
		t.Fatal("removed a dir outside the accounts dir")
	}
	dir := account.Dir(dirs, "fake", "work")
	must(t, os.MkdirAll(filepath.Dir(dir), 0o700))
	must(t, os.Symlink(filepath.Join(h, ".fake"), dir))
	if err := account.Remove(fakeAdapter(), dirs, dir); err == nil {
		t.Fatal("followed a symlinked account dir")
	}
	if _, err := os.Stat(filepath.Join(h, ".fake", "settings.json")); err != nil {
		t.Fatal("base touched")
	}
}

func TestSeedKeepsOnlyAllowedKeys(t *testing.T) {
	h, dirs := home(t)
	a := fakeAdapter()
	must(t, os.WriteFile(filepath.Join(h, ".fake.json"),
		[]byte(`{"mcpServers":{"x":{"command":"y"}},"oauthAccount":{"email":"a@b"},"userID":"u1","primaryApiKey":"sk-1",`+
			`"customApiKeyResponses":{"approved":["x"]},"futureToken":"t","projects":{"/p":{"trust":true}}}`), 0o600))
	dir := account.Dir(dirs, "fake", "work")
	must(t, account.Refresh(a, h, dir))
	must(t, account.Seed(a, h, dir))
	b, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	must(t, err)
	var m map[string]json.RawMessage
	must(t, json.Unmarshal(b, &m))
	if len(m) != 2 || m["mcpServers"] == nil || m["projects"] == nil {
		t.Fatalf("seeded %s", b)
	}
	if fi, _ := os.Stat(filepath.Join(dir, ".claude.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	// Never replaced.
	must(t, os.WriteFile(filepath.Join(dir, ".claude.json"), []byte("{}"), 0o600))
	must(t, account.Seed(a, h, dir))
	if b, _ := os.ReadFile(filepath.Join(dir, ".claude.json")); string(b) != "{}" {
		t.Fatalf("replaced: %s", b)
	}
	// No source: nothing.
	dir2 := account.Dir(dirs, "fake", "other")
	must(t, os.Remove(filepath.Join(h, ".fake.json")))
	must(t, account.Refresh(a, h, dir2))
	must(t, account.Seed(a, h, dir2))
	if _, err := os.Lstat(filepath.Join(dir2, ".claude.json")); !os.IsNotExist(err) {
		t.Fatal("seeded from nothing")
	}
}

// TestPrivateFilesNeverOpened makes every private file a FIFO: opening
// one for reading would block, so the operations finishing proves they only
// check existence.
func TestPrivateFilesNeverOpened(t *testing.T) {
	h, dirs := home(t)
	a := fakeAdapter()
	dir := account.Dir(dirs, "fake", "work")
	must(t, account.Refresh(a, h, dir))
	for _, p := range []string{filepath.Join(h, ".fake", ".credentials.json"), filepath.Join(h, ".fake", "policy-limits.json"),
		filepath.Join(dir, ".credentials.json"), filepath.Join(dir, ".claude.json"), filepath.Join(dir, "policy-limits.x")} {
		_ = os.Remove(p)
		must(t, unix.Mkfifo(p, 0o600))
	}
	done := make(chan []agentsdoctor.Finding, 1)
	go func() {
		_ = account.Refresh(a, h, dir)
		_ = account.Seed(a, h, dir)
		in := account.LoggedIn(a, dir) && account.LoggedIn(a, filepath.Join(h, ".fake"))
		fs := account.Check(a, h, "work", dir)
		if !in {
			fs = nil
		}
		_ = account.Remove(fakeAdapter(), dirs, dir)
		done <- fs
	}()
	select {
	case fs := <-done:
		if fs == nil {
			t.Fatal("a FIFO login file must count as logged in")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a private file was opened (blocked on a FIFO)")
	}
}

func TestCheck(t *testing.T) {
	h, dirs := home(t)
	a := fakeAdapter()
	dir := account.Dir(dirs, "fake", "work")
	level := func(fs []agentsdoctor.Finding, check string) string {
		for _, f := range fs {
			if f.Check == check {
				return f.Level + " " + f.Detail
			}
		}
		return ""
	}
	fs := account.Check(a, h, "work", dir)
	if !strings.HasPrefix(level(fs, "account-dir"), "warn") {
		t.Fatalf("missing dir: %+v", fs)
	}
	must(t, account.Refresh(a, h, dir))
	fs = account.Check(a, h, "work", dir)
	if !strings.HasPrefix(level(fs, "account-dir"), "ok") || !strings.HasPrefix(level(fs, "account-login"), "warn") ||
		!strings.HasPrefix(level(fs, "account-links"), "ok") {
		t.Fatalf("fresh: %+v", fs)
	}
	must(t, os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte("x"), 0o600))
	must(t, os.WriteFile(filepath.Join(h, ".fake", "new.json"), []byte("x"), 0o600))
	must(t, os.Symlink("/etc", filepath.Join(dir, "etc")))
	fs = account.Check(a, h, "work", dir)
	if !strings.HasPrefix(level(fs, "account-login"), "ok") || !strings.Contains(level(fs, "account-links"), "new.json") ||
		!strings.HasPrefix(level(fs, "account-links"), "warn") || !strings.Contains(level(fs, "account-outside"), "etc") {
		t.Fatalf("after changes: %+v", fs)
	}
}

func TestRegistry(t *testing.T) {
	r, err := account.DecodeRegistry(nil)
	must(t, err)
	r = r.Add("claude", "work").Add("claude", "alt").Add("claude", "work").Add("codex", "w2")
	if !slices.Equal(r["claude"], []string{"alt", "work"}) || !r.Has("codex", "w2") || !r.Has("claude", account.Main) || r.Has("codex", "work") {
		t.Fatalf("%v", r)
	}
	back, err := account.DecodeRegistry(r.Encode())
	must(t, err)
	back = back.Remove("claude", "alt").Remove("codex", "w2")
	if !slices.Equal(back["claude"], []string{"work"}) || len(back["codex"]) != 0 {
		t.Fatalf("%v", back)
	}
	for n, ok := range map[string]bool{"work": true, "a-1": true, "main": true, "": false, "Work": false, "a_b": false, "../x": false} {
		if account.ValidName(n) != ok {
			t.Fatalf("ValidName(%q) != %v", n, ok)
		}
	}
}

func TestRemoveRefusesOwnEntries(t *testing.T) {
	h, dirs := home(t)
	a := fakeAdapter()
	dir := account.Dir(dirs, "fake", "work")
	must(t, account.Refresh(a, h, dir))
	must(t, os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte("login"), 0o600))
	// The tool replaced a shared link with its own file.
	must(t, os.Remove(filepath.Join(dir, "settings.json")))
	must(t, os.WriteFile(filepath.Join(dir, "settings.json"), []byte("mine"), 0o600))
	err := account.Remove(a, dirs, dir)
	var ke *account.KeptError
	if !errors.As(err, &ke) || !slices.Equal(ke.Entries, []string{"settings.json"}) {
		t.Fatalf("err %v", err)
	}
	for _, n := range []string{".credentials.json", "settings.json", "projects"} {
		if _, err := os.Lstat(filepath.Join(dir, n)); err != nil {
			t.Fatalf("%s removed although the removal was refused", n)
		}
	}
	found := false
	for _, f := range account.Check(a, h, "work", dir) {
		found = found || f.Check == "account-shadow" && strings.Contains(f.Detail, "settings.json")
	}
	if !found {
		t.Fatal("doctor does not warn about a real shared name")
	}
}

func TestRegistrySkipsBadNames(t *testing.T) {
	r, err := account.DecodeRegistry([]byte(`{"claude":["work","../codex/x","main",""]}`))
	must(t, err)
	if !slices.Equal(r["claude"], []string{"work"}) || r.Has("claude", "../codex/x") {
		t.Fatalf("%v", r)
	}
}
