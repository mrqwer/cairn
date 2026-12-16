package wip

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

func snap(t *testing.T, s Snapshotter, r Repo, st *RepoState) Outcome {
	t.Helper()
	out, err := s.Snapshot(context.Background(), r, st)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	return out
}

// treeFiles lists the paths in a commit's tree.
func treeFiles(t *testing.T, g func(...string) string, commit string) []string {
	t.Helper()
	out := g("ls-tree", "-r", "-z", "--name-only", commit)
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

func TestSnapshotLeavesIndexHeadWorktreeIdentical(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, "a.txt"), "staged\n")
	g("add", "a.txt")
	write(t, filepath.Join(r.WorkTree, "b.txt"), "unstaged\n")
	write(t, filepath.Join(r.WorkTree, "new", "u.txt"), "untracked\n")
	before := snapshotChecksums(t, r)
	cached := g("diff", "--cached")
	st := &RepoState{}
	out := snap(t, testSnapshotter(t), r, st)
	if out.Result != "snapshot" || out.Ref != "refs/wip/main/main" || out.Commit == "" {
		t.Fatalf("outcome %+v", out)
	}
	if after := snapshotChecksums(t, r); !reflect.DeepEqual(before, after) {
		t.Fatalf("repository changed:\nbefore %v\nafter  %v", before, after)
	}
	if got := g("diff", "--cached"); got != cached {
		t.Fatalf("staged diff changed:\n%s\nvs\n%s", cached, got)
	}
	for path, want := range map[string]string{"a.txt": "staged\n", "b.txt": "unstaged\n", "new/u.txt": "untracked\n"} {
		if got := g("show", out.Commit+":"+path); got != want {
			t.Fatalf("%s in snapshot = %q, want %q", path, got, want)
		}
	}
	if got := strings.TrimSpace(g("rev-parse", "refs/wip/main/main")); got != out.Commit {
		t.Fatalf("ref %s, commit %s", got, out.Commit)
	}
	if st.LastTree == "" || st.ChangeHash == "" || st.LastSnap.IsZero() {
		t.Fatalf("state not updated: %+v", st)
	}
	// No temp index is left behind.
	left, _ := os.ReadDir(filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "cairn", "wip"))
	if len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestUnchangedSkipsSecondRun(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	p := filepath.Join(r.WorkTree, "a.txt")
	write(t, p, "one\n")
	st := &RepoState{}
	if out := snap(t, s, r, st); out.Result != "snapshot" {
		t.Fatalf("first %+v", out)
	}
	if out := snap(t, s, r, st); out.Result != "unchanged" {
		t.Fatalf("second %+v", out)
	}
	// Same size, new content and mtime: the change hash differs.
	write(t, p, "two\n")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
	out := snap(t, s, r, st)
	if out.Result != "snapshot" {
		t.Fatalf("third %+v", out)
	}
	if got := g("show", out.Commit+":a.txt"); got != "two\n" {
		t.Fatalf("a.txt = %q", got)
	}
}

func TestCleanRepoNothingToSave(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	if out := snap(t, testSnapshotter(t), r, &RepoState{}); out.Result != "clean" {
		t.Fatalf("outcome %+v", out)
	}
	if refs := refList(t, g); len(refs) != 0 {
		t.Fatalf("refs %v", refs)
	}
}

func TestGitignoreHonouredAndBigFileSkipped(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, ".gitignore"), "build/\n")
	write(t, filepath.Join(r.WorkTree, "build", "x"), "ignored\n")
	write(t, filepath.Join(r.WorkTree, "small.txt"), "small\n")
	write(t, filepath.Join(r.WorkTree, "big.bin"), strings.Repeat("x", 25<<20))
	out := snap(t, testSnapshotter(t), r, &RepoState{})
	if out.Result != "snapshot" || !slices.Equal(out.Skipped, []string{"big.bin"}) {
		t.Fatalf("outcome %+v", out)
	}
	files := treeFiles(t, g, out.Commit)
	for _, f := range []string{"build/x", "big.bin"} {
		if slices.Contains(files, f) {
			t.Fatalf("%s in tree %v", f, files)
		}
	}
	if !slices.Contains(files, "small.txt") || !slices.Contains(files, ".gitignore") {
		t.Fatalf("tree %v", files)
	}
	msg := g("log", "-1", "--format=%B", out.Commit)
	if !strings.Contains(msg, "skipped (> 20MB): big.bin") {
		t.Fatalf("message %q", msg)
	}
}

func TestCredentialFilesNeverSnapshotted(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, ".env"), "TOKEN=x\n")
	write(t, filepath.Join(r.WorkTree, "conf", "server.KEY"), "k\n")
	write(t, filepath.Join(r.WorkTree, "keep.txt"), "k\n")
	out := snap(t, testSnapshotter(t), r, &RepoState{})
	files := treeFiles(t, g, out.Commit)
	if slices.Contains(files, ".env") || slices.Contains(files, "conf/server.KEY") || !slices.Contains(files, "keep.txt") {
		t.Fatalf("tree %v", files)
	}
}

func TestNotChainedParentIsHead(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	head := strings.TrimSpace(g("rev-parse", "HEAD"))
	st := &RepoState{}
	write(t, filepath.Join(r.WorkTree, "a.txt"), "first\n")
	o1 := snap(t, s, r, st)
	write(t, filepath.Join(r.WorkTree, "a.txt"), "second change\n")
	o2 := snap(t, s, r, st)
	if o1.Result != "snapshot" || o2.Result != "snapshot" || o1.Commit == o2.Commit {
		t.Fatalf("%+v %+v", o1, o2)
	}
	for _, c := range []string{o1.Commit, o2.Commit} {
		if p := strings.TrimSpace(g("log", "-1", "--format=%P", c)); p != head {
			t.Fatalf("parent of %s = %q, want %s", c, p, head)
		}
		if a := strings.TrimSpace(g("log", "-1", "--format=%an <%ae>|%cn <%ce>", c)); a != "cairn wip <wip@cairn.invalid>|cairn wip <wip@cairn.invalid>" {
			t.Fatalf("identity %q", a)
		}
	}
	if n := len(strings.Fields(g("reflog", "show", "--format=%H", "refs/wip/main/main"))); n != 2 {
		t.Fatalf("reflog entries %d", n)
	}
}

func TestSkipWhileRebaseOrIndexLock(t *testing.T) {
	for _, marker := range []string{"index.lock", "MERGE_HEAD", "rebase-merge", "rebase-apply", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG"} {
		t.Run(marker, func(t *testing.T) {
			r, g := newRepo(t, repoOpts{})
			write(t, filepath.Join(r.WorkTree, "a.txt"), "dirty\n")
			p := filepath.Join(r.GitDir, marker)
			if strings.HasPrefix(marker, "rebase") {
				if err := os.Mkdir(p, 0o755); err != nil {
					t.Fatal(err)
				}
			} else {
				write(t, p, "")
			}
			if Busy(r) != marker {
				t.Fatalf("Busy = %q", Busy(r))
			}
			out := snap(t, testSnapshotter(t), r, &RepoState{})
			if out.Result != "busy" {
				t.Fatalf("outcome %+v", out)
			}
			if refs := refList(t, g); len(refs) != 0 {
				t.Fatalf("refs %v", refs)
			}
		})
	}
}

func TestUnbornAndDetachedRefNames(t *testing.T) {
	t.Run("unborn", func(t *testing.T) {
		r, g := newRepo(t, repoOpts{Unborn: true})
		write(t, filepath.Join(r.WorkTree, "x.txt"), "x\n")
		out := snap(t, testSnapshotter(t), r, &RepoState{})
		if out.Result != "snapshot" || out.Ref != "refs/wip/main/main" {
			t.Fatalf("outcome %+v", out)
		}
		if p := strings.TrimSpace(g("log", "-1", "--format=%P", out.Commit)); p != "" {
			t.Fatalf("parent %q", p)
		}
		if got := g("show", out.Commit+":x.txt"); got != "x\n" {
			t.Fatalf("x.txt %q", got)
		}
	})
	t.Run("detached", func(t *testing.T) {
		r, g := newRepo(t, repoOpts{})
		head := strings.TrimSpace(g("rev-parse", "HEAD"))
		g("checkout", "-q", "--detach")
		write(t, filepath.Join(r.WorkTree, "a.txt"), "d\n")
		out := snap(t, testSnapshotter(t), r, &RepoState{})
		if out.Ref != "refs/wip/main/detached-"+head[:12] {
			t.Fatalf("outcome %+v", out)
		}
	})
}

func TestRefName(t *testing.T) {
	r := Repo{WorktreeID: "abc"}
	if got := RefName(r, HeadInfo{Branch: "feat/x", Commit: "0123456789abcdef"}); got != "refs/wip/abc/feat/x" {
		t.Fatal(got)
	}
	if got := RefName(r, HeadInfo{Detached: true, Commit: "0123456789abcdef"}); got != "refs/wip/abc/detached-0123456789ab" {
		t.Fatal(got)
	}
}

func TestLinkedWorktreeOwnRef(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	wt := filepath.Join(filepath.Dir(r.WorkTree), "wt2")
	g("worktree", "add", "-q", "-b", "side", wt)
	repos, err := Discover([]string{filepath.Dir(r.WorkTree)}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 {
		t.Fatalf("repos %+v", repos)
	}
	var linked Repo
	for _, x := range repos {
		if x.WorkTree == wt {
			linked = x
		}
	}
	if linked.WorktreeID == "main" || len(linked.WorktreeID) != 12 || linked.CommonDir != r.CommonDir {
		t.Fatalf("linked %+v", linked)
	}
	s := testSnapshotter(t)
	write(t, filepath.Join(r.WorkTree, "a.txt"), "main dirty\n")
	write(t, filepath.Join(wt, "a.txt"), "wt dirty\n")
	before := snapshotChecksums(t, linked)
	o1 := snap(t, s, r, &RepoState{})
	o2 := snap(t, s, linked, &RepoState{})
	if o1.Ref != "refs/wip/main/main" || o2.Ref != "refs/wip/"+linked.WorktreeID+"/side" {
		t.Fatalf("%+v %+v", o1, o2)
	}
	if after := snapshotChecksums(t, linked); !reflect.DeepEqual(before, after) {
		t.Fatal("linked worktree changed")
	}
	refs := refList(t, g)
	if !slices.Contains(refs, o1.Ref) || !slices.Contains(refs, o2.Ref) {
		t.Fatalf("refs %v", refs)
	}
	if got := gitIn(t, wt, "show", o2.Commit+":a.txt"); got != "wt dirty\n" {
		t.Fatalf("a.txt %q", got)
	}
}

func TestNewlineFilenameAndDeletion(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, "a\nb"), "nl\n")
	if err := os.Remove(filepath.Join(r.WorkTree, "b.txt")); err != nil {
		t.Fatal(err)
	}
	out := snap(t, testSnapshotter(t), r, &RepoState{})
	files := treeFiles(t, g, out.Commit)
	if !slices.Contains(files, "a\nb") || slices.Contains(files, "b.txt") || !slices.Contains(files, "a.txt") {
		t.Fatalf("tree %q", files)
	}
	if got := g("show", out.Commit+":a\nb"); got != "nl\n" {
		t.Fatalf("content %q", got)
	}
}

func TestSizeCapStopsWithCapped(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	s.Cfg.SizeCap = config.Size{Bytes: 1 << 20}
	write(t, filepath.Join(r.WorkTree, "one.bin"), strings.Repeat("1", 1<<20))
	write(t, filepath.Join(r.WorkTree, "two.bin"), strings.Repeat("2", 1<<20))
	st := &RepoState{}
	out := snap(t, s, r, st)
	if out.Result != "capped" || !st.Capped || out.NewBytes < 2<<20 {
		t.Fatalf("outcome %+v state %+v", out, st)
	}
	if refs := refList(t, g); len(refs) != 0 {
		t.Fatalf("refs %v", refs)
	}
}

func TestLedgerCountsTowardCap(t *testing.T) {
	r, _ := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	s.Cfg.SizeCap = config.Size{Bytes: 1 << 20}
	now := s.Now()
	st := &RepoState{Ledger: []LedgerEntry{
		{TS: now.Add(-24 * time.Hour), Bytes: 900 << 10},
		{TS: now.Add(-30 * 24 * time.Hour), Bytes: 100 << 20}, // outside 14 days
	}}
	write(t, filepath.Join(r.WorkTree, "x.bin"), strings.Repeat("x", 200<<10))
	if out := snap(t, s, r, st); out.Result != "capped" {
		t.Fatalf("outcome %+v", out)
	}
	st.Ledger = st.Ledger[1:]
	st.ChangeHash = ""
	out := snap(t, s, r, st)
	if out.Result != "snapshot" || st.Capped {
		t.Fatalf("outcome %+v state %+v", out, st)
	}
	if len(st.Ledger) != 1 || st.Ledger[0].Bytes != out.NewBytes {
		t.Fatalf("ledger %+v (old entries pruned, new one added)", st.Ledger)
	}
}

func TestReflogExpireCalledWithSpecValue(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	r := Repo{WorkTree: dir, GitDir: filepath.Join(dir, ".git"), CommonDir: filepath.Join(dir, ".git"), WorktreeID: "main"}
	pre := []string{"git", "-C", dir}
	key := func(args ...string) string { return strings.Join(append(append([]string{}, pre...), args...), " ") }
	head := "1111111111111111111111111111111111111111"
	f := &execx.FakeRunner{Responses: map[string]execx.Response{
		key("status", "--porcelain=v2", "-z", "--untracked-files=all", "--no-renames"): {Out: []byte("? n.txt\x00")},
		key("symbolic-ref", "-q", "HEAD"):                                              {Out: []byte("refs/heads/main\n")},
		key("rev-parse", "-q", "--verify", "HEAD^{commit}"):                            {Out: []byte(head + "\n")},
		key("read-tree", head):                                                         {},
		key("update-index", "--add", "--remove", "-z", "--stdin"):                      {},
		key("write-tree"):                {Out: []byte("2222222222222222222222222222222222222222\n")},
		key("rev-parse", head+"^{tree}"): {Out: []byte("4444444444444444444444444444444444444444\n")},
		key("for-each-ref", "--format=%(refname) %(objectname)", "refs/wip/main"):                                                           {},
		key("diff-tree", "-r", "-z", "--no-renames", head, "2222222222222222222222222222222222222222"):                                      {},
		key("commit-tree", "--no-gpg-sign", "2222222222222222222222222222222222222222", "-p", head, "-m", "cairn wip 2026-12-10T12:01:00Z"): {Out: []byte("3333333333333333333333333333333333333333\n")},
		key("update-ref", "--create-reflog", "-m", "cairn wip", "refs/wip/main/main", "3333333333333333333333333333333333333333"):           {},
		key("reflog", "expire", "--expire=14.days", "--expire-unreachable=14.days", "refs/wip/main/main"):                                   {},
	}}
	s := testSnapshotter(t)
	s.Git = Git{Runner: f}
	write(t, filepath.Join(dir, "n.txt"), "n\n")
	out, err := s.Snapshot(context.Background(), r, &RepoState{})
	if err != nil || out.Result != "snapshot" {
		t.Fatalf("%+v %v", out, err)
	}
	last := f.Calls[len(f.Calls)-1]
	if strings.Join(last, " ") != key("reflog", "expire", "--expire=14.days", "--expire-unreachable=14.days", "refs/wip/main/main") {
		t.Fatalf("last call %v", last)
	}
	for i, env := range f.Envs {
		for _, want := range []string{"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"} {
			if !slices.Contains(env, want) {
				t.Fatalf("call %v env %v lacks %s", f.Calls[i], env, want)
			}
		}
	}
}

func TestExpireSpan(t *testing.T) {
	for d, want := range map[time.Duration]string{14 * 24 * time.Hour: "14.days", 36 * time.Hour: "36.hours", 0: "14.days"} {
		if got := expireSpan(d); got != want {
			t.Fatalf("%v: %q want %q", d, got, want)
		}
	}
}

func TestCheckRefspecs(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	g("remote", "add", "o", "https://example.invalid/o.git")
	g("remote", "add", "safe", "https://example.invalid/s.git")
	g("config", "--add", "remote.o.fetch", "+refs/*:refs/remotes/o/*")
	g("remote", "add", "m", "https://example.invalid/m.git")
	g("config", "remote.m.mirror", "true")
	g("remote", "add", "p", "https://example.invalid/p.git")
	g("config", "remote.p.push", "refs/wip/*:refs/wip/*")
	got := CheckRefspecs(context.Background(), Git{Runner: execx.OSRunner{}}, r)
	want := []string{"remote.m.mirror true", "remote.o.fetch +refs/*:refs/remotes/o/*", "remote.p.push refs/wip/*:refs/wip/*"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestRefspecMatches(t *testing.T) {
	for spec, want := range map[string]bool{
		"+refs/heads/*:refs/remotes/o/*": false, "+refs/*:refs/remotes/o/*": true, "refs/wip/*": true,
		"refs/wip/main/main:refs/x": true, ":": false, "^refs/wip/*": false, "refs/w*:refs/w*": true, "*:*": true,
		"refs/tags/*:refs/tags/*": false, "HEAD": false,
	} {
		if got := refspecMatchesWIP(spec); got != want {
			t.Errorf("%q: %v", spec, got)
		}
	}
}

func TestRunAllOldestFirstAndCap(t *testing.T) {
	isolate(t)
	base := t.TempDir()
	var repos []Repo
	g := map[string]func(...string) string{}
	for _, name := range []string{"r1", "r2", "r3"} {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "init", "-q", "-b", "main")
		write(t, filepath.Join(dir, "f.txt"), name+"\n")
		gd := filepath.Join(dir, ".git")
		repos = append(repos, Repo{WorkTree: dir, GitDir: gd, CommonDir: gd, WorktreeID: "main"})
		g[dir] = func(a ...string) string { return gitIn(t, dir, a...) }
	}
	// r2 has a lock (busy) and r1 was run most recently.
	write(t, filepath.Join(repos[1].GitDir, "index.lock"), "")
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st := &State{Repos: map[string]RepoState{
		repos[0].WorkTree: {LastRun: now.Add(-time.Minute)},
		repos[1].WorkTree: {LastRun: now.Add(-time.Hour)},
	}}
	log := events.Log{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(t.TempDir(), "events.jsonl")}
	s := testSnapshotter(t)
	outs := RunAll(context.Background(), s, repos, st, log, 2, nil)
	if len(outs) != 2 || outs[0].Repo != repos[2].WorkTree || outs[1].Repo != repos[1].WorkTree {
		t.Fatalf("outcomes %+v", outs)
	}
	if outs[0].Result != "snapshot" || outs[1].Result != "busy" {
		t.Fatalf("outcomes %+v", outs)
	}
	if refs := refList(t, g[repos[0].WorkTree]); len(refs) != 0 {
		t.Fatalf("r1 over the cap was snapshotted: %v", refs)
	}
	if st.Repos[repos[2].WorkTree].LastRun.IsZero() || st.Repos[repos[2].WorkTree].LastSnap.IsZero() {
		t.Fatalf("state %+v", st.Repos)
	}
	evs, _, _ := log.ReadFrom(0)
	if len(evs) != 1 || evs[0].Kind != events.KindWIPSnapshot {
		t.Fatalf("events %+v", evs)
	}
	d := evs[0].Data
	if d["repos"] != float64(2) || d["snapshots"] != float64(1) || d["skipped"] != float64(1) || d["failed"] != float64(0) {
		t.Fatalf("summary %v", d)
	}
}

func TestRunAllRecordsFailureAndContinues(t *testing.T) {
	isolate(t)
	base := t.TempDir()
	bad := Repo{WorkTree: filepath.Join(base, "gone"), GitDir: filepath.Join(base, "gone", ".git"), CommonDir: filepath.Join(base, "gone", ".git"), WorktreeID: "main"}
	r, _ := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, "a.txt"), "x\n")
	st := &State{Repos: map[string]RepoState{bad.WorkTree: {Failures: 2}}}
	log := events.Log{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(t.TempDir(), "events.jsonl")}
	outs := RunAll(context.Background(), testSnapshotter(t), []Repo{bad, r}, st, log, 50, nil)
	if len(outs) != 2 || outs[0].Result != "failed" || outs[1].Result != "snapshot" {
		t.Fatalf("outcomes %+v", outs)
	}
	if rs := st.Repos[bad.WorkTree]; rs.Failures != 3 || rs.LastError == "" {
		t.Fatalf("state %+v", rs)
	}
	evs, _, _ := log.ReadFrom(0)
	if len(evs) != 2 || evs[0].Data["repo"] != bad.WorkTree || evs[1].Data["failed"] != float64(1) {
		t.Fatalf("events %+v", evs)
	}
}

func TestRunAllCapEventOnTransitionOnly(t *testing.T) {
	r, _ := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	s.Cfg.SizeCap = config.Size{Bytes: 10}
	write(t, filepath.Join(r.WorkTree, "x.bin"), strings.Repeat("x", 100))
	st := &State{}
	log := events.Log{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(t.TempDir(), "events.jsonl")}
	RunAll(context.Background(), s, []Repo{r}, st, log, 50, nil)
	RunAll(context.Background(), s, []Repo{r}, st, log, 50, nil)
	evs, _, _ := log.ReadFrom(0)
	caps := 0
	for _, e := range evs {
		if e.Kind == events.KindWIPCap {
			caps++
		}
	}
	if caps != 1 || !st.Repos[r.WorkTree].Capped {
		t.Fatalf("cap events %d, state %+v", caps, st.Repos)
	}
}

func TestStateRoundTrip(t *testing.T) {
	isolate(t)
	p := StatePath(t.TempDir())
	root := fsx.Root{Dir: "/"}
	st, err := LoadState(root, p)
	if err != nil || st.Repos == nil || len(st.Repos) != 0 {
		t.Fatalf("%+v %v", st, err)
	}
	st.Repos["/x"] = RepoState{ChangeHash: "h", Failures: 1}
	if err := st.Save(root, p); err != nil {
		t.Fatal(err)
	}
	back, err := LoadState(root, p)
	if err != nil || back.Repos["/x"].ChangeHash != "h" {
		t.Fatalf("%+v %v", back, err)
	}
	if !strings.HasSuffix(p, filepath.Join("wip", "state.json")) {
		t.Fatal(p)
	}
}

func TestRunAllStoresRefspecFindings(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	g("remote", "add", "m", "https://example.invalid/m.git")
	g("config", "remote.m.mirror", "true")
	st := &State{}
	log := events.Log{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(t.TempDir(), "events.jsonl")}
	RunAll(context.Background(), testSnapshotter(t), []Repo{r}, st, log, 50, nil)
	if got := st.Repos[r.WorkTree].Refspecs; !slices.Equal(got, []string{"remote.m.mirror true"}) {
		t.Fatalf("refspecs %q", got)
	}
}

func objectCount(t *testing.T, g func(...string) string) string {
	t.Helper()
	var keep []string
	for _, l := range strings.Split(g("count-objects", "-v"), "\n") {
		if strings.HasPrefix(l, "count:") || strings.HasPrefix(l, "in-pack:") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, " ")
}

func TestCapCheckedBeforeBlobsWritten(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	s.Cfg.SizeCap = config.Size{Bytes: 2 << 20}
	for i := range 4 {
		write(t, filepath.Join(r.WorkTree, fmt.Sprintf("f%d.bin", i)), strings.Repeat(fmt.Sprint(i), 2<<20))
	}
	before := objectCount(t, g)
	st := &RepoState{}
	if out := snap(t, s, r, st); out.Result != "capped" || !st.Capped {
		t.Fatalf("outcome %+v", out)
	}
	if after := objectCount(t, g); after != before {
		t.Fatalf("objects written while capped: %s -> %s", before, after)
	}
	// Unchanged and still over the cap: capped again, nothing hashed.
	if out := snap(t, s, r, st); out.Result != "capped" || st.ChangeHash == "" {
		t.Fatalf("second %+v %+v", out, st)
	}
	// Raising the cap lets the same change through without any edit.
	s.Cfg.SizeCap = config.Size{Bytes: 100 << 20}
	if out := snap(t, s, r, st); out.Result != "snapshot" || st.Capped {
		t.Fatalf("after raise %+v", out)
	}
}

func TestOnlyUnsavableChangesIsClean(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, ".env"), "TOKEN=x\n")
	write(t, filepath.Join(r.WorkTree, "big.bin"), strings.Repeat("x", 21<<20))
	out := snap(t, testSnapshotter(t), r, &RepoState{})
	if out.Result != "clean" || !slices.Equal(out.Skipped, []string{"big.bin"}) {
		t.Fatalf("outcome %+v", out)
	}
	if refs := refList(t, g); len(refs) != 0 {
		t.Fatalf("refs %v", refs)
	}
}

func TestDFConflictStaleWipRef(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	g("checkout", "-q", "-b", "foo")
	write(t, filepath.Join(r.WorkTree, "a.txt"), "on foo\n")
	if out := snap(t, s, r, &RepoState{}); out.Ref != "refs/wip/main/foo" {
		t.Fatalf("%+v", out)
	}
	g("checkout", "-q", "main")
	g("branch", "-D", "foo")
	g("checkout", "-q", "-b", "foo/bar")
	heads := g("for-each-ref", "refs/heads")
	oldTip := strings.TrimSpace(g("rev-parse", "refs/wip/main/foo"))
	st := &State{}
	log := events.Log{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(t.TempDir(), "events.jsonl")}
	outs := RunAll(context.Background(), s, []Repo{r}, st, log, 50, nil)
	out := outs[0]
	if out.Result != "snapshot" || out.Ref != "refs/wip/main/foo/bar" {
		t.Fatalf("%+v", out)
	}
	if !slices.Equal(out.Dropped, []string{"refs/wip/main/foo " + oldTip}) {
		t.Fatalf("dropped %v", out.Dropped)
	}
	evs, _, _ := log.ReadFrom(0)
	found := false
	for _, e := range evs {
		if e.Data["result"] == "dropped-ref" && e.Data["ref"] == "refs/wip/main/foo" && e.Data["tip"] == oldTip {
			found = true
		}
	}
	if !found {
		t.Fatalf("no dropped-ref event: %+v", evs)
	}
	if refs := refList(t, g); !slices.Equal(refs, []string{"refs/wip/main/foo/bar"}) {
		t.Fatalf("refs %v", refs)
	}
	if g("for-each-ref", "refs/heads") != heads {
		t.Fatal("branches changed")
	}
	// And back: foo/bar is stale when foo returns.
	g("checkout", "-q", "main")
	g("branch", "-D", "foo/bar")
	g("checkout", "-q", "-b", "foo")
	write(t, filepath.Join(r.WorkTree, "a.txt"), "foo again\n")
	if out := snap(t, s, r, &RepoState{}); out.Result != "snapshot" || out.Ref != "refs/wip/main/foo" {
		t.Fatalf("%+v", out)
	}
}

func TestRunAllStopsOnCancel(t *testing.T) {
	isolate(t)
	r1, _ := newRepo(t, repoOpts{})
	write(t, filepath.Join(r1.WorkTree, "a.txt"), "x\n")
	r2, _ := newRepo(t, repoOpts{})
	write(t, filepath.Join(r2.WorkTree, "a.txt"), "y\n")
	st := &State{}
	log := events.Log{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(t.TempDir(), "events.jsonl")}
	saves := 0
	ctx, cancel := context.WithCancel(context.Background())
	s := testSnapshotter(t)
	// Cancel right after the first repository is saved.
	outs := RunAll(ctx, s, []Repo{r1, r2}, st, log, 50, func() error { saves++; cancel(); return nil })
	if len(outs) != 2 || outs[0].Result != "snapshot" || outs[1].Result != "not attempted" {
		t.Fatalf("outcomes %+v", outs)
	}
	if saves != 1 {
		t.Fatalf("saves %d", saves)
	}
	for _, rs := range st.Repos {
		if rs.Failures != 0 {
			t.Fatalf("failure counted: %+v", st.Repos)
		}
	}
	evs, _, _ := log.ReadFrom(0)
	if last := evs[len(evs)-1].Data; last["failed"] != float64(0) || last["not_attempted"] != float64(1) {
		t.Fatalf("summary %v", last)
	}
}

func TestRunDeadlineBelowUnitTimeout(t *testing.T) {
	if RunDeadline <= 0 || RunDeadline >= 10*time.Minute {
		t.Fatal(RunDeadline)
	}
}

func TestLiteralPathspecEnv(t *testing.T) {
	if !slices.Contains(gitEnv, "GIT_LITERAL_PATHSPECS=1") {
		t.Fatal(gitEnv)
	}
}

func TestCapCountsOnlyNewContent(t *testing.T) {
	r, _ := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	s.Cfg.SizeCap = config.Size{Bytes: 2 << 20}
	write(t, filepath.Join(r.WorkTree, "big.bin"), strings.Repeat("b", 1536<<10))
	st := &RepoState{}
	if out := snap(t, s, r, st); out.Result != "snapshot" {
		t.Fatalf("first %+v", out)
	}
	for i, line := range []string{"edit one\n", "edit two\n", "edit three\n"} {
		write(t, filepath.Join(r.WorkTree, "a.txt"), line)
		if out := snap(t, s, r, st); out.Result != "snapshot" {
			t.Fatalf("edit %d: %+v ledger %+v", i, out, st.Ledger)
		}
	}
	var total int64
	for _, e := range st.Ledger {
		total += e.Bytes
	}
	if total >= 2<<20 {
		t.Fatalf("ledger counts big.bin again: %d", total)
	}
}
