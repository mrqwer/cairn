package wip

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/execx"
)

type repoOpts struct {
	// Unborn leaves the repository without a commit.
	Unborn bool
}

// isolate points HOME, XDG and git's config at temp dirs for the whole test,
// so neither the helper nor the code under test reads the real user config.
func isolate(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
}

// gitIn runs git in dir as the test's user and fails the test on error.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// newRepo creates a repository with one commit (a.txt, b.txt) unless
// opts.Unborn, and returns it with a git helper bound to its worktree.
func newRepo(t *testing.T, opts repoOpts) (Repo, func(cmd ...string) string) {
	t.Helper()
	isolate(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q", "-b", "main")
	g := func(cmd ...string) string { return gitIn(t, dir, cmd...) }
	if !opts.Unborn {
		write(t, filepath.Join(dir, "a.txt"), "a\n")
		write(t, filepath.Join(dir, "b.txt"), "b\n")
		g("add", "a.txt", "b.txt")
		g("commit", "-q", "-m", "init")
	}
	gd := filepath.Join(dir, ".git")
	return Repo{WorkTree: dir, GitDir: gd, CommonDir: gd, WorktreeID: "main"}, g
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// snapshotChecksums hashes the parts of a repository a snapshot must never
// change: the index, HEAD, every branch ref, packed-refs and every
// working-tree file.
func snapshotChecksums(t *testing.T, r Repo) map[string]string {
	t.Helper()
	out := map[string]string{}
	sum := func(key, p string) {
		b, err := os.ReadFile(p)
		if err != nil {
			out[key] = "missing"
			return
		}
		h := sha256.Sum256(b)
		out[key] = hex.EncodeToString(h[:])
	}
	sum("index", filepath.Join(r.GitDir, "index"))
	sum("HEAD", filepath.Join(r.GitDir, "HEAD"))
	sum("packed-refs", filepath.Join(r.CommonDir, "packed-refs"))
	walk := func(root, prefix string, skipGit bool) {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if skipGit && d.IsDir() && d.Name() == ".git" {
				return filepath.SkipDir
			}
			if d.Type().IsRegular() {
				rel, _ := filepath.Rel(root, p)
				sum(prefix+rel, p)
			}
			return nil
		})
	}
	walk(filepath.Join(r.CommonDir, "refs", "heads"), "refs/heads/", false)
	walk(r.WorkTree, "wt/", true)
	return out
}

// testSnapshotter returns a Snapshotter with the §8 defaults over real git.
func testSnapshotter(t *testing.T) Snapshotter {
	t.Helper()
	cfg := config.WIP{
		Enable: true, Interval: config.Duration{Duration: 5 * time.Minute},
		MaxFileSize: config.Size{Bytes: 20 << 20}, Expire: config.Duration{Duration: 14 * 24 * time.Hour},
		SizeCap: config.Size{Bytes: 500 << 20}, MaxRepos: 50,
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	return Snapshotter{
		Git: Git{Runner: execx.OSRunner{}}, Cfg: cfg, RuntimeDir: os.Getenv("XDG_RUNTIME_DIR"),
		Now: func() time.Time { now = now.Add(time.Minute); return now },
	}
}

// refList lists refs/wip in the repository.
func refList(t *testing.T, g func(...string) string) []string {
	t.Helper()
	return strings.Fields(g("for-each-ref", "--format=%(refname)", "refs/wip"))
}
