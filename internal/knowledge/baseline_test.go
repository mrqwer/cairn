package knowledge

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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
	s.Git.hook = func(args []string) error { calls = append(calls, args); return nil }
	if _, _, err := s.Baseline(context.Background(), anchors(t, "p:a", "p:b"), "", ""); err != nil {
		t.Fatal(err)
	}
	n := map[string]int{}
	for _, c := range calls {
		for _, x := range c {
			if x == "cat-file" || x == "--show-toplevel" {
				n[x]++
			}
		}
	}
	if n["--show-toplevel"] != 1 {
		t.Fatalf("toplevel lookups %d: %v", n["--show-toplevel"], calls)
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
	sub := newTestRepo(t)
	sub.write("lib.go", "package lib\n")
	sub.commit("lib")
	r := newTestRepo(t)
	r.write("a", "1")
	r.commit("c")
	r.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", sub.Dir, "vendor/lib")
	r.commit("sub")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	done, missing, err := s.Baseline(context.Background(), anchors(t, "p:vendor/lib", "p:vendor/lib/lib.go", "p:a"), "", "")
	if err != nil || len(done) != 1 || len(missing) != 2 {
		t.Fatalf("%v %v %v", done, missing, err)
	}
	if !strings.Contains(missing[0], "p:vendor/lib:") || !strings.Contains(missing[0], "submodule path, not anchored") {
		t.Fatalf("submodule reason: %q", missing[0])
	}
	if !strings.Contains(missing[1], "inside submodule vendor/lib") {
		t.Fatalf("nested reason: %q", missing[1])
	}
}

func TestBaselineGitFailureIsNotOutsideGit(t *testing.T) {
	r := newTestRepo(t)
	r.write("a", "1")
	r.commit("c")
	s := gitStore(t, Project{ID: "p", Root: r.Dir})
	s.Git.hook = func(args []string) error {
		for _, x := range args {
			if x == "--show-toplevel" {
				return errors.New("fatal: detected dubious ownership in repository")
			}
		}
		return nil
	}
	done, _, err := s.Baseline(context.Background(), anchors(t, "p:a"), "", "")
	if err == nil || !strings.Contains(err.Error(), "dubious ownership") || len(done) != 0 {
		t.Fatalf("%v %v", done, err)
	}
	// a plain non-repo is still outside git
	isolateGit(t)
	d := t.TempDir()
	f := filepath.Join(d, "f")
	_ = os.WriteFile(f, []byte("x"), 0o644)
	s2 := gitStore(t)
	done, _, err = s2.Baseline(context.Background(), anchors(t, f), "", "")
	if err != nil || len(done) != 1 || done[0].SHA256 == "" {
		t.Fatalf("%v %v", done, err)
	}
}

func TestGitStderrWarningDoesNotCorruptOutput(t *testing.T) {
	r := newTestRepo(t)
	r.write("a", "1")
	r.commit("c")
	if os.Getuid() == 0 {
		t.Skip("permission warning needs a non-root user")
	}
	// an unreadable global attributes file makes git warn on stderr and succeed
	attrs := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "git", "attributes")
	if err := os.MkdirAll(filepath.Dir(attrs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attrs, []byte("* text\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	probe := exec.Command("git", "-C", r.Dir, "check-attr", "text", "--", "a")
	var se bytes.Buffer
	probe.Stderr = &se
	if err := probe.Run(); err != nil || se.Len() == 0 {
		t.Skipf("git did not warn here (%v, %q)", err, se.String())
	}
	out, err := Git{}.Run(context.Background(), r.Dir, nil, "check-attr", "text", "--", "a")
	if err != nil || strings.TrimSpace(string(out)) != "a: text: unspecified" {
		t.Fatalf("%q %v", out, err)
	}
	// stderr of a failing call is cleaned and cut on a rune boundary
	_, err = Git{}.Run(context.Background(), r.Dir, nil, "rev-parse", "--verify", strings.Repeat("é", 400)+"^{commit}")
	if err == nil || !utf8.ValidString(err.Error()) || len(err.Error()) > 700 {
		t.Fatalf("err %v", err)
	}
}

func TestBaselineOutsideGitLargeFileRefused(t *testing.T) {
	isolateGit(t)
	f := filepath.Join(t.TempDir(), "big")
	_ = os.WriteFile(f, make([]byte, 100), 0o644)
	s := gitStore(t)
	s.Limits.MaxNoteBytes = 50
	done, missing, err := s.Baseline(context.Background(), anchors(t, f), "", "")
	if err != nil || len(done) != 0 || len(missing) != 1 || !strings.Contains(missing[0], "larger than") {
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
	marker := filepath.Join(t.TempDir(), "pager-ran")
	t.Setenv("GIT_PAGER", "touch "+marker)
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
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("pager ran")
	}
}

func mustEnv(t *testing.T, g Git, dir string) []byte {
	t.Helper()
	return []byte(strings.Join(g.env(), "\n"))
}
