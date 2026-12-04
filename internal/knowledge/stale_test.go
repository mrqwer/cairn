package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type staleEnv struct {
	t *testing.T
	r *testRepo
	s Store
}

func newStaleEnv(t *testing.T) *staleEnv {
	t.Helper()
	r := newTestRepo(t)
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	return &staleEnv{t: t, r: r, s: s}
}

// base baselines target at commit ("" is HEAD) and returns the anchor text.
func (e *staleEnv) base(target, commit string) string {
	e.t.Helper()
	done, missing, err := e.s.Baseline(context.Background(), anchors(e.t, target), "p", commit)
	if err != nil || len(missing) != 0 || len(done) != 1 {
		e.t.Fatalf("baseline %s: %v %v %v", target, done, missing, err)
	}
	return done[0].String()
}

func noteSummary(project string, lines ...string) Summary {
	var b strings.Builder
	b.WriteString("---\ncairn: 1\nproject: " + project + "\nanchors:\n")
	for _, l := range lines {
		b.WriteString("  - " + l + "\n")
	}
	b.WriteString("---\n# n\n")
	return ParseNote("n.md", []byte(b.String()), FileMeta{Mtime: time.Unix(0, 0)}, nil).Summary
}

func (e *staleEnv) eval(lines ...string) Summary {
	e.t.Helper()
	out, err := e.s.Evaluate(context.Background(), []Summary{noteSummary("p", lines...)})
	if err != nil {
		e.t.Fatal(err)
	}
	return out[0]
}

func wantState(t *testing.T, sum Summary, i int, state, why string) {
	t.Helper()
	got := sum.Anchors[i]
	if got.State != state || (why != "*" && got.Why != why) {
		t.Fatalf("anchor %d: got %q %q, want %q %q", i, got.State, got.Why, state, why)
	}
}

func numbered(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func TestIsStale(t *testing.T) {
	for st, want := range map[string]bool{StateFresh: false, StateTouched: false, StatePending: false,
		StateChanged: true, StateMoved: true, StateDeleted: true, StateUnknown: true} {
		if IsStale(st) != want {
			t.Fatalf("IsStale(%s)", st)
		}
	}
}

func TestStaleUnchangedFresh(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", "package a\n")
	e.r.commit("one")
	a := e.base("a.go", "")
	e.r.write("b.go", "x\n")
	e.r.commit("two")
	sum := e.eval(a)
	wantState(t, sum, 0, StateFresh, "")
	if sum.Stale || sum.StaleWhy != "" {
		t.Fatalf("stale %v %q", sum.Stale, sum.StaleWhy)
	}
}

func TestStaleWhitespaceOnlyTouched(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", numbered(1, 20))
	e.r.commit("one")
	a := e.base("a.go", "")
	e.r.write("a.go", strings.ReplaceAll(numbered(1, 20), "line ", "line   "))
	e.r.commit("ws")
	sum := e.eval(a)
	wantState(t, sum, 0, StateTouched, "whitespace-only change")
	if sum.Stale {
		t.Fatal("whitespace-only change is not stale")
	}
}

func TestStaleBelowAndAboveThreshold(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("big.go", numbered(1, 100))
	e.r.write("small.go", numbered(1, 8))
	e.r.commit("one")
	big, small := e.base("big.go", ""), e.base("small.go", "")

	// big: threshold is stale_lines (10); small: ceil(8/4) = 2.
	e.r.write("big.go", numbered(1, 109))
	e.r.write("small.go", numbered(1, 9))
	e.r.commit("below")
	sum := e.eval(big, small)
	wantState(t, sum, 0, StateTouched, "9 lines changed, below 10")
	wantState(t, sum, 1, StateTouched, "1 lines changed, below 2")

	e.r.write("big.go", numbered(1, 110))
	e.r.write("small.go", numbered(1, 10))
	at := strings.Fields(big)[1][3:10]
	e.r.commit("above")
	sum = e.eval(big, small)
	wantState(t, sum, 0, StateChanged, "10 lines changed across 2 commits since "+at)
	wantState(t, sum, 1, StateChanged, "2 lines changed across 2 commits since "+at)
	if !sum.Stale || sum.StaleWhy != "big.go: 10 lines changed across 2 commits since "+at {
		t.Fatalf("stale %v %q", sum.Stale, sum.StaleWhy)
	}
}

func TestStaleRangeOverlapAndMiss(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", numbered(1, 40))
	e.r.commit("one")
	a := e.base("a.go#L10-20", "")
	at := strings.Fields(a)[1][3:10]
	e.r.write("a.go", strings.Replace(numbered(1, 40), "line 30\n", "line thirty\n", 1))
	e.r.commit("miss")
	wantState(t, e.eval(a), 0, StateTouched, "2 lines changed outside L10-20")
	e.r.write("a.go", strings.Replace(strings.Replace(numbered(1, 40), "line 30\n", "line thirty\n", 1), "line 15\n", "line fifteen\n", 1))
	e.r.commit("hit")
	wantState(t, e.eval(a), 0, StateChanged, "2 lines changed in L10-20 across 2 commits since "+at)
}

func TestStaleSymbolRemoved(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("pool.go", "package db\n\nfunc NewPool() {}\n"+numbered(1, 30))
	e.r.commit("one")
	a := e.base("pool.go sym=NewPool", "")
	e.r.write("pool.go", "package db\n\nfunc MakePool() {}\n"+numbered(1, 30))
	e.r.commit("rename symbol")
	sum := e.eval(a)
	wantState(t, sum, 0, StateChanged, "symbol NewPool not found")
	if sum.StaleWhy != "pool.go: symbol NewPool not found" {
		t.Fatalf("%q", sum.StaleWhy)
	}
}

func TestStaleRenameMoved(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("internal/db/pool.go", numbered(1, 30))
	e.r.commit("one")
	a := e.base("internal/db/pool.go", "")
	e.r.mv("internal/db", "internal/pg")
	e.r.commit("move")
	wantState(t, e.eval(a), 0, StateMoved, "moved to internal/pg/pool.go")
}

func TestStaleRenameMovedProjectSubdir(t *testing.T) {
	r := newTestRepo(t)
	r.write("svc/a.go", numbered(1, 30))
	r.commit("one")
	s := gitStore(t, Project{ID: "p", Root: filepath.Join(r.Dir, "svc")})
	e := &staleEnv{t: t, r: r, s: s}
	a := e.base("a.go", "")
	r.mv("svc/a.go", "svc/b.go")
	r.commit("move")
	wantState(t, e.eval(a), 0, StateMoved, "moved to b.go")
}

func TestStaleDeleted(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", numbered(1, 30))
	e.r.write("keep.go", "x\n")
	e.r.commit("one")
	a := e.base("a.go", "")
	e.r.rm("a.go")
	e.r.commit("rm")
	sum := e.eval(a)
	wantState(t, sum, 0, StateDeleted, "not present at HEAD")
	if !sum.Stale {
		t.Fatal("deleted is stale")
	}
}

// Review Focus 3: rebase onto a new base and squash-merge leave the file's
// blob equal, so the note stays fresh although the baseline commit is gone.
func TestStaleRebaseSquashFresh(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("f.go", numbered(1, 30))
	e.r.write("other.go", "1\n")
	e.r.commit("base")
	e.r.git("checkout", "-q", "-b", "feature")
	e.r.write("f.go", numbered(1, 60))
	e.r.commit("feature work")
	a := e.base("f.go", "")
	e.r.git("checkout", "-q", "main")
	e.r.write("other.go", "2\n")
	e.r.commit("main moves on")
	e.r.git("checkout", "-q", "feature")
	e.r.git("rebase", "-q", "main")
	e.r.git("checkout", "-q", "main")
	e.r.git("merge", "-q", "--squash", "feature")
	e.r.commit("squashed")
	e.r.git("branch", "-q", "-D", "feature")
	e.r.git("reflog", "expire", "--expire=now", "--all")
	e.r.git("gc", "-q", "--prune=now")
	wantState(t, e.eval(a), 0, StateFresh, "")
}

// Review Focus 3: a baseline whose objects were garbage-collected is unknown.
func TestStaleBaselineGCUnknown(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("f.go", "v1\n")
	e.r.commit("one")
	e.r.git("checkout", "-q", "-b", "tmp")
	e.r.write("f.go", "v2 only on tmp\n")
	e.r.commit("tmp")
	a := e.base("f.go", "")
	e.r.git("checkout", "-q", "main")
	e.r.git("branch", "-q", "-D", "tmp")
	e.r.git("reflog", "expire", "--expire=now", "--all")
	e.r.git("gc", "-q", "--prune=now")
	sum := e.eval(a)
	wantState(t, sum, 0, StateUnknown, "*")
	if !sum.Stale || !strings.Contains(sum.Anchors[0].Why, "missing (garbage-collected?)") {
		t.Fatalf("%+v", sum)
	}
}

// Review Focus 3: a file that became a directory is changed.
func TestStaleFileBecameDirectory(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("cfg", "x\n")
	e.r.commit("one")
	a := e.base("cfg", "")
	e.r.rm("cfg")
	e.r.write("cfg/inner.toml", "y\n")
	e.r.commit("dir")
	wantState(t, e.eval(a), 0, StateChanged, "now a directory")

	d := e.base("cfg", "")
	e.r.rm("cfg")
	e.r.write("cfg", "file again\n")
	e.r.commit("file")
	wantState(t, e.eval(d), 0, StateChanged, "now a file")
}

// Review finding 7: a path that became a submodule (gitlink) is changed.
func TestStaleBecameSubmodule(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("vendor/lib", "x\n")
	e.r.write("keep", "k\n")
	e.r.commit("one")
	a := e.base("vendor/lib", "")
	e.r.rm("vendor/lib")
	e.r.git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",vendor/lib")
	e.r.git("commit", "-q", "-m", "gitlink")
	wantState(t, e.eval(a), 0, StateChanged, "now a submodule")
}

// Review finding 1: a binary file has no hunks; any change is material.
func TestStaleBinaryFileChanged(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("img.bin", "a\x00b\x00"+numbered(1, 50))
	e.r.commit("one")
	whole, rng := e.base("img.bin", ""), e.base("img.bin#L2-3", "")
	e.r.write("img.bin", "a\x00c\x00"+numbered(1, 50))
	e.r.commit("two")
	sum := e.eval(whole, rng)
	wantState(t, sum, 0, StateChanged, "binary file changed")
	wantState(t, sum, 1, StateChanged, "binary file changed")
}

// Review finding 3: at= without obj= or sha256= has no baseline.
func TestStaleAtWithoutObjectNoBaseline(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", "x\n")
	at := e.r.commit("one")
	wantState(t, e.eval("a.go at="+at), 0, StateUnknown, "no baseline")
}

// An insertion strictly inside a range touches it; one right after its end
// does not; a single-line range renders as L<n>.
func TestStaleRangeInsertionAndSingleLine(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", numbered(1, 40))
	e.r.commit("one")
	inside, after, single := e.base("a.go#L10-20", ""), e.base("a.go#L5-9", ""), e.base("a.go#L30", "")
	at := strings.Fields(inside)[1][3:10]
	body := strings.Replace(numbered(1, 40), "line 15\n", "line 15\nnew a\nnew b\n", 1)
	body = strings.Replace(body, "line 30\n", "line XXX\n", 1)
	e.r.write("a.go", body)
	e.r.commit("insert")
	sum := e.eval(inside, after, single)
	wantState(t, sum, 0, StateChanged, "2 lines changed in L10-20 across 1 commits since "+at)
	wantState(t, sum, 1, StateTouched, "4 lines changed outside L5-9")
	wantState(t, sum, 2, StateChanged, "2 lines changed in L30 across 1 commits since "+at)
}

// Review finding 8: when git skips rename detection the anchor is unknown,
// not a false deletion.
func TestStaleRenameLimitUnknown(t *testing.T) {
	e := newStaleEnv(t)
	for i := 1; i <= 3; i++ {
		e.r.write(fmt.Sprintf("a%d", i), strings.ReplaceAll(numbered(1, 50), "line", fmt.Sprintf("f%d", i)))
	}
	e.r.commit("one")
	a := e.base("a1", "")
	at := strings.Fields(a)[1][3:10]
	for i := 1; i <= 3; i++ {
		e.r.mv(fmt.Sprintf("a%d", i), fmt.Sprintf("b%d", i))
		e.r.write(fmt.Sprintf("b%d", i), strings.ReplaceAll(numbered(1, 50), "line", fmt.Sprintf("f%d", i))+"extra\n")
	}
	e.r.commit("inexact renames")
	wantState(t, e.eval(a), 0, StateMoved, "moved to b1")
	e.r.git("config", "diff.renameLimit", "1")
	e.r.write("c", "new HEAD\n")
	e.r.commit("bump")
	wantState(t, e.eval(a), 0, StateUnknown, "rename detection skipped (too many changes since "+at+")")
}

func TestStalePendingOnBranch(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("f.go", numbered(1, 30))
	e.r.commit("base")
	e.r.git("checkout", "-q", "-b", "pr")
	e.r.write("f.go", numbered(1, 90))
	e.r.write("new.go", "package n\n")
	e.r.commit("pr work")
	f, n := e.base("f.go", ""), e.base("new.go", "")
	at := strings.Fields(f)[1][3:10]
	e.r.git("checkout", "-q", "main")
	var calls [][]string
	e.s.Git.hook = func(args []string) error { calls = append(calls, args); return nil }
	sum := e.eval(f, n)
	pend := "baseline " + at + " is on a local branch, not yet in HEAD"
	wantState(t, sum, 0, StatePending, pend)
	wantState(t, sum, 1, StatePending, pend)
	if sum.Stale {
		t.Fatal("pending is not stale")
	}
	// Both anchors share at: one merge-base and one branch --contains.
	nm, nb := 0, 0
	for _, c := range calls {
		switch c[0] {
		case "merge-base":
			nm++
		case "branch":
			nb++
		}
	}
	if nm != 1 || nb != 1 {
		t.Fatalf("pending not memoised per at: %v", calls)
	}
	// Unchanged HEAD and branch tips: cached, one rev-parse.
	calls = nil
	sum = e.eval(f, n)
	wantState(t, sum, 0, StatePending, pend)
	if len(calls) != 1 || calls[0][0] != "rev-parse" {
		t.Fatalf("cached pending ran %v", calls)
	}
	e.s.Git.hook = nil
	// Once the branch is gone the PR commit is in no local branch: stale.
	e.r.git("branch", "-q", "-D", "pr")
	sum = e.eval(f, n)
	wantState(t, sum, 0, StateChanged, "60 lines changed across 0 commits since "+at)
	wantState(t, sum, 1, StateDeleted, "not present at HEAD")
}

// Review finding 4: pending is decided before touched/changed.
func TestStalePendingSmallChange(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("f.go", numbered(1, 100))
	e.r.commit("base")
	e.r.git("checkout", "-q", "-b", "pr")
	e.r.write("f.go", numbered(1, 101))
	e.r.commit("tiny")
	f := e.base("f.go", "")
	e.r.git("checkout", "-q", "main")
	wantState(t, e.eval(f), 0, StatePending, "baseline "+strings.Fields(f)[1][3:10]+" is on a local branch, not yet in HEAD")
}

func TestStaleDirectoryAnchorNumstat(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("d/a.go", numbered(1, 20))
	e.r.write("d/b.go", numbered(1, 20))
	e.r.commit("one")
	a := e.base("d", "")
	at := strings.Fields(a)[1][3:10]
	e.r.write("d/a.go", numbered(1, 23))
	e.r.commit("small")
	wantState(t, e.eval(a), 0, StateTouched, "3 lines changed, below 10")
	e.r.write("d/b.go", numbered(1, 29))
	e.r.commit("more")
	wantState(t, e.eval(a), 0, StateChanged, "12 lines changed across 2 commits since "+at)
}

func TestStaleOutsideGitSHA256(t *testing.T) {
	isolateGit(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(p, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := gitStore(t)
	done, missing, err := s.Baseline(context.Background(), anchors(t, p), "", "")
	if err != nil || len(missing) != 0 || done[0].SHA256 == "" {
		t.Fatalf("%v %v %v", done, missing, err)
	}
	e := &staleEnv{t: t, s: s}
	a := done[0].String()
	wantState(t, e.eval(a), 0, StateFresh, "")
	if err := os.WriteFile(p, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantState(t, e.eval(a), 0, StateChanged, "content changed (sha256 differs)")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	wantState(t, e.eval(a), 0, StateDeleted, "not found")
}

func TestStaleRepoDeletedUnknown(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", "x\n")
	e.r.commit("one")
	a := e.base("a.go", "")
	if err := os.RemoveAll(filepath.Join(e.r.Dir, ".git")); err != nil {
		t.Fatal(err)
	}
	wantState(t, e.eval(a), 0, StateUnknown, "not a git repository")
	if err := os.RemoveAll(e.r.Dir); err != nil {
		t.Fatal(err)
	}
	wantState(t, e.eval(a), 0, StateUnknown, "repo missing")
}

func TestStaleNoBaselineAndUnreadable(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", "x\n")
	e.r.commit("one")
	sum := e.eval("a.go", "bad#anchor")
	wantState(t, sum, 0, StateUnknown, "no baseline")
	wantState(t, sum, 1, StateUnknown, "unreadable anchor")
	if !sum.Stale || sum.StaleWhy != "a.go: no baseline" {
		t.Fatalf("%v %q", sum.Stale, sum.StaleWhy)
	}
}

func TestStaleDetachedHeadAndShallow(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", numbered(1, 10))
	e.r.commit("one")
	old := e.base("a.go", "")
	e.r.write("a.go", numbered(1, 40))
	e.r.commit("two")
	e.r.write("b.go", "b\n")
	e.r.commit("three")
	e.r.git("checkout", "-q", "--detach", "HEAD")
	cur := e.base("a.go", "")
	sum := e.eval(old, cur)
	wantState(t, sum, 0, StateChanged, "30 lines changed across 1 commits since "+strings.Fields(old)[1][3:10])
	wantState(t, sum, 1, StateFresh, "")

	shallow, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shallow = filepath.Join(shallow, "clone")
	e.r.git("clone", "-q", "--depth", "1", "file://"+e.r.Dir, shallow)
	s := gitStore(t, Project{ID: "p", Root: shallow})
	out, err := s.Evaluate(context.Background(), []Summary{noteSummary("p", old, cur)})
	if err != nil {
		t.Fatal(err)
	}
	// The baseline object is not in the shallow clone.
	wantState(t, out[0], 0, StateUnknown, "baseline object "+strings.Fields(old)[2][4:16]+" missing (garbage-collected?)")
	wantState(t, out[0], 1, StateFresh, "")
}

// Review finding 6: a fresh why is redacted exactly like a cached one.
func TestStaleWhyRedactedLikeCache(t *testing.T) {
	e := newStaleEnv(t)
	sym := "AKIA" + strings.Repeat("Z", 16)
	e.r.write("k.go", "var "+sym+" = 1\n")
	e.r.commit("one")
	a := e.base("k.go sym="+sym, "")
	e.r.write("k.go", "var other = 1\n")
	e.r.commit("two")
	fresh := e.eval(a).Anchors[0].Why
	cached := e.eval(a).Anchors[0].Why
	if fresh != cached || strings.Contains(fresh, sym) {
		t.Fatalf("fresh %q cached %q", fresh, cached)
	}
}

// Review finding 11: an indexed note edited since (same anchor count) is
// evaluated with its current anchors and labels.
func TestStaleIndexedNoteEditedSameCount(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", "a\n")
	e.r.write("b.go", "b\n")
	e.r.commit("one")
	a, b := e.base("a.go", ""), e.base("b.go", "")
	e.r.rm("a.go")
	e.r.commit("rm a")
	p := put(t, e.s.Root.Resolved, "n.md", "---\ncairn: 1\nproject: p\nanchors:\n  - "+a+"\n---\n# n\n")
	refresh(t, e.s)
	// The indexed summary, as the index holds it (not yet evaluated).
	ents := e.s.Entries()
	if len(ents) != 1 {
		t.Fatalf("%v", ents)
	}
	sums := []Summary{ents[0].Summary}
	if err := os.WriteFile(p, []byte("---\ncairn: 1\nproject: p\nanchors:\n  - "+b+"\n---\n# n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := e.s.Evaluate(context.Background(), sums)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Anchors[0].Target != "b.go" {
		t.Fatalf("label %q", out[0].Anchors[0].Target)
	}
	wantState(t, out[0], 0, StateFresh, "")
}

func TestStaleWhyFormat(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("internal/db/pool.go", "package db\n\nfunc NewPool() {}\n"+numbered(1, 60))
	e.r.write("x.go", numbered(1, 40))
	e.r.commit("one")
	rng := e.base("internal/db/pool.go#L12-40", "")
	whole := e.base("x.go", "")
	at := strings.Fields(rng)[1][3:10]
	body := numbered(1, 60)
	for i := 0; i < 3; i++ {
		body = strings.Replace(body, fmt.Sprintf("line %d\n", 20+i), fmt.Sprintf("LINE %d\n", 20+i), 1)
		e.r.write("internal/db/pool.go", "package db\n\nfunc NewPool() {}\n"+body)
		e.r.commit(fmt.Sprintf("c%d", i))
	}
	e.r.write("x.go", numbered(1, 52))
	e.r.commit("x")
	sum := e.eval(rng, whole)
	wantState(t, sum, 0, StateChanged, "6 lines changed in L12-40 across 3 commits since "+at)
	wantState(t, sum, 1, StateChanged, "12 lines changed across 1 commits since "+at)
	if sum.StaleWhy != "internal/db/pool.go: 6 lines changed in L12-40 across 3 commits since "+at {
		t.Fatalf("%q", sum.StaleWhy)
	}

	// Without at only the object is known: no "across ..." part.
	noAt := strings.Join(strings.Fields(whole)[0:1], " ") + " " + strings.Fields(whole)[2]
	wantState(t, e.eval(noAt), 0, StateChanged, "12 lines changed")
}

func TestAnchorCacheSkipsGit(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", numbered(1, 40))
	e.r.write("b.go", numbered(1, 40))
	e.r.commit("one")
	a, b := e.base("a.go#L1-5", ""), e.base("b.go sym=line", "")
	e.r.write("a.go", numbered(1, 70))
	e.r.rm("b.go")
	e.r.commit("two")
	first := e.eval(a, b)
	var calls [][]string
	e.s.Git.hook = func(args []string) error { calls = append(calls, args); return nil }
	second := e.eval(a, b)
	if len(calls) != 1 || calls[0][0] != "rev-parse" {
		t.Fatalf("second evaluate ran %v", calls)
	}
	for i := range first.Anchors {
		if fmt.Sprint(first.Anchors[i]) != fmt.Sprint(second.Anchors[i]) {
			t.Fatalf("cached %+v != %+v", second.Anchors[i], first.Anchors[i])
		}
	}
	// A new HEAD evaluates again.
	e.s.Git.hook = nil
	e.r.write("c.go", "c\n")
	e.r.commit("three")
	calls = nil
	e.s.Git.hook = func(args []string) error { calls = append(calls, args); return nil }
	e.eval(a, b)
	if len(calls) < 2 {
		t.Fatalf("new HEAD must run git again: %v", calls)
	}
	// An unparsable cache is ignored.
	if err := os.WriteFile(filepath.Join(e.s.CacheDir, anchorCacheFile), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantState(t, e.eval(a, b), 1, StateDeleted, "*")
}

func TestArchivedNotEvaluated(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", "x\n")
	e.r.commit("one")
	a := e.base("a.go", "")
	sum := noteSummary("p", a)
	now := time.Now()
	sum.ArchivedAt = &now
	var calls [][]string
	e.s.Git.hook = func(args []string) error { calls = append(calls, args); return nil }
	out, err := e.s.Evaluate(context.Background(), []Summary{sum})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 || out[0].Anchors[0].State != "" || out[0].Stale {
		t.Fatalf("archived evaluated: %v %+v", calls, out[0])
	}
}

// Summaries from the index carry no parsed anchors; Evaluate reads the note.
func TestStaleFromIndexedSummary(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", numbered(1, 10))
	e.r.commit("one")
	a := e.base("a.go", "")
	e.r.rm("a.go")
	e.r.commit("rm")
	put(t, e.s.Root.Resolved, "n.md", "---\ncairn: 1\nproject: p\nanchors:\n  - "+a+"\n---\n# n\n")
	refresh(t, e.s)
	sums, err := e.s.List(context.Background(), Filter{})
	if err != nil || len(sums) != 1 {
		t.Fatalf("%v %v", sums, err)
	}
	out, err := e.s.Evaluate(context.Background(), sums)
	if err != nil {
		t.Fatal(err)
	}
	wantState(t, out[0], 0, StateDeleted, "not present at HEAD")
}

func TestGitOutputBounded(t *testing.T) {
	r := newTestRepo(t)
	r.write("big", strings.Repeat("x", 4096))
	r.commit("one")
	g := Git{MaxOutput: 1024}
	_, err := g.Run(context.Background(), r.Dir, nil, "cat-file", "blob", "HEAD:big")
	if !errors.Is(err, ErrGitOutput) {
		t.Fatalf("want ErrGitOutput, got %v", err)
	}
	g.MaxOutput = 8192
	if out, err := g.Run(context.Background(), r.Dir, nil, "cat-file", "blob", "HEAD:big"); err != nil || len(out) != 4096 {
		t.Fatalf("%d %v", len(out), err)
	}
}

// An evaluated summary evaluated again reads its note again (no stale parse).
func TestEvaluateEvaluatedSummaryRereadsNote(t *testing.T) {
	e := newStaleEnv(t)
	e.r.write("a.go", "a\n")
	e.r.write("b.go", "b\n")
	e.r.commit("one")
	a, b := e.base("a.go", ""), e.base("b.go", "")
	e.r.rm("a.go")
	e.r.commit("rm a")
	p := put(t, e.s.Root.Resolved, "n.md", "---\ncairn: 1\nproject: p\nanchors:\n  - "+a+"\n---\n# n\n")
	sums, err := e.s.List(context.Background(), Filter{})
	if err != nil || len(sums) != 1 {
		t.Fatalf("%v %v", sums, err)
	}
	wantState(t, sums[0], 0, StateDeleted, "*")
	if err := os.WriteFile(p, []byte("---\ncairn: 1\nproject: p\nanchors:\n  - "+b+"\n---\n# n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := e.s.Evaluate(context.Background(), sums)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Anchors[0].Target != "b.go" {
		t.Fatalf("label %q", out[0].Anchors[0].Target)
	}
	wantState(t, out[0], 0, StateFresh, "")
}
