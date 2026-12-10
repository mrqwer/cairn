package wip

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverDepthAndNoNesting(t *testing.T) {
	isolate(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mk := func(rel string) string {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, p, "init", "-q", "-b", "main")
		return p
	}
	top := mk("a")
	mk("a/inner") // nested inside a found repo: not reported
	deep4 := mk("b/c/d/e")
	mk("b/c/d/e2/f") // depth 5: too deep
	// A symlink to a repo is not followed.
	other := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, other, "init", "-q")
	if err := os.Symlink(other, filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	// A plain directory named .git-less repo-looking dir is ignored.
	if err := os.MkdirAll(filepath.Join(base, "plain", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	repos, err := Discover([]string{base, base}, 4)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range repos {
		got = append(got, r.WorkTree)
		if r.WorktreeID != "main" || r.GitDir != filepath.Join(r.WorkTree, ".git") || r.CommonDir != r.GitDir {
			t.Fatalf("repo %+v", r)
		}
	}
	if len(got) != 2 || got[0] != top || got[1] != deep4 {
		t.Fatalf("got %v", got)
	}
}

func TestDiscoverRootIsRepoAndMissingRoot(t *testing.T) {
	r, _ := newRepo(t, repoOpts{})
	repos, err := Discover([]string{r.WorkTree, filepath.Join(r.WorkTree, "..", "missing")}, 4)
	if err != nil || len(repos) != 1 || repos[0].WorkTree != r.WorkTree {
		t.Fatalf("%+v %v", repos, err)
	}
}

func TestDiscoverSubmoduleGitFile(t *testing.T) {
	isolate(t)
	base, _ := filepath.EvalSymlinks(t.TempDir())
	wt := filepath.Join(base, "sub")
	gd := filepath.Join(base, "store", "modules", "sub")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gd, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(wt, ".git"), "gitdir: ../store/modules/sub\n")
	repos, err := Discover([]string{wt}, 4)
	if err != nil || len(repos) != 1 {
		t.Fatalf("%+v %v", repos, err)
	}
	if r := repos[0]; r.GitDir != gd || r.CommonDir != gd || r.WorktreeID != "main" {
		t.Fatalf("%+v", r)
	}
}

func TestWorktreeIDIsHashOfPath(t *testing.T) {
	sum := sha256.Sum256([]byte("/home/u/wt"))
	if got := worktreeID("/home/u/wt/", "/a/.git/worktrees/wt", "/a/.git"); got != hex.EncodeToString(sum[:])[:12] {
		t.Fatal(got)
	}
	if got := worktreeID("/a", "/a/.git", "/a/.git"); got != "main" {
		t.Fatal(got)
	}
}

func TestDiscoverCanonicalThroughSymlinkRoot(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	wt := filepath.Join(filepath.Dir(r.WorkTree), "wt2")
	g("worktree", "add", "-q", "-b", "side", wt)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(r.WorkTree), link); err != nil {
		t.Fatal(err)
	}
	repos, err := Discover([]string{link}, 4)
	if err != nil || len(repos) != 2 {
		t.Fatalf("%+v %v", repos, err)
	}
	for _, x := range repos {
		via, err := RepoOf(x.WorkTree)
		if err != nil || via != x {
			t.Fatalf("discover %+v vs RepoOf %+v", x, via)
		}
		if !strings.HasPrefix(x.WorkTree, filepath.Dir(r.WorkTree)) {
			t.Fatalf("not canonical: %s", x.WorkTree)
		}
	}
}
