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

	"github.com/mrqwer/cairn/v3/internal/agents/index"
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
// branches marks a verdict that depends on the local branch tips (at is not
// an ancestor of HEAD), so its cache entry is also keyed by them.
type verdict struct {
	state, why string
	cache      bool
	branches   bool
}

// Evaluate sets the state of every anchor of the non-archived summaries, and
// their Stale and StaleWhy. Per repo it runs one rev-parse (toplevel and
// HEAD of the project's checkout) and one batch-check; diffs run only for
// objects that differ, and results are cached in anchors.json per HEAD.
// Git failures make the anchor unknown with the reason; only a cancelled
// ctx is an error. The returned summaries carry no parsed anchors, so
// evaluating them again re-reads their notes. Why texts are raw: callers print them via ui.SafeText.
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
			if a.Object == "" && a.SHA256 == "" {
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
		for j := range sum.Anchors {
			// Redacted like the cache keeps it, so a hit equals a fresh pass.
			sum.Anchors[j].Why = index.Redact(sum.Anchors[j].Why)
		}
		for j, st := range sum.Anchors {
			if IsStale(st.State) {
				sum.Stale = true
				sum.StaleWhy = staleTarget(sum, j) + ": " + st.Why
				break
			}
		}
	}
	for i := range out {
		// The parsed anchors belong to this pass only: a result evaluated
		// again is read from its note again, never from stale parsing.
		out[i].Parsed = nil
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
// from the index carry no parsed anchors (and redacted targets), so the note
// is read again and its current anchors replace the indexed ones (targets
// and symbols redacted as the index keeps them): a note edited since
// indexing is evaluated as it is now.
func (s Store) anchorPairs(sum *Summary) []anchorPair {
	needRead := false
	for _, st := range sum.Anchors {
		needRead = needRead || !st.unreadable
	}
	if sum.Parsed == nil && needRead {
		data, info, err := s.FS.ReadFileBeneath(s.Root.Resolved, sum.Ref, s.maxRead())
		if err != nil {
			for i := range sum.Anchors {
				sum.Anchors[i].State, sum.Anchors[i].Why = StateUnknown, "note not readable"
			}
			return nil
		}
		ids := make([]string, len(s.Projects))
		for i, p := range s.Projects {
			ids[i] = p.ID
		}
		fresh := ParseNote(sum.Ref, data, FileMeta{Size: info.Size(), Mtime: info.ModTime()}, ids).Summary
		sum.Anchors = fresh.Anchors
		for i := range sum.Anchors {
			st := &sum.Anchors[i]
			st.Target, st.Symbol, st.Why = index.Redact(st.Target), index.Redact(st.Symbol), index.Redact(st.Why)
		}
		sum.Parsed = fresh.Parsed
	}
	var out []anchorPair
	j := 0
	for i, st := range sum.Anchors {
		if !st.unreadable && j < len(sum.Parsed) {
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

// parseCheck reads "<oid> <type> <size>", or "<oid> submodule" for a
// gitlink whose commit is not in the repo; "<input> missing" is absent.
func parseCheck(line string) objInfo {
	f := strings.Fields(line)
	switch {
	case len(f) == 3:
		return objInfo{oid: f[0], typ: f[1], ok: true}
	case len(f) == 2 && f[1] == "submodule":
		return objInfo{oid: f[0], typ: "submodule", ok: true}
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
		if v, ok := cache.get(it.key, t.branches); ok {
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
	ev := &repoEval{s: s, ctx: ctx, repo: repo, head: head,
		renames: map[string]renameSet{}, pend: map[string]pendAnswer{}}
	cache.dropOtherHeads(repo, head)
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
			br := ""
			if v.branches {
				br = t.branches
			}
			cache.put(it.key, repo, head, br, v)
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
	renames map[string]renameSet  // per at
	pend    map[string]pendAnswer // per at
}

type renameSet struct {
	m       map[string]string // old -> new
	skipped bool              // git hit its rename limit
}

type pendAnswer struct {
	notAncestor, pending bool
	err                  error
}

func (e *repoEval) git(stdin []byte, args ...string) ([]byte, error) {
	return e.s.Git.Run(e.ctx, e.repo, stdin, args...)
}

// final is a cacheable verdict.
func final(state, why string) verdict { return verdict{state: state, why: why, cache: true} }

func failed(err error) verdict { return verdict{state: StateUnknown, why: "git: " + err.Error()} }

func (e *repoEval) eval(it *evalItem, cur, obj, at objInfo) verdict {
	a := it.a
	if cur.ok && strings.EqualFold(cur.oid, a.Object) {
		return verdict{state: StateFresh, cache: true}
	}
	if !obj.ok {
		return verdict{state: StateUnknown, why: "baseline object " + shortSHA(a.Object) + " missing (garbage-collected?)", cache: true}
	}
	// Spec 7.3: pending is decided first, for any differing object.
	branches := false
	if at.ok {
		p := e.pending(a.Commit)
		if p.err != nil {
			return failed(p.err)
		}
		if p.pending {
			return verdict{StatePending, "baseline " + a.Commit[:7] + " is on a local branch, not yet in HEAD", true, true}
		}
		branches = p.notAncestor
	}
	v := e.change(it, cur, obj, at)
	v.branches = branches
	return v
}

func (e *repoEval) change(it *evalItem, cur, obj, at objInfo) verdict {
	a := it.a
	var v verdict
	var n int
	var rng string
	switch {
	case !cur.ok:
		return e.gone(it, at)
	case obj.typ == "blob" && cur.typ == "tree":
		return verdict{state: StateChanged, why: "now a directory", cache: true}
	case obj.typ == "tree" && cur.typ == "blob":
		return verdict{state: StateChanged, why: "now a file", cache: true}
	case cur.typ == "submodule" || cur.typ == "commit":
		return verdict{state: StateChanged, why: "now a submodule", cache: true}
	case cur.typ != obj.typ:
		return verdict{state: StateChanged, why: "now a " + cur.typ, cache: true}
	case cur.typ == "blob":
		v, n, rng = e.blobChange(a, cur.oid)
	case cur.typ == "tree":
		v, n = e.treeChange(a.Object, cur.oid)
	default:
		return verdict{state: StateUnknown, why: "unexpected object type " + cur.typ, cache: true}
	}
	if v.state != StateChanged || v.why != "" {
		return v
	}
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
	return v
}

// gone is a target absent at HEAD: moved when git finds a rename since at.
func (e *repoEval) gone(it *evalItem, at objInfo) verdict {
	if !at.ok {
		return final(StateDeleted, "not present at HEAD")
	}
	rs, err := e.renamesSince(it.a.Commit)
	if err != nil {
		return failed(err)
	}
	to, ok := lookupRename(rs, it.res.RepoRel)
	if !ok {
		if rs.skipped {
			return final(StateUnknown, "rename detection skipped (too many changes since "+it.a.Commit[:7]+")")
		}
		return final(StateDeleted, "not present at HEAD")
	}
	return final(StateMoved, "moved to "+e.display(it, to))
}

// lookupRename is the new path of old in the rename set: a file renamed, or
// a directory whose files all moved under one new directory.
func lookupRename(rs renameSet, old string) (string, bool) {
	if to, ok := rs.m[old]; ok {
		return to, true
	}
	to := ""
	for o, n := range rs.m {
		if rest, cut := strings.CutPrefix(o, old+"/"); cut && strings.HasSuffix(n, "/"+rest) {
			cand := strings.TrimSuffix(n, "/"+rest)
			if to == "" || to == cand {
				to = cand
			} else {
				return "", false
			}
		}
	}
	return to, to != ""
}

// movedPath recomputes where a moved anchor's target went (as the anchor
// would name it), from git, not from the why text.
func (s Store) movedPath(ctx context.Context, a Anchor, project string) (string, error) {
	tc := newTops(true)
	res, err := s.resolveAnchor(ctx, a, project, tc)
	if err != nil {
		return "", err
	}
	if !res.InGit || a.Commit == "" {
		return "", errors.New("no git baseline to find the new path from")
	}
	var t top
	for _, c := range tc.m {
		if c.repo == res.Repo && c.head != "" {
			t = c
		}
	}
	if t.head == "" {
		return "", errors.New("repo has no HEAD")
	}
	ev := &repoEval{s: s, ctx: ctx, repo: res.Repo, head: t.head, renames: map[string]renameSet{}, pend: map[string]pendAnswer{}}
	rs, err := ev.renamesSince(a.Commit)
	if err != nil {
		return "", err
	}
	to, ok := lookupRename(rs, res.RepoRel)
	if !ok {
		return "", errors.New("no rename found")
	}
	return ev.display(&evalItem{a: a, res: res}, to), nil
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

// renamesSince maps old to new paths of the renames between at and HEAD;
// only deletions and renames are listed. When git skips rename detection
// (diff.renameLimit) the set says so instead of reporting false deletions.
func (e *repoEval) renamesSince(at string) (renameSet, error) {
	if rs, ok := e.renames[at]; ok {
		return rs, nil
	}
	o, warn, err := e.s.Git.run(e.ctx, e.repo, nil, "diff", "--no-ext-diff", "--no-textconv", "-M",
		"--diff-filter=DR", "--name-status", "-z", at, e.head)
	if err != nil {
		return renameSet{}, err
	}
	rs := renameSet{m: map[string]string{}, skipped: strings.Contains(warn, "rename detection was skipped")}
	f := strings.Split(string(o), "\x00")
	for i := 0; i < len(f); {
		st := f[i]
		if st == "" {
			i++
			continue
		}
		if st[0] == 'R' && i+2 < len(f) {
			rs.m[f[i+1]] = f[i+2]
			i += 3
			continue
		}
		i += 2
	}
	e.renames[at] = rs
	return rs, nil
}

// pending answers, once per at in a call, whether at is not an ancestor of
// HEAD and whether a local branch contains it.
func (e *repoEval) pending(at string) pendAnswer {
	if p, ok := e.pend[at]; ok {
		return p
	}
	var p pendAnswer
	_, err := e.git(nil, "merge-base", "--is-ancestor", at, e.head)
	var xe *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &xe) && xe.ExitCode() == 1:
		p.notAncestor = true
		o, err := e.git(nil, "branch", "--contains", at, "--format=%(refname)")
		p.err = err
		p.pending = err == nil && len(bytes.TrimSpace(o)) > 0
	default:
		p.err = err
	}
	e.pend[at] = p
	return p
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
			return final(StateChanged, "symbol "+a.Symbol+" not found"), 0, ""
		}
	}
	o, err := e.git(nil, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "-w", "-U0", a.Object, cur)
	if err != nil {
		return failed(err), 0, ""
	}
	if bytes.Contains(o, []byte("\nBinary files ")) || bytes.HasPrefix(o, []byte("Binary files ")) {
		return final(StateChanged, "binary file changed"), 0, ""
	}
	hunks := parseHunks(o)
	total := 0
	for _, h := range hunks {
		total += h.n
	}
	if total == 0 {
		return final(StateTouched, "whitespace-only change"), 0, ""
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
		rng := "L" + strconv.Itoa(a.Start)
		if end != a.Start {
			rng += "-" + strconv.Itoa(end)
		}
		if n == 0 {
			return final(StateTouched, strconv.Itoa(total)+" lines changed outside "+rng), 0, ""
		}
		return final(StateChanged, ""), n, rng
	}
	old, err := e.blob(a.Object)
	if err != nil {
		return failed(err), 0, ""
	}
	thr := min(e.s.staleLines(), (lineCount(old)+3)/4)
	thr = max(thr, 1)
	if total < thr {
		return final(StateTouched, fmt.Sprintf("%d lines changed, below %d", total, thr)), 0, ""
	}
	return final(StateChanged, ""), total, ""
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
		return final(StateTouched, "whitespace-only change"), 0
	}
	if n < e.s.staleLines() {
		return final(StateTouched, fmt.Sprintf("%d lines changed, below %d", n, e.s.staleLines())), 0
	}
	return final(StateChanged, ""), n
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
