package wip

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/config"
)

func testGit() Git { return Git{} }

func TestListNewestFirstAcrossBranches(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	st := &RepoState{}
	write(t, filepath.Join(r.WorkTree, "a.txt"), "one\n")
	o1 := snap(t, s, r, st)
	g("checkout", "-q", "-b", "side")
	write(t, filepath.Join(r.WorkTree, "a.txt"), "two!\n")
	write(t, filepath.Join(r.WorkTree, "big.bin"), strings.Repeat("x", 21<<20))
	o2 := snap(t, s, r, st)
	g("checkout", "-q", "main")
	write(t, filepath.Join(r.WorkTree, "a.txt"), "three\n")
	o3 := snap(t, s, r, st)
	snaps, err := List(context.Background(), testGit(), r)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, x := range snaps {
		ids = append(ids, x.Commit)
	}
	if !reflect.DeepEqual(ids, []string{o3.Commit, o2.Commit, o1.Commit}) {
		t.Fatalf("order %v want %v %v %v", ids, o3.Commit, o2.Commit, o1.Commit)
	}
	head := strings.TrimSpace(g("rev-parse", "HEAD"))
	side := snaps[1]
	if side.Ref != "refs/wip/main/side" || side.ID != o2.Commit[:12] || side.Parent != head ||
		!slices.Equal(side.Skipped, []string{"big.bin"}) || side.Files != 1 || side.TS.IsZero() {
		t.Fatalf("side %+v", side)
	}
	if snaps[0].Ref != "refs/wip/main/main" || snaps[0].Files != 1 {
		t.Fatalf("main %+v", snaps[0])
	}
}

func TestListEmptyRepo(t *testing.T) {
	r, _ := newRepo(t, repoOpts{})
	snaps, err := List(context.Background(), testGit(), r)
	if err != nil || len(snaps) != 0 {
		t.Fatalf("%v %v", snaps, err)
	}
}

func TestFindRefusesNonWipCommit(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, "a.txt"), "x\n")
	o := snap(t, testSnapshotter(t), r, &RepoState{})
	head := strings.TrimSpace(g("rev-parse", "HEAD"))
	for _, id := range []string{head, head[:12], "HEAD", "main"} {
		if _, err := Find(context.Background(), testGit(), r, id); err == nil || !strings.Contains(err.Error(), "unknown snapshot") {
			t.Fatalf("%s: %v", id, err)
		}
	}
	got, err := Find(context.Background(), testGit(), r, o.Commit[:8])
	if err != nil || got.Commit != o.Commit {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := Find(context.Background(), testGit(), r, "ab"); err == nil {
		t.Fatal("a 2-digit prefix was accepted")
	}
}

func TestFindAmbiguousPrefix(t *testing.T) {
	snaps := []Snap{{ID: "abcd11111111", Commit: "abcd111111111111"}, {ID: "abcd22222222", Commit: "abcd222222222222"}}
	_, err := match(snaps, "abcd")
	if err == nil || !strings.Contains(err.Error(), "abcd11111111") || !strings.Contains(err.Error(), "abcd22222222") {
		t.Fatalf("err %v", err)
	}
}

func TestShowStat(t *testing.T) {
	r, _ := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, "a.txt"), "changed\n")
	write(t, filepath.Join(r.WorkTree, "n.txt"), "new\n")
	snap(t, testSnapshotter(t), r, &RepoState{})
	snaps, _ := List(context.Background(), testGit(), r)
	out, err := Show(context.Background(), testGit(), r, snaps[0])
	if err != nil || !strings.Contains(out, "a.txt") || !strings.Contains(out, "create mode 100644 n.txt") {
		t.Fatalf("%q %v", out, err)
	}
	u, _ := newRepo(t, repoOpts{Unborn: true})
	write(t, filepath.Join(u.WorkTree, "x.txt"), "x\n")
	snap(t, testSnapshotter(t), u, &RepoState{})
	snaps, _ = List(context.Background(), testGit(), u)
	out, err = Show(context.Background(), testGit(), u, snaps[0])
	if err != nil || !strings.Contains(out, "x.txt") {
		t.Fatalf("unborn %q %v", out, err)
	}
}

func TestRestoreBranchDoesNotCheckout(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, "a.txt"), "wip\n")
	o := snap(t, testSnapshotter(t), r, &RepoState{})
	s, err := Find(context.Background(), testGit(), r, o.Commit[:12])
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotChecksums(t, r)
	delete(before, "refs/heads/wip/restore-"+s.ID)
	name, err := RestoreBranch(context.Background(), testGit(), r, s, "")
	if err != nil || name != "wip/restore-"+s.ID {
		t.Fatalf("%q %v", name, err)
	}
	after := snapshotChecksums(t, r)
	delete(after, "refs/heads/wip/restore-"+s.ID)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("checkout happened:\n%v\n%v", before, after)
	}
	if got := strings.TrimSpace(g("rev-parse", "refs/heads/"+name)); got != o.Commit {
		t.Fatalf("branch at %s", got)
	}
	if _, err := RestoreBranch(context.Background(), testGit(), r, s, name); err == nil {
		t.Fatal("existing branch name accepted")
	}
	if _, err := RestoreBranch(context.Background(), testGit(), r, s, "-f"); err == nil {
		t.Fatal("option-like name accepted")
	}
}

func TestRestorePathsTakesSnapshotFirstKeepsIndex(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	st := &RepoState{}
	write(t, filepath.Join(r.WorkTree, "a.txt"), "saved\n")
	o := snap(t, s, r, st)
	old, err := Find(context.Background(), testGit(), r, o.Commit)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(r.WorkTree, "a.txt"), "current work\n")
	write(t, filepath.Join(r.WorkTree, "b.txt"), "keep me\n")
	idx, _ := os.ReadFile(filepath.Join(r.GitDir, "index"))
	res, err := s.RestorePaths(context.Background(), r, old, []string{"a.txt"}, st, RestoreOpts{})
	pre := res.Pre
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(r.WorkTree, "a.txt")); string(b) != "saved\n" {
		t.Fatalf("a.txt = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(r.WorkTree, "b.txt")); string(b) != "keep me\n" {
		t.Fatalf("b.txt = %q", b)
	}
	if now, _ := os.ReadFile(filepath.Join(r.GitDir, "index")); !reflect.DeepEqual(now, idx) {
		t.Fatal("index changed")
	}
	if pre.Result != "snapshot" || g("show", pre.Commit+":a.txt") != "current work\n" {
		t.Fatalf("pre-restore snapshot %+v", pre)
	}
	if _, err := s.RestorePaths(context.Background(), r, old, nil, st, RestoreOpts{}); err == nil {
		t.Fatal("empty paths accepted")
	}
}

func TestRepoOf(t *testing.T) {
	r, _ := newRepo(t, repoOpts{})
	sub := filepath.Join(r.WorkTree, "d", "e")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := RepoOf(sub)
	if err != nil || got.WorkTree != r.WorkTree {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := RepoOf(t.TempDir()); err == nil {
		t.Fatal("no repo accepted")
	}
}

func TestRestoreRefusesUnsavedPaths(t *testing.T) {
	r, g := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, "credentials.json"), "{}\n")
	g("add", "credentials.json")
	g("commit", "-q", "-m", "creds")
	s := testSnapshotter(t)
	s.Cfg.MaxFileSize = config.Size{Bytes: 1 << 10}
	st := &RepoState{}
	write(t, filepath.Join(r.WorkTree, "notes.txt"), "old notes\n")
	write(t, filepath.Join(r.WorkTree, "a.txt"), "snap a\n")
	o := snap(t, s, r, st)
	old, err := Find(context.Background(), testGit(), r, o.Commit)
	if err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("n", 4<<10)
	write(t, filepath.Join(r.WorkTree, "notes.txt"), big)
	write(t, filepath.Join(r.WorkTree, "credentials.json"), "{\"token\": \"secret\"}\n")
	write(t, filepath.Join(r.WorkTree, "a.txt"), "current a\n")
	paths := []string{"notes.txt", "credentials.json", "a.txt"}
	before := snapshotChecksums(t, r)
	res, err := s.RestorePaths(context.Background(), r, old, paths, st, RestoreOpts{})
	if err == nil || !strings.Contains(err.Error(), "--force-unsaved") || !strings.Contains(err.Error(), "back them up first") {
		t.Fatalf("err %v", err)
	}
	if !slices.Equal(res.Unsaved, []string{"credentials.json", "notes.txt"}) {
		t.Fatalf("unsaved %v", res.Unsaved)
	}
	after := snapshotChecksums(t, r)
	if before["wt/notes.txt"] != after["wt/notes.txt"] || before["wt/a.txt"] != after["wt/a.txt"] || before["wt/credentials.json"] != after["wt/credentials.json"] {
		t.Fatal("refused restore wrote the working tree")
	}

	disp := filepath.Join(t.TempDir(), "displaced")
	res, err = s.RestorePaths(context.Background(), r, old, paths, st, RestoreOpts{ForceUnsaved: true, DisplacedDir: disp})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(r.WorkTree, "notes.txt")); string(b) != "old notes\n" {
		t.Fatalf("notes %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(res.Displaced, "notes.txt")); string(b) != big {
		t.Fatal("notes.txt not displaced")
	}
	if b, _ := os.ReadFile(filepath.Join(res.Displaced, "credentials.json")); !strings.Contains(string(b), "secret") {
		t.Fatal("credentials.json not displaced")
	}
	if _, err := os.Stat(filepath.Join(res.Displaced, "a.txt")); err == nil {
		t.Fatal("a saved file was displaced too")
	}
	if !strings.HasPrefix(res.Displaced, disp+string(filepath.Separator)) {
		t.Fatalf("displaced %s", res.Displaced)
	}
	for _, d := range []string{disp, res.Displaced} {
		if fi, err := os.Stat(d); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s mode %v %v", d, fi, err)
		}
	}
}

func TestAffectedListsOverwrittenUntracked(t *testing.T) {
	r, _ := newRepo(t, repoOpts{})
	write(t, filepath.Join(r.WorkTree, "n.txt"), "snap\n")
	o := snap(t, testSnapshotter(t), r, &RepoState{})
	s, _ := Find(context.Background(), testGit(), r, o.Commit)
	got, err := Affected(context.Background(), testGit(), r, s, []string{"n.txt", "a.txt", "missing.txt"})
	if err != nil || !slices.Equal(got, []string{"a.txt", "n.txt"}) {
		t.Fatalf("%v %v", got, err)
	}
}

func TestRestorePathsAreLiteral(t *testing.T) {
	r, _ := newRepo(t, repoOpts{})
	s := testSnapshotter(t)
	write(t, filepath.Join(r.WorkTree, "a.txt"), "snap\n")
	o := snap(t, s, r, &RepoState{})
	old, _ := Find(context.Background(), testGit(), r, o.Commit)
	write(t, filepath.Join(r.WorkTree, "a.txt"), "now\n")
	if _, err := s.RestorePaths(context.Background(), r, old, []string{"*.txt"}, &RepoState{}, RestoreOpts{}); err == nil {
		t.Fatal("glob path matched")
	}
	if b, _ := os.ReadFile(filepath.Join(r.WorkTree, "a.txt")); string(b) != "now\n" {
		t.Fatalf("a.txt %q", b)
	}
}
