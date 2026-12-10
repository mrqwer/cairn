package wip

import (
	"context"
	"errors"
	"fmt"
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

// RestorePaths writes paths from s into the working tree. It first takes a
// snapshot of the current state (always, ignoring the size cap) so the
// restore can itself be undone; it never touches the index. A busy
// repository or an empty path list is refused. st is updated with the
// pre-restore snapshot.
func (sn Snapshotter) RestorePaths(ctx context.Context, r Repo, s Snap, paths []string, st *RepoState) (Outcome, error) {
	if len(paths) == 0 {
		return Outcome{}, errors.New("restore into the working tree needs at least one path")
	}
	if b := Busy(r); b != "" {
		return Outcome{}, fmt.Errorf("a git operation is in progress in %s (%s); finish it first", r.WorkTree, b)
	}
	if st == nil {
		st = &RepoState{}
	}
	pre := *st
	pre.ChangeHash, pre.LastTree = "", ""
	uncapped := sn
	uncapped.Cfg.SizeCap.Bytes = 0
	out, err := uncapped.Snapshot(ctx, r, &pre)
	if err != nil {
		return out, fmt.Errorf("snapshot before restore: %w", err)
	}
	if out.Result != ResultSnapshot && out.Result != ResultClean {
		return out, fmt.Errorf("snapshot before restore: %s", out.Result)
	}
	*st = pre
	args := append([]string{"restore", "--source=" + s.Commit, "--worktree", "--"}, paths...)
	if _, err := sn.Git.Run(ctx, r, nil, nil, args...); err != nil {
		return out, err
	}
	return out, nil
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
