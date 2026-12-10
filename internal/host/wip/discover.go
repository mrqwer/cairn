// Package wip snapshots uncommitted work of repositories under the declared
// roots into refs/wip/<worktree>/<branch> (spec §8). It only ever writes
// those refs, their reflogs and git objects: never the index, HEAD, a branch
// or the working tree.
package wip

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultDepth is how many directory levels below a root Discover looks.
const DefaultDepth = 4

// Repo is one working tree. GitDir is its own git directory (for a linked
// worktree .git/worktrees/<name>), CommonDir the shared one.
type Repo struct {
	WorkTree, GitDir, CommonDir string
	// WorktreeID is "main" for the main checkout, else 12 hex digits of
	// the SHA-256 of the worktree path.
	WorktreeID string
}

// Discover finds the working trees at most maxDepth levels below each root
// (the root itself is level 0). It never descends into a found repository
// and never follows a symlink. A missing root gives nothing.
func Discover(roots []string, maxDepth int) ([]Repo, error) {
	seen := map[string]bool{}
	var out []Repo
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if r, ok := repoAt(dir); ok {
			if !seen[r.WorkTree] {
				seen[r.WorkTree] = true
				out = append(out, r)
			}
			return nil
		}
		if depth >= maxDepth {
			return nil
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || depth > 0 {
				return nil
			}
			return err
		}
		for _, e := range ents {
			if e.IsDir() && e.Type()&fs.ModeSymlink == 0 {
				if err := walk(filepath.Join(dir, e.Name()), depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, root := range roots {
		root = filepath.Clean(root)
		// Only the root itself is resolved, so paths and worktree ids match
		// RepoOf's; symlinks below it are still never followed.
		if e, err := filepath.EvalSymlinks(root); err == nil {
			root = e
		}
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			continue
		}
		if err := walk(root, 0); err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkTree < out[j].WorkTree })
	return out, nil
}

// repoAt reports the repository whose working tree is dir: .git is a
// directory, or a "gitdir:" file (linked worktree or submodule).
func repoAt(dir string) (Repo, bool) {
	dotgit := filepath.Join(dir, ".git")
	fi, err := os.Lstat(dotgit)
	if err != nil {
		return Repo{}, false
	}
	var gitDir string
	switch {
	case fi.IsDir():
		gitDir = dotgit
	case fi.Mode().IsRegular():
		b, err := os.ReadFile(dotgit)
		if err != nil {
			return Repo{}, false
		}
		p, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !ok {
			return Repo{}, false
		}
		gitDir = abs(dir, strings.TrimSpace(p))
		if fi, err := os.Stat(gitDir); err != nil || !fi.IsDir() {
			return Repo{}, false
		}
	default:
		return Repo{}, false
	}
	common := gitDir
	if b, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		common = abs(gitDir, strings.TrimSpace(string(b)))
	}
	return Repo{WorkTree: dir, GitDir: gitDir, CommonDir: common, WorktreeID: worktreeID(dir, gitDir, common)}, true
}

func abs(base, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

// worktreeID is "main" for the main checkout, else the first 12 hex digits
// of the SHA-256 of the cleaned absolute worktree path.
func worktreeID(workTree, gitDir, commonDir string) string {
	if filepath.Clean(gitDir) == filepath.Clean(commonDir) {
		return "main"
	}
	p, err := filepath.Abs(workTree)
	if err != nil {
		p = filepath.Clean(workTree)
	}
	sum := sha256.Sum256([]byte(p))
	return hex.EncodeToString(sum[:])[:12]
}

// busyMarkers are the files and directories in a git directory that mean
// a git operation is in progress.
var busyMarkers = []string{"index.lock", "MERGE_HEAD", "rebase-merge", "rebase-apply", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG"}

// Busy returns the marker of a git operation in progress in r, or "".
func Busy(r Repo) string {
	for _, m := range busyMarkers {
		if _, err := os.Lstat(filepath.Join(r.GitDir, m)); err == nil {
			return m
		}
	}
	return ""
}
