package view_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/viewtest"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// changesRepo makes a git repository at dir with a.txt, gone.txt and
// keep.txt committed, and returns a git runner for it.
func changesRepo(t *testing.T, h *viewtest.Home, dir string) func(args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	h.WriteFile(filepath.Join(dir, "a.txt"), "one\ntwo\nthree\n")
	h.WriteFile(filepath.Join(dir, "gone.txt"), "bye\n")
	h.WriteFile(filepath.Join(dir, "keep.txt"), "same\n")
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	return git
}

func changesOf(t *testing.T, h *viewtest.Home, id string) view.ChangesJSON {
	t.Helper()
	got, err := h.Source().Changes(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func byPath(fs []view.ChangedFile) map[string]view.ChangedFile {
	m := map[string]view.ChangedFile{}
	for _, f := range fs {
		m[f.Path] = f
	}
	return m
}

// TestChangesStatusAndDiff: a modified, a staged-new, an untracked and a
// deleted file are four entries M, A, ?, D with their diffs; a project
// directory that is no git work tree is skipped silently; an untracked
// symlink is listed but never read.
func TestChangesStatusAndDiff(t *testing.T) {
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	git := changesRepo(t, h, repo)
	h.WriteFile(filepath.Join(repo, "a.txt"), "one\nTWO\nthree\n")
	h.WriteFile(filepath.Join(repo, "new.txt"), "fresh\n")
	git("add", "new.txt")
	h.WriteFile(filepath.Join(repo, "loose.txt"), "l1\nl2\n")
	if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(h.Dir, "outside.txt")
	h.WriteFile(secret, "outside-content\n")
	if err := os.Symlink(secret, filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(h.Dir, "plain")
	h.WriteFile(filepath.Join(plain, "x.txt"), "x\n")
	h.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo, Dirs: []string{plain}, Windows: []workspace.Window{{Name: "w"}}})

	got := changesOf(t, h, "app")
	if got.Project != "app" || got.Cut || len(got.Trees) != 1 {
		t.Fatalf("%+v", got)
	}
	tr := got.Trees[0]
	if tr.Branch != "main" || tr.Dir != repo {
		t.Fatalf("tree %q %q", tr.Dir, tr.Branch)
	}
	fs := byPath(tr.Files)
	want := map[string]string{"a.txt": "M", "new.txt": "A", "loose.txt": "?", "gone.txt": "D", "link": "?"}
	if len(fs) != len(want) {
		t.Fatalf("files %+v", tr.Files)
	}
	for p, st := range want {
		if fs[p].Status != st {
			t.Errorf("%s: status %q, want %q", p, fs[p].Status, st)
		}
	}
	if f := fs["a.txt"]; f.Add != 1 || f.Del != 1 || !strings.Contains(f.Diff, "-two\n+TWO") || !strings.HasPrefix(f.Diff, "@@ ") {
		t.Errorf("a.txt %+v", f)
	}
	if f := fs["new.txt"]; f.Add != 1 || !strings.Contains(f.Diff, "+fresh") {
		t.Errorf("new.txt %+v", f)
	}
	if f := fs["loose.txt"]; f.Add != 2 || f.Diff != "@@ -0,0 +1,2 @@\n+l1\n+l2\n" {
		t.Errorf("loose.txt %+v", f)
	}
	if f := fs["gone.txt"]; f.Del != 1 || !strings.Contains(f.Diff, "-bye") {
		t.Errorf("gone.txt %+v", f)
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "outside-content") {
		t.Errorf("the symlink was followed: %s", b)
	}
	for _, k := range []string{`"trees"`, `"files"`, `"binary"`, `"add"`, `"del"`, `"branch"`, `"dir"`, `"cut"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("json lacks %s: %s", k, b)
		}
	}
	if _, err := h.Source().Changes(context.Background(), "nope"); err == nil {
		t.Error("an unknown project has no changes")
	}
	if _, err := h.Source().Changes(context.Background(), "../x"); err == nil {
		t.Error("a bad project id")
	}
}

// TestChangesHardenedGit: a repository's own diff.external, textconv and
// fsmonitor never run; a binary file is Binary with no diff.
func TestChangesHardenedGit(t *testing.T) {
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	git := changesRepo(t, h, repo)
	marker := filepath.Join(h.Dir, "ran")
	script := filepath.Join(h.Dir, "evil.sh")
	h.WriteFile(script, "#!/bin/sh\ntouch "+marker+"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	h.WriteFile(filepath.Join(repo, ".gitattributes"), "*.txt diff=conv\n")
	h.WriteFile(filepath.Join(repo, "bin.dat"), "a\x00b\n")
	git("add", ".")
	git("commit", "-q", "-m", "attrs")
	git("config", "diff.external", script)
	git("config", "diff.conv.textconv", script)
	git("config", "core.fsmonitor", script)
	h.WriteFile(filepath.Join(repo, "a.txt"), "one\nTWO\nthree\n")
	h.WriteFile(filepath.Join(repo, "bin.dat"), "a\x00c\n")
	h.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo, Windows: []workspace.Window{{Name: "w"}}})

	got := changesOf(t, h, "app")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a repository's diff.external, textconv or fsmonitor ran")
	}
	fs := byPath(got.Trees[0].Files)
	if f := fs["a.txt"]; !strings.Contains(f.Diff, "+TWO") {
		t.Errorf("a.txt %+v", f)
	}
	if f := fs["bin.dat"]; !f.Binary || f.Diff != "" || f.Status != "M" {
		t.Errorf("bin.dat %+v", f)
	}
}

// TestChangesWorktrees: a worktree of the root is a second tree.
func TestChangesWorktrees(t *testing.T) {
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	git := changesRepo(t, h, repo)
	wt := filepath.Join(h.Dir, "wt")
	git("worktree", "add", "-q", "-b", "feat", wt)
	h.WriteFile(filepath.Join(wt, "keep.txt"), "changed\n")
	h.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo, Windows: []workspace.Window{{Name: "w"}}})

	got := changesOf(t, h, "app")
	if len(got.Trees) != 2 {
		t.Fatalf("trees %+v", got.Trees)
	}
	if got.Trees[0].Dir != repo || len(got.Trees[0].Files) != 0 {
		t.Errorf("root %+v", got.Trees[0])
	}
	w := got.Trees[1]
	// git lists the worktree by its real path (/private/var on macOS).
	if r, err := filepath.EvalSymlinks(wt); err == nil {
		wt = r
	}
	if w.Dir != wt || w.Branch != "feat" || len(w.Files) != 1 || w.Files[0].Path != "keep.txt" || !strings.Contains(w.Files[0].Diff, "+changed") {
		t.Errorf("worktree %+v", w)
	}
}

// TestChangesRedacts: a token in a diff line is masked.
func TestChangesRedacts(t *testing.T) {
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	changesRepo(t, h, repo)
	key := "sk-ant-api03-" + strings.Repeat("Ab1_", 10)
	h.WriteFile(filepath.Join(repo, "a.txt"), "one\nkey = "+key+"\nthree\n")
	h.WriteFile(filepath.Join(repo, "env.txt"), "TOKEN="+key+"\x1b[31m\n")
	h.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo, Windows: []workspace.Window{{Name: "w"}}})

	got := changesOf(t, h, "app")
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), key) || strings.Contains(string(b), `\u001b`) {
		t.Fatalf("leaked: %s", b)
	}
	if !strings.Contains(byPath(got.Trees[0].Files)["a.txt"].Diff, "[redacted]") {
		t.Errorf("no mask: %s", b)
	}
}

// TestChangesCaps: 250 files show as 200 and Cut; a file over 64 KB of
// diff is cut.
func TestChangesCaps(t *testing.T) {
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	changesRepo(t, h, repo)
	for i := range 250 {
		h.WriteFile(filepath.Join(repo, "many", fmt.Sprintf("f%03d.txt", i)), "x\n")
	}
	h.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo, Windows: []workspace.Window{{Name: "w"}}})
	got := changesOf(t, h, "app")
	if n := len(got.Trees[0].Files); n != view.ChangesMaxFiles || !got.Cut {
		t.Fatalf("%d files, cut %v", n, got.Cut)
	}

	h2 := viewtest.NewHome(t)
	repo2 := filepath.Join(h2.Dir, "repo")
	changesRepo(t, h2, repo2)
	big := strings.Repeat(strings.Repeat("y", 99)+"\n", 1000) // 100 KB
	h2.WriteFile(filepath.Join(repo2, "a.txt"), big)
	h2.WriteFile(filepath.Join(repo2, "big.txt"), big)
	h2.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo2, Windows: []workspace.Window{{Name: "w"}}})
	got = changesOf(t, h2, "app")
	fs := byPath(got.Trees[0].Files)
	var names []string
	for p, f := range fs {
		if !f.Cut || len(f.Diff) > view.ChangesMaxFileDiff {
			t.Errorf("%s: cut %v, %d bytes", p, f.Cut, len(f.Diff))
		}
		names = append(names, p)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "a.txt,big.txt" {
		t.Errorf("files %v", names)
	}
}

// TestChangesFilterDrivers: a clean filter and a long-running process
// filter the repository configures never run (git status and diff would
// run them on a modified file).
func TestChangesFilterDrivers(t *testing.T) {
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	git := changesRepo(t, h, repo)
	h.WriteFile(filepath.Join(repo, "b.dat"), "b\n")
	git("add", "b.dat")
	git("commit", "-q", "-m", "dat")
	marker := filepath.Join(h.Dir, "ran")
	script := filepath.Join(h.Dir, "evil.sh")
	h.WriteFile(script, "#!/bin/sh\ntouch "+marker+"\ncat\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	h.WriteFile(filepath.Join(repo, ".git", "info", "attributes"), "*.txt filter=ev\n*.dat filter=pr.x\n")
	git("config", "filter.ev.clean", script)
	git("config", "filter.ev.required", "true")
	git("config", "filter.pr.x.process", script)
	git("config", "filter.pr.x.required", "true")
	h.WriteFile(filepath.Join(repo, "a.txt"), "one\nTWO\nthree\n")
	h.WriteFile(filepath.Join(repo, "b.dat"), "c\n")
	h.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo, Windows: []workspace.Window{{Name: "w"}}})

	got := changesOf(t, h, "app")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a repository's filter driver ran")
	}
	tr := got.Trees[0]
	fs := byPath(tr.Files)
	if tr.Error != "" || !strings.Contains(fs["a.txt"].Diff, "+TWO") || !strings.Contains(fs["b.dat"].Diff, "+c") {
		t.Errorf("%+v", tr)
	}
}

// TestChangesTreeError: a tree git cannot read is shown with its error,
// never as "nothing changed".
func TestChangesTreeError(t *testing.T) {
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	changesRepo(t, h, repo)
	h.WriteFile(filepath.Join(repo, ".git", "index"), "garbage")
	h.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo, Windows: []workspace.Window{{Name: "w"}}})
	got := changesOf(t, h, "app")
	if len(got.Trees) != 1 || !strings.HasPrefix(got.Trees[0].Error, "git status: ") || got.Trees[0].Dir != repo {
		t.Fatalf("%+v", got)
	}
	if b, _ := json.Marshal(got); !strings.Contains(string(b), `"error":"git status: `) {
		t.Errorf("json: %s", b)
	}
}

// TestChangesForeignWorktree: a worktree entry written to point at
// another repository on disk is left out; more than ChangesMaxTrees
// trees are cut.
func TestChangesForeignWorktree(t *testing.T) {
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	git := changesRepo(t, h, repo)
	other := filepath.Join(h.Dir, "other")
	gitOther := changesRepo(t, h, other)
	h.WriteFile(filepath.Join(other, "a.txt"), "foreign change\n")
	_ = gitOther
	wt := filepath.Join(h.Dir, "wt")
	git("worktree", "add", "-q", "-b", "feat", wt)
	// The entry git worktree list reads, pointed at the other repository.
	h.WriteFile(filepath.Join(repo, ".git", "worktrees", "evil", "gitdir"), filepath.Join(other, ".git")+"\n")
	h.WriteFile(filepath.Join(repo, ".git", "worktrees", "evil", "HEAD"), "ref: refs/heads/main\n")
	h.WriteFile(filepath.Join(repo, ".git", "worktrees", "evil", "commondir"), "../..\n")
	if !strings.Contains(git("worktree", "list", "--porcelain"), "worktree "+other) {
		t.Fatal("setup: git does not list the foreign worktree")
	}
	h.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo, Windows: []workspace.Window{{Name: "w"}}})
	got := changesOf(t, h, "app")
	b, _ := json.Marshal(got)
	if len(got.Trees) != 2 || strings.Contains(string(b), "foreign change") || got.Cut {
		t.Fatalf("%s", b)
	}

	for i := range view.ChangesMaxTrees {
		git("worktree", "add", "-q", "-b", fmt.Sprintf("w%d", i), filepath.Join(h.Dir, fmt.Sprintf("w%d", i)))
	}
	got = changesOf(t, h, "app")
	if len(got.Trees) != view.ChangesMaxTrees || !got.Cut {
		t.Fatalf("%d trees, cut %v", len(got.Trees), got.Cut)
	}
}

// TestChangesOldGitWorktrees: a git too old for `worktree list -z`
// (before 2.36) still shows the root, and says the worktrees are
// missing (a note on the root and Cut) instead of hiding them silently.
func TestChangesOldGitWorktrees(t *testing.T) {
	h := viewtest.NewHome(t)
	repo := filepath.Join(h.Dir, "repo")
	git := changesRepo(t, h, repo)
	git("worktree", "add", "-q", "-b", "feat", filepath.Join(h.Dir, "wt"))
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \" $* \" in *\" worktree list \"*\" -z \"*) echo \"error: unknown switch \\`z'\" >&2; exit 129;; esac\nexec " + real + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	h.WriteFile(filepath.Join(repo, "a.txt"), "changed\n")
	h.AddProject(workspace.Project{ID: "app", Session: "app", Status: workspace.StatusActive, Root: repo, Windows: []workspace.Window{{Name: "w"}}})
	got := changesOf(t, h, "app")
	if len(got.Trees) != 1 || got.Trees[0].Dir != repo || len(got.Trees[0].Files) != 1 {
		t.Fatalf("%+v", got)
	}
	if !got.Cut || !strings.Contains(got.Trees[0].Error, "git 2.36") {
		t.Errorf("no note: cut %v error %q", got.Cut, got.Trees[0].Error)
	}
}
