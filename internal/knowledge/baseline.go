package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Resolved is an anchor located on disk and, when possible, in a git repo.
type Resolved struct {
	Anchor  Anchor
	Repo    string // repo top level (symlinks resolved); empty outside git
	RepoRel string // slash path of the target inside Repo
	Abs     string
	InGit   bool
}

func (s Store) project(id string) (Project, bool) {
	for _, p := range s.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

type item struct {
	idx int
	res Resolved
}

// top is a cached toplevel answer; repo "" with a nil err means outside git.
// With tops.head it also holds HEAD of that checkout (or why there is none).
type top struct {
	repo    string
	err     error
	head    string
	headErr error
	// branches fingerprints the local branch tips (pending depends on them).
	branches string
}

// tops caches toplevel answers per directory. head asks the same rev-parse
// call for HEAD as well, so evaluation costs one rev-parse per checkout.
type tops struct {
	m    map[string]top
	head bool
}

func newTops(head bool) *tops { return &tops{m: map[string]top{}, head: head} }

// toplevel returns the repo containing dir (nearest existing ancestor). Only
// "not a git repository" means outside git (""); any other failure is an error.
func (s Store) toplevel(ctx context.Context, dir string, cache *tops) (string, error) {
	t := s.topOf(ctx, dir, cache)
	return t.repo, t.err
}

func existingDir(dir string) string {
	for dir != "/" && dir != "." {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			break
		}
		dir = filepath.Dir(dir)
	}
	return dir
}

func (s Store) topOf(ctx context.Context, dir string, cache *tops) top {
	dir = existingDir(dir)
	if cache != nil {
		if t, ok := cache.m[dir]; ok {
			return t
		}
	}
	var t top
	withHead := cache != nil && cache.head
	args := []string{"rev-parse", "--show-toplevel"}
	if withHead {
		args = append(args, "HEAD", "--branches", "--")
	}
	out, err := s.Git.Run(ctx, dir, nil, args...)
	if err != nil && withHead && !errors.Is(err, ErrNotRepo) && ctx.Err() == nil {
		// HEAD did not resolve (no commits yet?): ask for the toplevel alone.
		t.headErr = err
		out, err = s.Git.Run(ctx, dir, nil, "rev-parse", "--show-toplevel")
	}
	switch {
	case errors.Is(err, ErrNotRepo):
		t.headErr = nil
	case err != nil:
		t.err = fmt.Errorf("repo lookup for %s: %w", dir, err)
	default:
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		t.repo = strings.TrimSpace(lines[0])
		if !filepath.IsAbs(t.repo) {
			t.repo = ""
		}
		if withHead && t.headErr == nil {
			if len(lines) >= 2 && isHexN(strings.TrimSpace(lines[1]), 40, 64) {
				t.head = strings.TrimSpace(lines[1])
				h := sha256.New()
				for _, l := range lines[2:] {
					if l = strings.TrimSpace(l); l != "--" {
						h.Write([]byte(l + "\n"))
					}
				}
				t.branches = hex.EncodeToString(h.Sum(nil))[:16]
			} else {
				t.headErr = errors.New("unexpected rev-parse answer")
			}
		}
	}
	if cache != nil {
		cache.m[dir] = t
	}
	return t
}

// realJoin resolves symlinks of the longest existing prefix of p.
func realJoin(p string) string {
	rest := ""
	cur := p
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// Resolve locates an anchor. A project target (or the note's project) is
// relative to the project root's primary repo (R6); /abs and ~/ targets use
// the repo that contains them, if any.
func (s Store) Resolve(ctx context.Context, a Anchor, noteProject string) (Resolved, error) {
	return s.resolveAnchor(ctx, a, noteProject, nil)
}

func (s Store) resolveAnchor(ctx context.Context, a Anchor, noteProject string, cache *tops) (Resolved, error) {
	res := Resolved{Anchor: a}
	switch {
	case strings.HasPrefix(a.Path, "/") || strings.HasPrefix(a.Path, "~/"):
		abs := a.Path
		if strings.HasPrefix(abs, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return res, fmt.Errorf("anchor %q: no home directory: %w", a.Target(), err)
			}
			abs = filepath.Join(home, abs[2:])
		}
		res.Abs = filepath.Clean(abs)
		real := realJoin(res.Abs)
		tl, err := s.toplevel(ctx, filepath.Dir(real), cache)
		if err != nil {
			return res, err
		}
		if tl == "" {
			return res, nil
		}
		rel, err := filepath.Rel(tl, real)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return res, nil
		}
		res.Repo, res.RepoRel, res.InGit = tl, filepath.ToSlash(rel), true
		return res, nil
	}
	id := a.Project
	if id == "" {
		id = noteProject
	}
	if id == "" {
		return res, fmt.Errorf("anchor %q: no project (add a project: prefix or set the note's project)", a.Target())
	}
	p, ok := s.project(id)
	if !ok {
		return res, fmt.Errorf("anchor %q: unknown project %q", a.Target(), id)
	}
	root := realJoin(p.Root)
	res.Abs = filepath.Join(root, a.Path)
	tl, err := s.toplevel(ctx, root, cache)
	if err != nil {
		return res, err
	}
	if tl == "" {
		return res, nil
	}
	pre, err := filepath.Rel(tl, root)
	if err != nil || pre == ".." || strings.HasPrefix(pre, "../") {
		return res, nil
	}
	res.Repo, res.InGit = tl, true
	res.RepoRel = filepath.ToSlash(filepath.Join(pre, a.Path))
	res.Abs = filepath.Join(tl, res.RepoRel)
	return res, nil
}

// Baseline stamps each anchor with the commit and git object of its target
// (commit "" is HEAD). Targets absent at the commit, submodules and
// directories outside git are returned in missing with a reason; missing
// holds raw target text, so callers print it through ui.SafeLine.
func (s Store) Baseline(ctx context.Context, as []Anchor, noteProject, commit string) (done []Anchor, missing []string, err error) {
	if commit == "" {
		commit = "HEAD"
	}
	if strings.HasPrefix(commit, "-") || strings.ContainsAny(commit, " \n\x00") {
		return nil, nil, fmt.Errorf("invalid commit %q", commit)
	}
	byRepo := map[string][]item{}
	var order []string
	cache := newTops(false)
	out := make([]*Anchor, len(as))
	why := make([]string, len(as))
	for i, a := range as {
		res, err := s.resolveAnchor(ctx, a, noteProject, cache)
		if err != nil {
			return nil, nil, err
		}
		if !res.InGit {
			a, why[i] = s.outsideGit(res)
			if why[i] == "" {
				out[i] = &a
			}
			continue
		}
		if _, ok := byRepo[res.Repo]; !ok {
			order = append(order, res.Repo)
		}
		byRepo[res.Repo] = append(byRepo[res.Repo], item{i, res})
	}
	for _, repo := range order {
		items := byRepo[repo]
		o, err := s.Git.Run(ctx, repo, nil, "rev-parse", "--verify", "--end-of-options", commit+"^{commit}")
		if err != nil {
			return nil, nil, fmt.Errorf("repo %s: cannot resolve %s (no commits yet?): %w", repo, commit, err)
		}
		sha := strings.TrimSpace(string(o))
		var in strings.Builder
		for _, it := range items {
			in.WriteString(sha + ":" + it.res.RepoRel + "\n")
		}
		o, err = s.Git.Run(ctx, repo, []byte(in.String()), "cat-file", "--batch-check")
		if err != nil {
			return nil, nil, fmt.Errorf("repo %s: %w", repo, err)
		}
		lines := strings.Split(strings.TrimRight(string(o), "\n"), "\n")
		if len(lines) != len(items) {
			return nil, nil, fmt.Errorf("repo %s: cat-file answered %d lines for %d targets", repo, len(lines), len(items))
		}
		var absent []item
		for j, it := range items {
			f := strings.Fields(lines[j])
			a := as[it.idx]
			switch {
			case len(f) == 2 && f[1] == "missing":
				why[it.idx] = "not present at " + shortSHA(sha)
				absent = append(absent, it)
			case len(f) >= 2 && (f[1] == "submodule" || f[1] == "commit"):
				why[it.idx] = "submodule path, not anchored"
			case len(f) == 3 && (f[1] == "blob" || f[1] == "tree"):
				a.Commit, a.Object, a.SHA256 = sha, f[0], ""
				out[it.idx] = &a
			default:
				why[it.idx] = "unexpected git answer"
			}
		}
		if err := s.markInSubmodule(ctx, repo, sha, absent, why); err != nil {
			return nil, nil, err
		}
	}
	for i := range as {
		if out[i] != nil {
			done = append(done, *out[i])
		} else {
			missing = append(missing, as[i].Target()+": "+why[i])
		}
	}
	return done, missing, nil
}

// markInSubmodule gives a better reason to targets that are absent because an
// ancestor is a submodule (one more batch-check, only when something is absent).
func (s Store) markInSubmodule(ctx context.Context, repo, sha string, absent []item, why []string) error {
	var in strings.Builder
	var prefixes []string
	seen := map[string]bool{}
	for _, it := range absent {
		parts := strings.Split(it.res.RepoRel, "/")
		for n := 1; n < len(parts); n++ {
			p := strings.Join(parts[:n], "/")
			if !seen[p] {
				seen[p] = true
				prefixes = append(prefixes, p)
				in.WriteString(sha + ":" + p + "\n")
			}
		}
	}
	if len(prefixes) == 0 {
		return nil
	}
	o, err := s.Git.Run(ctx, repo, []byte(in.String()), "cat-file", "--batch-check")
	if err != nil {
		return fmt.Errorf("repo %s: %w", repo, err)
	}
	lines := strings.Split(strings.TrimRight(string(o), "\n"), "\n")
	if len(lines) != len(prefixes) {
		return fmt.Errorf("repo %s: cat-file answered %d lines for %d targets", repo, len(lines), len(prefixes))
	}
	sub := map[string]bool{}
	for i, l := range lines {
		if f := strings.Fields(l); len(f) >= 2 && (f[1] == "submodule" || f[1] == "commit") {
			sub[prefixes[i]] = true
		}
	}
	for _, it := range absent {
		parts := strings.Split(it.res.RepoRel, "/")
		for n := 1; n < len(parts); n++ {
			if p := strings.Join(parts[:n], "/"); sub[p] {
				why[it.idx] = "inside submodule " + p + ", not anchored"
				break
			}
		}
	}
	return nil
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// outsideGit baselines a target with no repo: sha256 of a file, refusal for a
// directory. It returns a reason when the target cannot be anchored.
func (s Store) outsideGit(res Resolved) (Anchor, string) {
	a := res.Anchor
	if res.Abs == "" {
		return a, "no repository for the target"
	}
	limit := s.Limits.MaxNoteBytes
	if limit <= 0 {
		limit = DefaultLimits.MaxNoteBytes
	}
	st, err := s.FS.Lstat(res.Abs)
	if err != nil {
		return a, "not found"
	}
	if st.Mode()&os.ModeSymlink != 0 {
		if st, err = s.FS.Stat(res.Abs); err != nil {
			return a, "not found"
		}
	}
	if st.IsDir() {
		return a, "directory outside git cannot be anchored"
	}
	if !st.Mode().IsRegular() {
		return a, "not a regular file"
	}
	f, err := os.Open(s.FS.Path(res.Abs))
	if err != nil {
		return a, "unreadable"
	}
	defer func() { _ = f.Close() }()
	if fst, err := f.Stat(); err != nil || !fst.Mode().IsRegular() {
		return a, "not a regular file"
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, limit+1))
	if err != nil {
		return a, "unreadable"
	}
	if n > limit {
		return a, fmt.Sprintf("file larger than %d bytes cannot be anchored", limit)
	}
	a.Commit, a.Object, a.SHA256 = "", "", hex.EncodeToString(h.Sum(nil))
	return a, ""
}
