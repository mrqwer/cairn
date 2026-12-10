package wip

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Snap is one snapshot: an entry in the reflog of a refs/wip ref. ID is the
// first 12 hex digits of Commit; Parent is "" on an unborn branch. Files
// counts the paths that differ from Parent; Skipped are the files left out
// for size, as named in the commit message.
type Snap struct {
	ID      string    `json:"id"`
	Ref     string    `json:"ref"`
	Commit  string    `json:"commit"`
	Parent  string    `json:"parent,omitempty"`
	TS      time.Time `json:"ts"`
	Files   int       `json:"files"`
	Skipped []string  `json:"skipped,omitempty"`
}

// skippedPrefix starts the commit message line naming skipped files.
const skippedPrefix = "skipped (> "

// List returns every snapshot of r (every reflog entry of every refs/wip
// ref), newest first. Snapshots of all worktrees sharing r's repository are
// included.
func List(ctx context.Context, g Git, r Repo) ([]Snap, error) {
	b, err := g.Run(ctx, r, nil, nil, "for-each-ref", "--format=%(refname)", "refs/wip")
	if err != nil {
		return nil, err
	}
	var snaps []Snap
	for _, ref := range strings.Fields(string(b)) {
		out, err := g.Run(ctx, r, nil, nil, "reflog", "show", "--format=%H%x00%P%x00%ct%x00%gs", "-z", ref)
		if err != nil {
			return nil, err
		}
		toks := strings.Split(string(out), "\x00")
		for i := 0; i+3 < len(toks); i += 4 {
			c := strings.TrimSpace(toks[i])
			if len(c) < 12 {
				continue
			}
			ct, _ := strconv.ParseInt(strings.TrimSpace(toks[i+2]), 10, 64)
			parent, _, _ := strings.Cut(strings.TrimSpace(toks[i+1]), " ")
			snaps = append(snaps, Snap{ID: c[:12], Ref: ref, Commit: c, Parent: parent, TS: time.Unix(ct, 0).UTC()})
		}
	}
	if err := details(ctx, g, r, snaps); err != nil {
		return nil, err
	}
	sort.SliceStable(snaps, func(i, j int) bool { return snaps[i].TS.After(snaps[j].TS) })
	return snaps, nil
}

// details fills Files and Skipped with one git log over all snapshots.
func details(ctx context.Context, g Git, r Repo, snaps []Snap) error {
	if len(snaps) == 0 {
		return nil
	}
	var in strings.Builder
	for _, s := range snaps {
		in.WriteString(s.Commit + "\n")
	}
	out, err := g.Run(ctx, r, nil, []byte(in.String()), "log", "--stdin", "--no-walk=unsorted", "-z",
		"--format=%x01%H%x00%B%x00", "--name-only", "--no-renames")
	if err != nil {
		return err
	}
	type info struct {
		files   int
		skipped []string
	}
	by := map[string]info{}
	for _, rec := range strings.Split(string(out), "\x01") {
		h, rest, ok := strings.Cut(rec, "\x00")
		if !ok {
			continue
		}
		body, names, _ := strings.Cut(rest, "\x00")
		var in info
		for _, n := range strings.Split(strings.TrimLeft(names, "\x00\n"), "\x00") {
			if n != "" {
				in.files++
			}
		}
		for _, line := range strings.Split(body, "\n") {
			if l, ok := strings.CutPrefix(line, skippedPrefix); ok {
				if _, list, ok := strings.Cut(l, "): "); ok {
					in.skipped = strings.Split(list, ", ")
				}
			}
		}
		by[h] = in
	}
	for i := range snaps {
		in := by[snaps[i].Commit]
		snaps[i].Files, snaps[i].Skipped = in.files, in.skipped
	}
	return nil
}

// Find resolves id (a hex prefix of at least 4 digits) against the
// snapshots of r only, so any other commit is an unknown snapshot.
func Find(ctx context.Context, g Git, r Repo, id string) (Snap, error) {
	snaps, err := List(ctx, g, r)
	if err != nil {
		return Snap{}, err
	}
	return match(snaps, id)
}

func match(snaps []Snap, id string) (Snap, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if len(id) < 4 || strings.Trim(id, "0123456789abcdef") != "" {
		return Snap{}, fmt.Errorf("unknown snapshot %q: give at least 4 hex digits of an id from cairn wip list", id)
	}
	seen := map[string]bool{}
	var hits []Snap
	for _, s := range snaps {
		if strings.HasPrefix(s.Commit, id) && !seen[s.Commit] {
			seen[s.Commit] = true
			hits = append(hits, s)
		}
	}
	switch len(hits) {
	case 0:
		return Snap{}, fmt.Errorf("unknown snapshot %q: not in any refs/wip reflog (see cairn wip list)", id)
	case 1:
		return hits[0], nil
	}
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.ID
	}
	return Snap{}, fmt.Errorf("snapshot %q is ambiguous: %s", id, strings.Join(ids, ", "))
}

// Show returns the diff stat and summary of s against its parent (the
// whole tree when it has none).
func Show(ctx context.Context, g Git, r Repo, s Snap) (string, error) {
	var out []byte
	var err error
	if s.Parent == "" {
		out, err = g.Run(ctx, r, nil, nil, "show", "--stat", "--summary", "--root", "--format=", s.Commit)
	} else {
		out, err = g.Run(ctx, r, nil, nil, "diff", "--stat", "--summary", s.Parent, s.Commit)
	}
	return string(out), err
}

// DiffStat returns the diff stat of what restoring paths from s would
// change in the working tree.
func DiffStat(ctx context.Context, g Git, r Repo, s Snap, paths []string) (string, error) {
	out, err := g.Run(ctx, r, nil, nil, append([]string{"diff", "--stat", "-R", s.Commit, "--"}, paths...)...)
	return string(out), err
}

// RestoreBranch creates branch name (default wip/restore-<id>) at s
// without checking it out. An existing branch is never moved.
func RestoreBranch(ctx context.Context, g Git, r Repo, s Snap, name string) (string, error) {
	if name == "" {
		name = "wip/restore-" + s.ID
	}
	if strings.HasPrefix(name, "-") {
		return "", fmt.Errorf("invalid branch name %q", name)
	}
	if _, err := g.Run(ctx, r, nil, nil, "check-ref-format", "--branch", name); err != nil {
		return "", fmt.Errorf("invalid branch name %q", name)
	}
	if _, err := g.Run(ctx, r, nil, nil, "rev-parse", "-q", "--verify", "refs/heads/"+name); err == nil {
		return "", fmt.Errorf("branch %s already exists; pass --branch with another name", name)
	}
	if _, err := g.Run(ctx, r, nil, nil, "branch", "--no-track", name, s.Commit); err != nil {
		return "", err
	}
	return name, nil
}

// RestoreOpts controls RestorePaths. ForceUnsaved overwrites files the
// pre-restore snapshot cannot hold after copying them under DisplacedDir.
type RestoreOpts struct {
	ForceUnsaved bool
	DisplacedDir string
}

// RestoreResult is what RestorePaths did: the pre-restore snapshot, the
// files it could not hold and, when they were copied aside, where.
type RestoreResult struct {
	Pre       Outcome
	Unsaved   []string
	Displaced string
}

// Affected lists the existing working-tree files a restore of paths from s
// would overwrite or delete: those in s and those tracked in the index.
func Affected(ctx context.Context, g Git, r Repo, s Snap, paths []string) ([]string, error) {
	inSnap, err := g.Run(ctx, r, nil, nil, append([]string{"ls-tree", "-r", "-z", "--name-only", s.Commit, "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	inIndex, err := g.Run(ctx, r, nil, nil, append([]string{"ls-files", "-z", "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range strings.Split(string(inSnap)+string(inIndex), "\x00") {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if _, err := os.Lstat(filepath.Join(r.WorkTree, p)); err == nil {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

// RestorePaths writes paths from s into the working tree; it never touches
// the index. It first takes a snapshot of the current state (always,
// ignoring the size cap) so the restore can itself be undone. Files that
// snapshot cannot hold (over max_file_size, credentials, ignored) are
// refused unless opts.ForceUnsaved, which copies them to a new 0700
// directory under opts.DisplacedDir first. A busy repository or an empty
// path list is refused. st is updated with the pre-restore snapshot.
func (sn Snapshotter) RestorePaths(ctx context.Context, r Repo, s Snap, paths []string, st *RepoState, opts RestoreOpts) (RestoreResult, error) {
	var res RestoreResult
	if len(paths) == 0 {
		return res, errors.New("restore into the working tree needs at least one path")
	}
	if b := Busy(r); b != "" {
		return res, fmt.Errorf("a git operation is in progress in %s (%s); finish it first", r.WorkTree, b)
	}
	if st == nil {
		st = &RepoState{}
	}
	pre := *st
	pre.ChangeHash, pre.LastTree, pre.Capped = "", "", false
	uncapped := sn
	uncapped.Cfg.SizeCap.Bytes = 0
	out, err := uncapped.Snapshot(ctx, r, &pre)
	res.Pre = out
	if err != nil {
		return res, fmt.Errorf("snapshot before restore: %w", err)
	}
	if out.Result != ResultSnapshot && out.Result != ResultClean {
		return res, fmt.Errorf("snapshot before restore: %s", out.Result)
	}
	*st = pre
	holder := out.Commit
	if out.Result == ResultClean {
		head, err := sn.Git.Head(ctx, r)
		if err != nil {
			return res, err
		}
		holder = head.Commit
	}
	affected, err := Affected(ctx, sn.Git, r, s, paths)
	if err != nil {
		return res, err
	}
	res.Unsaved, err = sn.unsaved(ctx, r, holder, affected)
	if err != nil {
		return res, err
	}
	if len(res.Unsaved) > 0 {
		if !opts.ForceUnsaved {
			return res, fmt.Errorf("the pre-restore snapshot cannot hold %s (over max_file_size, a credential or ignored); back them up first or pass --force-unsaved",
				strings.Join(res.Unsaved, ", "))
		}
		if res.Displaced, err = displace(r, res.Unsaved, opts.DisplacedDir, sn.now()); err != nil {
			return res, err
		}
	}
	args := append([]string{"restore", "--source=" + s.Commit, "--worktree", "--"}, paths...)
	if _, err := sn.Git.Run(ctx, r, nil, nil, args...); err != nil {
		return res, err
	}
	return res, nil
}

// unsaved returns the files whose current content is not the blob at the
// same path in holder ("" holds nothing).
func (sn Snapshotter) unsaved(ctx context.Context, r Repo, holder string, files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	held := map[string]string{}
	if holder != "" {
		b, err := sn.Git.Run(ctx, r, nil, nil, append([]string{"ls-tree", "-r", "-z", holder, "--"}, files...)...)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(b), "\x00") {
			meta, p, ok := strings.Cut(line, "\t")
			if f := strings.Fields(meta); ok && len(f) == 3 {
				held[p] = f[2]
			}
		}
	}
	var out []string
	for _, p := range files {
		want, ok := held[p]
		if !ok {
			out = append(out, p)
			continue
		}
		fi, err := os.Lstat(filepath.Join(r.WorkTree, p))
		if err != nil {
			continue
		}
		var got []byte
		if fi.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(filepath.Join(r.WorkTree, p))
			if err != nil {
				return nil, err
			}
			got, err = sn.Git.Run(ctx, r, nil, []byte(target), "hash-object", "--stdin")
			if err != nil {
				return nil, err
			}
		} else if got, err = sn.Git.Run(ctx, r, nil, nil, "hash-object", "--", p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(string(got)) != want {
			out = append(out, p)
		}
	}
	return out, nil
}

// displace copies files (relative to the worktree) into a new 0700
// directory <base>/<timestamp>, keeping their relative paths.
func displace(r Repo, files []string, base string, now time.Time) (string, error) {
	if base == "" {
		return "", errors.New("no directory to copy unsaved files to")
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(base, 0o700); err != nil {
		return "", err
	}
	dir := filepath.Join(base, now.UTC().Format("20060102T150405Z"))
	if err := os.Mkdir(dir, 0o700); err != nil {
		if dir, err = os.MkdirTemp(base, now.UTC().Format("20060102T150405Z")+"-"); err != nil {
			return "", err
		}
	}
	for _, p := range files {
		src, dst := filepath.Join(r.WorkTree, p), filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return "", err
		}
		fi, err := os.Lstat(src)
		if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			t, err := os.Readlink(src)
			if err != nil {
				return "", err
			}
			if err := os.Symlink(t, dst); err != nil {
				return "", err
			}
			continue
		}
		b, err := os.ReadFile(src)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(dst, b, 0o600); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// RepoOf returns the working tree containing dir.
func RepoOf(dir string) (Repo, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return Repo{}, err
	}
	if e, err := filepath.EvalSymlinks(d); err == nil {
		d = e
	}
	for {
		if r, ok := repoAt(d); ok {
			return r, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return Repo{}, fmt.Errorf("%s is not inside a git working tree", dir)
		}
		d = parent
	}
}
