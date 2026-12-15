package account

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/keychain"
)

// TestLoggedInKeychain: on macOS a claude account without its login file
// is logged in when the Keychain holds Claude Code's item for it (main:
// the plain service; an account: the one of CLAUDE_CONFIG_DIR). Off macOS
// and for other tools only the file counts.
func TestLoggedInKeychain(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	oldOS, oldHas := goos, keychainHas
	t.Cleanup(func() { goos, keychainHas = oldOS, oldHas })
	have := map[string]bool{}
	var asked []string
	keychainHas = func(s string) bool { asked = append(asked, s); return have[s] }
	claude := adapter.Adapter{Name: "claude", Account: adapter.Account{Base: "~/.claude", LoggedIn: ".credentials.json"}}
	main, work := filepath.Join(home, ".claude"), filepath.Join(home, "acc", "work")

	goos = "linux"
	if LoggedIn(claude, main) || len(asked) != 0 {
		t.Fatalf("linux asked the Keychain: %q", asked)
	}
	goos = "darwin"
	have[keychain.ClaudeService("")] = true
	if !LoggedIn(claude, main) || LoggedIn(claude, work) {
		t.Fatalf("darwin main/work: asked %q", asked)
	}
	if asked[len(asked)-1] != keychain.ClaudeService(work) {
		t.Fatalf("work service: %q", asked)
	}
	other := claude
	other.Name = "codex"
	n := len(asked)
	if LoggedIn(other, main) || len(asked) != n {
		t.Fatal("another tool asked the Keychain")
	}
	// The file still counts on its own.
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".credentials.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !LoggedIn(claude, work) || len(asked) != n {
		t.Fatal("file not enough")
	}
}
