package knowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Anchor states (knowledge spec 7.3).
const (
	StateFresh   = "fresh"
	StateTouched = "touched"
	StatePending = "pending"
	StateChanged = "changed"
	StateMoved   = "moved"
	StateDeleted = "deleted"
	StateUnknown = "unknown"
)

// IsStale reports whether an anchor state makes its note stale.
func IsStale(state string) bool {
	switch state {
	case StateChanged, StateMoved, StateDeleted, StateUnknown:
		return true
	}
	return false
}

// defaultStaleLines is knowledge.stale_lines when the store has none.
const defaultStaleLines = 10

func (s Store) staleLines() int {
	if s.StaleLines > 0 {
		return s.StaleLines
	}
	return defaultStaleLines
}

// evalItem is one baselined git anchor waiting for its repo's pass.
type evalItem struct {
	st  *AnchorState
	a   Anchor
	res Resolved
	key string
}

// verdict is an evaluated anchor; cache is false for transient failures.
type verdict struct {
	state, why string
	cache      bool
}

// Evaluate sets the state of every anchor of the non-archived summaries, and
// their Stale and StaleWhy. Per repo it runs one rev-parse (toplevel and
// HEAD of the project's checkout) and one batch-check; diffs run only for
// objects that differ, and results are cached in anchors.json per HEAD.
// Git failures make the anchor unknown with the reason; only a cancelled
// ctx is an error. Why texts are raw: callers print them via ui.SafeText.
func (s Store) Evaluate(ctx context.Context, sums []Summary) ([]Summary, error) {
	out := make([]Summary, len(sums))
	copy(out, sums)
	tc := newTops(true)
	cache := s.loadAnchorCache()
	byRepo := map[string][]*evalItem{}
	var order []string
	for i := range out {
		sum := &out[i]
		if sum.ArchivedAt != nil || len(sum.Anchors) == 0 {
			continue
		}
		sum.Anchors = append([]AnchorState(nil), sum.Anchors...)
		pairs := s.anchorPairs(sum)
		for _, p := range pairs {
			st, a := &sum.Anchors[p.idx], p.a
			if a.Commit == "" && a.Object == "" && a.SHA256 == "" {
				st.State, st.Why = StateUnknown, "no baseline"
				continue
			}
			if why := s.projectProblem(a, sum.Project); why != "" {
				st.State, st.Why = StateUnknown, why
				continue
			}
			res, err := s.resolveAnchor(ctx, a, sum.Project, tc)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				st.State, st.Why = StateUnknown, "git: "+err.Error()
				continue
			}
			if a.Object == "" {
				st.State, st.Why = s.evalSHA256(a, res)
				continue
			}
			if !res.InGit {
				st.State, st.Why = StateUnknown, s.whyNoRepo(a, sum.Project, res)
				continue
			}
			if _, ok := byRepo[res.Repo]; !ok {
				order = append(order, res.Repo)
			}
			byRepo[res.Repo] = append(byRepo[res.Repo], &evalItem{st: st, a: a, res: res})
		}
	}
	heads := map[string]top{}
	for _, t := range tc.m {
		if t.repo != "" {
			if old, ok := heads[t.repo]; !ok || old.head == "" {
				heads[t.repo] = t
			}
		}
	}
	dirty := false
	for _, repo := range order {
		d, err := s.evalRepo(ctx, repo, heads[repo], byRepo[repo], cache)
		if err != nil {
			return nil, err
		}
		dirty = dirty || d
	}
	for i := range out {
		sum := &out[i]
		if sum.ArchivedAt != nil {
			continue
		}
		sum.Stale, sum.StaleWhy = false, ""
		for j, st := range sum.Anchors {
			if IsStale(st.State) {
				sum.Stale = true
				sum.StaleWhy = staleTarget(sum, j) + ": " + st.Why
				break
			}
		}
	}
	if dirty {
		s.saveAnchorCache(cache)
	}
	return out, nil
}

// staleTarget is the anchor's path without its project prefix.
func staleTarget(sum *Summary, j int) string {
	t := sum.Anchors[j].Target
	if a, err := ParseAnchor(t); err == nil {
		return a.Path
	}
	return t
}

type anchorPair struct {
	idx int
	a   Anchor
}

// anchorPairs maps each readable AnchorState to its parsed anchor. Summaries
// from the index carry no parsed anchors (and redacted targets), so the
// note is read again; a note that changed since indexing gives its current
// anchors.
func (s Store) anchorPairs(sum *Summary) []anchorPair {
	readable := func(st AnchorState) bool { return !(st.State == StateUnknown && st.Why == "unreadable anchor") }
	n := 0
	for _, st := range sum.Anchors {
		if readable(st) {
			n++
		}
	}
	if len(sum.Parsed) != n {
		data, info, err := s.FS.ReadFileBeneath(s.Root.Resolved, sum.Ref, s.maxRead())
		if err != nil {
			for i := range sum.Anchors {
				if readable(sum.Anchors[i]) {
					sum.Anchors[i].State, sum.Anchors[i].Why = StateUnknown, "note not readable"
				}
			}
			return nil
		}
		ids := make([]string, len(s.Projects))
		for i, p := range s.Projects {
			ids[i] = p.ID
		}
		fresh := ParseNote(sum.Ref, data, FileMeta{Size: info.Size(), Mtime: info.ModTime()}, ids).Summary
		if len(fresh.Anchors) != len(sum.Anchors) {
			sum.Anchors = fresh.Anchors
		}
		sum.Parsed = fresh.Parsed
	}
	var out []anchorPair
	j := 0
	for i, st := range sum.Anchors {
		if readable(st) && j < len(sum.Parsed) {
			out = append(out, anchorPair{i, sum.Parsed[j]})
			j++
		}
	}
	return out
}

// projectProblem names a relative anchor whose project is not configured.
func (s Store) projectProblem(a Anchor, noteProject string) string {
	if strings.HasPrefix(a.Path, "/") || strings.HasPrefix(a.Path, "~/") {
		return ""
	}
	id := a.Project
	if id == "" {
		id = noteProject
	}
	if id == "" {
		return "no project"
	}
	if _, ok := s.project(id); !ok {
		return "unknown project " + id
	}
	return ""
}

// whyNoRepo explains a git-baselined anchor whose target is not in git now.
func (s Store) whyNoRepo(a Anchor, noteProject string, res Resolved) string {
	dir := filepath.Dir(res.Abs)
	if !strings.HasPrefix(a.Path, "/") && !strings.HasPrefix(a.Path, "~/") {
		id := a.Project
		if id == "" {
			id = noteProject
		}
		p, _ := s.project(id)
		dir = p.Root
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "repo missing"
	}
	return "not a git repository"
}

// evalSHA256 compares a file outside git with its sha256 baseline.
func (s Store) evalSHA256(a Anchor, res Resolved) (string, string) {
	if res.Abs == "" {
		return StateUnknown, "no path for the target"
	}
	st, err := s.FS.Stat(res.Abs)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return StateDeleted, "not found"
	case err != nil:
		return StateUnknown, "unreadable"
	case st.IsDir():
		return StateChanged, "now a directory"
	case !st.Mode().IsRegular():
		return StateChanged, "not a regular file"
	}
	f, err := os.Open(s.FS.Path(res.Abs))
	if err != nil {
		return StateUnknown, "unreadable"
	}
	defer func() { _ = f.Close() }()
	limit := s.Limits.MaxNoteBytes
	if limit <= 0 {
		limit = DefaultLimits.MaxNoteBytes
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, limit+1))
	if err != nil {
		return StateUnknown, "unreadable"
	}
	if n > limit {
		return StateChanged, fmt.Sprintf("larger than %d bytes", limit)
	}
	if strings.EqualFold(hex.EncodeToString(h.Sum(nil)), a.SHA256) {
		return StateFresh, ""
	}
	return StateChanged, "content changed (sha256 differs)"
}

// objInfo is one batch-check answer.
type objInfo struct {
	oid, typ string
	ok       bool
}

func parseCheck(line string) objInfo {
	f := strings.Fields(line)
	if len(f) == 3 {
		return objInfo{oid: f[0], typ: f[1], ok: true}
	}
	return objInfo{}
}

// evalRepo evaluates the anchors of one repo; it reports whether the cache
// gained entries. Only a cancelled ctx is an error.
func (s Store) evalRepo(ctx context.Context, repo string, t top, items []*evalItem, cache *anchorCache) (bool, error) {
	if t.head == "" {
		why := "repo has no HEAD"
		if t.headErr != nil {
			why = "git: " + t.headErr.Error()
		}
		for _, it := range items {
			it.st.State, it.st.Why = StateUnknown, why
		}
		return false, nil
	}
	head := t.head
	var miss []*evalItem
	for _, it := range items {
		it.key = anchorKey(repo, head, it.res.RepoRel, it.a, s.staleLines())
		if v, ok := cache.get(it.key); ok {
			it.st.State, it.st.Why = v.State, v.Why
			continue
		}
		miss = append(miss, it)
	}
	if len(miss) == 0 {
		return false, nil
	}
	// One batch-check: the target at HEAD, the baseline object, the commit.
	var in strings.Builder
	for _, it := range miss {
		in.WriteString(head + ":" + it.res.RepoRel + "\n" + it.a.Object + "\n")
		if it.a.Commit != "" {
			in.WriteString(it.a.Commit + "\n")
		}
	}
	o, err := s.Git.Run(ctx, repo, []byte(in.String()), "cat-file", "--batch-check")
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		for _, it := range miss {
			it.st.State, it.st.Why = StateUnknown, "git: "+err.Error()
		}
		return false, nil
	}
	lines := strings.Split(strings.TrimRight(string(o), "\n"), "\n")
	ev := &repoEval{s: s, ctx: ctx, repo: repo, head: head, renames: map[string]map[string]string{}}
	dirty := false
	k := 0
	for _, it := range miss {
		var cur, obj, at objInfo
		if k+1 < len(lines) {
			cur, obj = parseCheck(lines[k]), parseCheck(lines[k+1])
		}
		k += 2
		if it.a.Commit != "" {
			if k < len(lines) {
				at = parseCheck(lines[k])
			}
			k++
		}
		if at.typ != "commit" {
			at = objInfo{}
		}
		v := ev.eval(it, cur, obj, at)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		it.st.State, it.st.Why = v.state, v.why
		if v.cache {
			cache.put(it.key, repo, head, v)
			dirty = true
		}
	}
	return dirty, nil
}

type repoEval struct {
	s       Store
	ctx     context.Context
	repo    string
	head    string
	renames map[string]map[string]string // at -> old -> new
}

func (e *repoEval) git(stdin []byte, args ...string) ([]byte, error) {
	return e.s.Git.Run(e.ctx, e.repo, stdin, args...)
}

func failed(err error) verdict { return verdict{StateUnknown, "git: " + err.Error(), false} }

func (e *repoEval) eval(it *evalItem, cur, obj, at objInfo) verdict {
	a := it.a
	if cur.ok && strings.EqualFold(cur.oid, a.Object) {
		return verdict{StateFresh, "", true}
	}
	if !obj.ok {
		return verdict{StateUnknown, "baseline object " + shortSHA(a.Object) + " missing (garbage-collected?)", true}
	}
	var v verdict
	var n int
	var rng string
	counted := false
	switch {
	case !cur.ok:
		v = e.gone(it, at)
	case obj.typ == "blob" && cur.typ == "tree":
		v = verdict{StateChanged, "now a directory", true}
	case obj.typ == "tree" && cur.typ == "blob":
		v = verdict{StateChanged, "now a file", true}
	case cur.typ != obj.typ:
		v = verdict{StateChanged, "now a " + cur.typ, true}
	case cur.typ == "blob":
		v, n, rng = e.blobChange(a, cur.oid)
		counted = v.state == StateChanged && v.why == ""
	case cur.typ == "tree":
		v, n = e.treeChange(a.Object, cur.oid)
		counted = v.state == StateChanged && v.why == ""
	default:
		v = verdict{StateUnknown, "unexpected object type " + cur.typ, true}
	}
	if v.state != StateUnknown && IsStale(v.state) && at.ok {
		p, err := e.pending(a.Commit)
		if err != nil {
			return failed(err)
		}
		if p {
			// Not cached: deleting or merging the branch changes the answer
			// without moving HEAD.
			return verdict{StatePending, "baseline " + a.Commit[:7] + " is on a local branch, not yet in HEAD", false}
		}
	}
	if counted {
		why := strconv.Itoa(n) + " lines changed"
		if rng != "" {
			why += " in " + rng
		}
		if at.ok {
			o, err := e.git(nil, "rev-list", "--count", a.Commit+".."+e.head, "--", it.res.RepoRel)
			if err != nil {
				return failed(err)
			}
			why += " across " + strings.TrimSpace(string(o)) + " commits since " + a.Commit[:7]
		}
		v.why = why
	}
	return v
}

// gone is a target absent at HEAD: moved when git finds a rename since at.
func (e *repoEval) gone(it *evalItem, at objInfo) verdict {
	if !at.ok {
		return verdict{StateDeleted, "not present at HEAD", true}
	}
	ren, err := e.renamesSince(it.a.Commit)
	if err != nil {
		return failed(err)
	}
	old := it.res.RepoRel
	to, ok := ren[old]
	if !ok {
		// A directory: its files all renamed under one new directory.
		for o, n := range ren {
			if rest, cut := strings.CutPrefix(o, old+"/"); cut && strings.HasSuffix(n, "/"+rest) {
				cand := strings.TrimSuffix(n, "/"+rest)
				if to == "" || to == cand {
					to, ok = cand, true
				} else {
					ok = false
					break
				}
			}
		}
	}
	if !ok {
		return verdict{StateDeleted, "not present at HEAD", true}
	}
	return verdict{StateMoved, "moved to " + e.display(it, to), true}
}

// display shows a repo path as the anchor would name it: relative to the
// project root for project anchors, absolute otherwise.
func (e *repoEval) display(it *evalItem, repoRel string) string {
	a := it.a
	if strings.HasPrefix(a.Path, "/") || strings.HasPrefix(a.Path, "~/") {
		return filepath.Join(e.repo, filepath.FromSlash(repoRel))
	}
	pre := strings.TrimSuffix(it.res.RepoRel, a.Path)
	if rest, ok := strings.CutPrefix(repoRel, pre); ok {
		return rest
	}
	return repoRel
}

// renamesSince maps old to new paths of the renames between at and HEAD.
func (e *repoEval) renamesSince(at string) (map[string]string, error) {
	if m, ok := e.renames[at]; ok {
		return m, nil
	}
	o, err := e.git(nil, "diff", "--no-ext-diff", "--no-textconv", "-M", "--name-status", "-z", at, e.head)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	f := strings.Split(string(o), "\x00")
	for i := 0; i < len(f); {
		st := f[i]
		if st == "" {
			i++
			continue
		}
		if (st[0] == 'R' || st[0] == 'C') && i+2 < len(f) {
			if st[0] == 'R' {
				m[f[i+1]] = f[i+2]
			}
			i += 3
			continue
		}
		i += 2
	}
	e.renames[at] = m
	return m, nil
}

// pending: at is not an ancestor of HEAD but some local branch contains it.
func (e *repoEval) pending(at string) (bool, error) {
	_, err := e.git(nil, "merge-base", "--is-ancestor", at, e.head)
	if err == nil {
		return false, nil
	}
	var xe *exec.ExitError
	if !errors.As(err, &xe) || xe.ExitCode() != 1 {
		return false, err
	}
	o, err := e.git(nil, "branch", "--contains", at, "--format=%(refname)")
	if err != nil {
		return false, err
	}
	return len(bytes.TrimSpace(o)) > 0, nil
}

func (e *repoEval) blob(oid string) ([]byte, error) { return e.git(nil, "cat-file", "blob", oid) }

// blobChange compares a file anchor; why is left empty for a line-count
// verdict, which eval completes.
func (e *repoEval) blobChange(a Anchor, cur string) (verdict, int, string) {
	if a.Symbol != "" {
		b, err := e.blob(cur)
		if err != nil {
			return failed(err), 0, ""
		}
		if !bytes.Contains(b, []byte(a.Symbol)) {
			return verdict{StateChanged, "symbol " + a.Symbol + " not found", true}, 0, ""
		}
	}
	o, err := e.git(nil, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "-w", "-U0", a.Object, cur)
	if err != nil {
		return failed(err), 0, ""
	}
	hunks := parseHunks(o)
	total := 0
	for _, h := range hunks {
		total += h.n
	}
	if total == 0 {
		return verdict{StateTouched, "whitespace-only change", true}, 0, ""
	}
	if a.Start > 0 {
		end := a.End
		if end == 0 {
			end = a.Start
		}
		n := 0
		for _, h := range hunks {
			if h.touches(a.Start, end) {
				n += h.n
			}
		}
		rng := "L" + strconv.Itoa(a.Start) + "-" + strconv.Itoa(end)
		if n == 0 {
			return verdict{StateTouched, strconv.Itoa(total) + " lines changed outside " + rng, true}, 0, ""
		}
		return verdict{StateChanged, "", true}, n, rng
	}
	old, err := e.blob(a.Object)
	if err != nil {
		return failed(err), 0, ""
	}
	thr := min(e.s.staleLines(), (lineCount(old)+3)/4)
	thr = max(thr, 1)
	if total < thr {
		return verdict{StateTouched, fmt.Sprintf("%d lines changed, below %d", total, thr), true}, 0, ""
	}
	return verdict{StateChanged, "", true}, total, ""
}

// treeChange sums --numstat over the tree diff (a binary file counts 1).
func (e *repoEval) treeChange(obj, cur string) (verdict, int) {
	o, err := e.git(nil, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "-w", "--numstat", "-z", obj, cur)
	if err != nil {
		return failed(err), 0
	}
	n := 0
	for _, rec := range strings.Split(string(o), "\x00") {
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 {
			continue
		}
		if f[0] == "-" || f[1] == "-" {
			n++
			continue
		}
		ad, _ := strconv.Atoi(f[0])
		de, _ := strconv.Atoi(f[1])
		n += ad + de
	}
	if n == 0 {
		return verdict{StateTouched, "whitespace-only change", true}, 0
	}
	if n < e.s.staleLines() {
		return verdict{StateTouched, fmt.Sprintf("%d lines changed, below %d", n, e.s.staleLines()), true}, 0
	}
	return verdict{StateChanged, "", true}, n
}

func lineCount(b []byte) int {
	n := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n
}

type hunk struct {
	oldStart, oldCount int
	n                  int // added + deleted lines
}

// touches: the hunk changes old lines in [start, end], or inserts lines
// between two lines of the range.
func (h hunk) touches(start, end int) bool {
	if h.oldCount == 0 {
		return h.oldStart >= start && h.oldStart < end
	}
	return h.oldStart <= end && h.oldStart+h.oldCount-1 >= start
}

// parseHunks reads a -U0 diff: hunk headers and their +/- lines.
func parseHunks(diff []byte) []hunk {
	var hs []hunk
	for _, l := range strings.Split(string(diff), "\n") {
		switch {
		case strings.HasPrefix(l, "@@ -"):
			spec, _, _ := strings.Cut(l[4:], " ")
			st, cnt, hasCnt := strings.Cut(spec, ",")
			h := hunk{oldCount: 1}
			h.oldStart, _ = strconv.Atoi(st)
			if hasCnt {
				h.oldCount, _ = strconv.Atoi(cnt)
			}
			hs = append(hs, h)
		case len(hs) > 0 && (strings.HasPrefix(l, "+") || strings.HasPrefix(l, "-")):
			hs[len(hs)-1].n++
		}
	}
	return hs
}
