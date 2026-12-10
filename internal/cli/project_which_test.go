package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type whichOut struct {
	Path    string `json:"path"`
	Project string `json:"project"`
	Root    string `json:"root"`
	Rel     string `json:"rel"`
	Branch  string `json:"branch"`
	Task    *struct {
		ID     string `json:"id"`
		Slug   string `json:"slug"`
		Title  string `json:"title"`
		Status string `json:"status"`
		Branch string `json:"branch"`
	} `json:"task"`
}

func which(t *testing.T, path string) whichOut {
	t.Helper()
	var w whichOut
	out := mustRun(t, "", "project", "which", path, "--json")
	if err := json.Unmarshal([]byte(out), &w); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	return w
}

func TestProjectWhichRootAndOutside(t *testing.T) {
	_, repo, _ := taskTestEnv(t)
	w := which(t, filepath.Join(repo, "README"))
	if w.Project != "api" || w.Root != repo || w.Rel != "README" || w.Branch != "main" || w.Task != nil ||
		w.Path != filepath.Join(repo, "README") {
		t.Fatalf("which: %+v", w)
	}
	w = which(t, "/")
	if w.Project != "" || w.Root != "" || w.Rel != "" || w.Branch != "" || w.Task != nil || w.Path != "/" {
		t.Fatalf("outside: %+v", w)
	}
	if out := mustRun(t, "", "project", "which", "/"); !strings.Contains(out, "no project contains /") {
		t.Fatalf("text: %s", out)
	}
	if out := mustRun(t, "", "project", "which", filepath.Join(repo, "README")); strings.TrimSpace(out) != "api · main" {
		t.Fatalf("text: %q", out)
	}
}

func TestProjectWhichWorktreeTask(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	mustRun(t, "", "task", "new", "Fix login", "--project", "api", "--tool", "fake", "--worktree")
	wt := filepath.Join(dir, "state/cairn/worktrees/api/fix-login")
	w := which(t, filepath.Join(wt, "README"))
	if w.Project != "api" || w.Root != wt || w.Rel != "README" || w.Branch != "task/fix-login" || w.Task == nil ||
		w.Task.Slug != "fix-login" || w.Task.Title != "Fix login" || w.Task.Status != "open" || w.Task.Branch != "task/fix-login" || w.Task.ID == "" {
		t.Fatalf("which: %+v %+v", w, w.Task)
	}
	if out := mustRun(t, "", "project", "which", wt); strings.TrimSpace(out) != "api · fix-login · task/fix-login" {
		t.Fatalf("text: %q", out)
	}
}

func TestProjectWhichHereTask(t *testing.T) {
	_, repo, _ := taskTestEnv(t)
	mustRun(t, "", "task", "new", "Quick fix", "--project", "api", "--tool", "fake", "--here")
	w := which(t, repo)
	if w.Root != repo || w.Rel != "." || w.Branch != "task/quick-fix" || w.Task == nil || w.Task.Slug != "quick-fix" {
		t.Fatalf("which: %+v", w)
	}
	git(t, repo, "switch", "-q", "main")
	if w := which(t, repo); w.Task != nil || w.Branch != "main" {
		t.Fatalf("after switch: %+v", w)
	}
}

func TestProjectWhichResolvesSymlink(t *testing.T) {
	dir, repo, _ := taskTestEnv(t)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	w := which(t, filepath.Join(link, "README"))
	if w.Project != "api" || w.Rel != "README" || w.Path != filepath.Join(repo, "README") {
		t.Fatalf("which: %+v", w)
	}
}

func TestProjectWhichMissingFileAndDefaultCwd(t *testing.T) {
	_, repo, _ := taskTestEnv(t)
	w := which(t, filepath.Join(repo, "new", "dir", "x.go"))
	if w.Project != "api" || w.Rel != "new/dir/x.go" {
		t.Fatalf("which: %+v", w)
	}
	wd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	var cw whichOut
	if err := json.Unmarshal([]byte(mustRun(t, "", "project", "which", "--json")), &cw); err != nil || cw.Project != "api" || cw.Rel != "." {
		t.Fatalf("cwd: %+v %v", cw, err)
	}
}
