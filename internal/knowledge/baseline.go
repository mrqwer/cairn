package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

// toplevel returns the repo containing dir (nearest existing ancestor), or "".
func (s Store) toplevel(ctx context.Context, dir string) string {
	for dir != "/" && dir != "." {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			break
		}
		dir = filepath.Dir(dir)
	}
	out, err := s.Git.Run(ctx, dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	top := strings.TrimSpace(string(out))
	if top == "" || !filepath.IsAbs(top) {
		return ""
	}
	return top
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
		top := s.toplevel(ctx, filepath.Dir(real))
		if top == "" {
			return res, nil
		}
		rel, err := filepath.Rel(top, real)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return res, nil
		}
		res.Repo, res.RepoRel, res.InGit = top, filepath.ToSlash(rel), true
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
	top := s.toplevel(ctx, root)
	if top == "" {
		return res, nil
	}
	pre, err := filepath.Rel(top, root)
	if err != nil || pre == ".." || strings.HasPrefix(pre, "../") {
		return res, nil
	}
	res.Repo, res.InGit = top, true
	res.RepoRel = filepath.ToSlash(filepath.Join(pre, a.Path))
	res.Abs = filepath.Join(top, res.RepoRel)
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
	type item struct {
		idx int
		res Resolved
	}
	byRepo := map[string][]item{}
	var order []string
	out := make([]*Anchor, len(as))
	why := make([]string, len(as))
	for i, a := range as {
		res, err := s.Resolve(ctx, a, noteProject)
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
		for j, it := range items {
			f := strings.Fields(lines[j])
			a := as[it.idx]
			switch {
			case len(f) == 2 && f[1] == "missing":
				why[it.idx] = "not present at " + shortSHA(sha)
			case len(f) == 3 && f[1] == "commit":
				why[it.idx] = "submodule path, not anchored"
			case len(f) == 3 && (f[1] == "blob" || f[1] == "tree"):
				a.Commit, a.Object, a.SHA256 = sha, f[0], ""
				out[it.idx] = &a
			default:
				why[it.idx] = "unexpected git answer"
			}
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
	st, err := s.FS.Stat(res.Abs)
	if err != nil {
		return a, "not found"
	}
	if st.IsDir() {
		return a, "directory outside git cannot be anchored"
	}
	if !st.Mode().IsRegular() {
		return a, "not a regular file"
	}
	data, err := s.FS.ReadFile(res.Abs)
	if err != nil {
		return a, "unreadable"
	}
	sum := sha256.Sum256(data)
	a.Commit, a.Object, a.SHA256 = "", "", hex.EncodeToString(sum[:])
	return a, ""
}
