package knowledge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitStore(t *testing.T, projects ...Project) Store {
	t.Helper()
	s, _ := newStore(t)
	s.Projects = projects
	return s
}

func anchors(t *testing.T, ss ...string) []Anchor {
	t.Helper()
	var out []Anchor
	for _, s := range ss {
		a, err := ParseAnchor(s)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func TestBaselineFileAndDir(t *testing.T) {
	r := newTestRepo(t)
	r.write("a/b.go", "x\n")
	head := r.commit("one")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	done, missing, err := s.Baseline(context.Background(), anchors(t, "p:a/b.go", "p:a"), "", "")
	if err != nil || len(missing) != 0 || len(done) != 2 {
		t.Fatalf("%v %v %v", done, missing, err)
	}
	if done[0].Object != r.git("rev-parse", "HEAD:a/b.go") || done[1].Object != r.git("rev-parse", "HEAD:a") {
		t.Fatalf("objects %+v", done)
	}
	if done[0].Commit != head || done[1].Commit != head {
		t.Fatalf("commit %+v", done)
	}
}

func TestBaselineOneBatchCheckPerRepo(t *testing.T) {
	r := newTestRepo(t)
	r.write("a", "1")
	r.write("b", "2")
	r.commit("c")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	var calls [][]string
	s.Git.hook = func(args []string) { calls = append(calls, args) }
	if _, _, err := s.Baseline(context.Background(), anchors(t, "p:a", "p:b"), "", ""); err != nil {
		t.Fatal(err)
	}
	n := map[string]int{}
	for _, c := range calls {
		for _, w := range []string{"cat-file", "rev-parse"} {
			for _, x := range c {
				if x == w {
					n[w]++
				}
			}
		}
	}
	if n["cat-file"] != 1 {
		t.Fatalf("cat-file calls %d: %v", n["cat-file"], calls)
	}
}

func TestBaselineMissingTargetNamed(t *testing.T) {
	r := newTestRepo(t)
	r.write("a", "1")
	r.commit("c")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	done, missing, err := s.Baseline(context.Background(), anchors(t, "p:a", "p:nope.go"), "", "")
	if err != nil || len(done) != 1 || len(missing) != 1 || !strings.Contains(missing[0], "p:nope.go") {
		t.Fatalf("%v %v %v", done, missing, err)
	}
}

func TestBaselineAtGivenCommit(t *testing.T) {
	r := newTestRepo(t)
	r.write("a", "1")
	first := r.commit("one")
	r.write("a", "2")
	r.write("late", "x")
	r.commit("two")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	done, missing, err := s.Baseline(context.Background(), anchors(t, "p:a", "p:late"), "", first)
	if err != nil || len(done) != 1 || len(missing) != 1 {
		t.Fatalf("%v %v %v", done, missing, err)
	}
	if done[0].Commit != first || done[0].Object != r.git("rev-parse", first+":a") {
		t.Fatalf("%+v", done[0])
	}
	if _, _, err := s.Baseline(context.Background(), anchors(t, "p:a"), "", "--output=/x"); err == nil {
		t.Fatal("option-like commit accepted")
	}
}

func TestBaselineRefusesSubmodule(t *testing.T) {
	r := newTestRepo(t)
	r.write("a", "1")
	sub := r.commit("c")
	r.git("update-index", "--add", "--cacheinfo", "160000,"+sub+",vendor/lib")
	r.git("commit", "-q", "-m", "sub")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	done, missing, err := s.Baseline(context.Background(), anchors(t, "p:vendor/lib"), "", "")
	if err != nil || len(done) != 0 || len(missing) != 1 || !strings.Contains(missing[0], "submodule") {
		t.Fatalf("%v %v %v", done, missing, err)
	}
}

func TestBaselineOutsideGitSHA256File(t *testing.T) {
	isolateGit(t)
	d := t.TempDir()
	p := filepath.Join(d, "f.txt")
	if err := os.WriteFile(p, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := gitStore(t)
	done, missing, err := s.Baseline(context.Background(), anchors(t, p), "", "")
	if err != nil || len(missing) != 0 || len(done) != 1 {
		t.Fatalf("%v %v %v", done, missing, err)
	}
	if done[0].SHA256 != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" || done[0].Commit != "" {
		t.Fatalf("%+v", done[0])
	}
}

func TestBaselineOutsideGitDirRefused(t *testing.T) {
	isolateGit(t)
	d := t.TempDir()
	s := gitStore(t)
	done, missing, err := s.Baseline(context.Background(), anchors(t, d), "", "")
	if err != nil || len(done) != 0 || len(missing) != 1 || !strings.Contains(missing[0], "director") {
		t.Fatalf("%v %v %v", done, missing, err)
	}
}

func TestBaselineRepoWithNoCommits(t *testing.T) {
	r := newTestRepo(t)
	r.write("a", "1")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	_, _, err := s.Baseline(context.Background(), anchors(t, "p:a"), "", "")
	if err == nil || !strings.Contains(err.Error(), r.Dir) {
		t.Fatalf("err %v", err)
	}
}

func TestResolveProjectPrefixAndNoteProject(t *testing.T) {
	r := newTestRepo(t)
	r.write("a/b", "1")
	r.commit("c")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	for _, tc := range []struct{ anchor, note string }{{"p:a/b", ""}, {"a/b", "p"}} {
		res, err := s.Resolve(context.Background(), anchors(t, tc.anchor)[0], tc.note)
		if err != nil || !res.InGit || res.Repo != r.Dir || res.RepoRel != "a/b" || res.Abs != filepath.Join(r.Dir, "a/b") {
			t.Fatalf("%s: %+v %v", tc.anchor, res, err)
		}
	}
	if _, err := s.Resolve(context.Background(), anchors(t, "zz:a")[0], ""); err == nil {
		t.Fatal("unknown project accepted")
	}
	if _, err := s.Resolve(context.Background(), anchors(t, "a")[0], ""); err == nil {
		t.Fatal("bare path without project accepted")
	}
	abs, err := s.Resolve(context.Background(), anchors(t, filepath.Join(r.Dir, "a/b"))[0], "")
	if err != nil || !abs.InGit || abs.RepoRel != "a/b" {
		t.Fatalf("%+v %v", abs, err)
	}
}

func TestGitEnvReadOnly(t *testing.T) {
	r := newTestRepo(t)
	r.write("a", "1")
	r.commit("c")
	t.Setenv("GIT_DIR", "/nonexistent")
	t.Setenv("GIT_PAGER", "touch /tmp/should-not-run")
	idx := filepath.Join(r.Dir, ".git", "index")
	before, _ := os.Stat(idx)
	time.Sleep(20 * time.Millisecond)
	g := Git{}
	out, err := g.Run(context.Background(), r.Dir, nil, "status", "--porcelain")
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	after, _ := os.Stat(idx)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("index touched")
	}
	env := string(mustEnv(t, g, r.Dir))
	if !strings.Contains(env, "GIT_OPTIONAL_LOCKS=0") || !strings.Contains(env, "GIT_TERMINAL_PROMPT=0") || strings.Contains(env, "GIT_DIR=") {
		t.Fatalf("env: %s", env)
	}
	if _, err := os.Stat("/tmp/should-not-run"); err == nil {
		t.Fatal("pager ran")
	}
}

func mustEnv(t *testing.T, g Git, dir string) []byte {
	t.Helper()
	return []byte(strings.Join(g.env(), "\n"))
}
