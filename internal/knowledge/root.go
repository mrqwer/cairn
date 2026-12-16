package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Root is the resolved knowledge root. Path is as configured (or the
// default), Resolved has symlinks evaluated and is what the walk and the
// cache key use. Legacy is set while the old <State>/records default is in
// use; Notice then says how to move it.
type Root struct {
	Path, Resolved string
	Legacy         bool
	// Default is set for the default <Data>/knowledge root (unset config,
	// not legacy): the only root cairn creates when it is missing.
	Default bool
	Notice  string
}

// ResolveRoot is knowledge.root ("~/" is the home directory), else
// <Data>/knowledge, except that an unset root keeps using <State>/records
// while that exists and <Data>/knowledge does not. Nothing is ever moved.
func ResolveRoot(d xdg.Dirs, configured string, isDir func(string) bool) (Root, error) {
	var r Root
	newDefault := filepath.Join(d.Data, "knowledge")
	old := filepath.Join(d.State, "records")
	switch {
	case configured == "":
		r.Path, r.Default = newDefault, true
		if isDir(old) && !isDir(newDefault) {
			r.Path, r.Legacy, r.Default = old, true, false
			r.Notice = fmt.Sprintf("notes still live in the old default %s\n  mv %s %s\n  knowledge.root = %q",
				old, old, newDefault, newDefault)
		}
	case strings.HasPrefix(configured, "~/"):
		r.Path = filepath.Join(d.Home, configured[2:])
	default:
		r.Path = configured
	}
	if err := CheckRoot(d, r.Path); err != nil {
		return Root{}, err
	}
	r.Resolved = r.Path
	if isDir(r.Path) {
		if res, err := filepath.EvalSymlinks(r.Path); err == nil {
			r.Resolved = res
		}
	}
	return r, nil
}

// CheckRoot refuses a root that is, or contains, the home, state or config
// directory, or lies in a secrets directory of the home: history may restore
// files below it, so it must stay narrow.
func CheckRoot(d xdg.Dirs, p string) error {
	p = filepath.Clean(p)
	within := func(p, root string) bool {
		r, err := filepath.Rel(root, p)
		return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
	}
	for _, q := range []string{d.Home, d.State, d.Config} {
		if q != "" && within(q, p) {
			return fmt.Errorf("%q is or contains %s; use a directory of its own", p, q)
		}
	}
	if d.Home != "" {
		for _, sec := range []string{".ssh", ".gnupg", ".aws", ".kube"} {
			if within(p, filepath.Join(d.Home, sec)) {
				return fmt.Errorf("%q is inside ~/%s", p, sec)
			}
		}
	}
	return nil
}

// HistoryRoots are the directories config history may restore into: both
// default roots and the configured one when it passes CheckRoot.
func HistoryRoots(d xdg.Dirs, configured string) []string {
	roots := []string{filepath.Join(d.Data, "knowledge"), filepath.Join(d.State, "records")}
	if configured != "" {
		p := configured
		if strings.HasPrefix(p, "~/") {
			p = filepath.Join(d.Home, p[2:])
		}
		if CheckRoot(d, p) == nil {
			roots = append(roots, p)
		}
	}
	return roots
}

// RootKey names the cache directory of a resolved root: 16 hex of its
// sha256.
func RootKey(resolved string) string {
	h := sha256.Sum256([]byte(resolved))
	return hex.EncodeToString(h[:])[:16]
}

// Project is a registered project as the knowledge module sees it.
type Project struct {
	ID, Root  string
	Worktrees []string
	// Dirs are the project's extra directories (workspace dirs).
	Dirs []string
}

func contains(root, dir string) bool {
	if root == "" {
		return false
	}
	r, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// ProjectOfDir is the project whose root, dir or task worktree contains
// dir; the longest such path wins, and on equal length a root beats
// another project's dir or worktree.
func ProjectOfDir(ps []Project, dir string) (Project, bool) {
	var best Project
	bestScore, found := -1, false
	for _, p := range ps {
		for i, c := range append(append([]string{p.Root}, p.Dirs...), p.Worktrees...) {
			score := 2 * len(filepath.Clean(c))
			if i == 0 {
				score++
			}
			if contains(c, dir) && score > bestScore {
				best, bestScore, found = p, score, true
			}
		}
	}
	return best, found
}
