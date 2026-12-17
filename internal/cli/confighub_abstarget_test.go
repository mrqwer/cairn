package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// A target file that is itself a link keeps its own name; a linked
// directory above it is resolved (macOS /var, a ~/.claude in dotfiles).
func TestAbsTargetResolvesDirectoriesNotTheFile(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dots := filepath.Join(root, "dotfiles")
	home := filepath.Join(root, "home")
	for _, d := range []string{dots, filepath.Join(home, ".claude")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dots, "CLAUDE.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dots, "CLAUDE.md"), filepath.Join(home, ".claude", "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dots, filepath.Join(home, ".codex")); err != nil {
		t.Fatal(err)
	}
	he := &hubEnv{}
	he.Dirs.Home = home
	if got, want := absTarget(he, "~/.claude/CLAUDE.md"), filepath.Join(home, ".claude", "CLAUDE.md"); got != want {
		t.Fatalf("linked file: got %s, want %s", got, want)
	}
	if got, want := absTarget(he, "~/.codex/AGENTS.md"), filepath.Join(dots, "AGENTS.md"); got != want {
		t.Fatalf("linked directory: got %s, want %s", got, want)
	}
}
