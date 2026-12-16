package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// Every launch of a conversation in a project with dirs passes each
// existing dir to the tool through the adapter's add_dir.
func TestAgentsLaunchPassesProjectDirs(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	ap := filepath.Join(dir, "config/cairn/tools/fake.toml")
	b, err := os.ReadFile(ap)
	if err != nil {
		t.Fatal(err)
	}
	b = []byte(strings.Replace(string(b), `"{name}"]`, `"{name}", "{profile_args...}"]`, 1))
	if err := os.WriteFile(ap, append([]byte(`add_dir = ["--add-dir", "{dir}"]`+"\n"), b...), 0o644); err != nil {
		t.Fatal(err)
	}
	front := filepath.Join(t.TempDir(), "front end")
	if err := os.Mkdir(front, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	pf := filepath.Join(dir, "config/cairn/projects/demo.toml")
	pb, err := os.ReadFile(pf)
	if err != nil {
		t.Fatal(err)
	}
	pt := strings.Replace(string(pb), "root = ", `dirs = ["`+front+`", "`+gone+`"]`+"\nroot = ", 1)
	if err := os.WriteFile(pf, []byte(pt), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "d1")
	c := onlyConv(t, dir)

	var mu sync.Mutex
	var argv []string
	old := runTool
	t.Cleanup(func() { runTool = old })
	runTool = func(_ context.Context, a, _ []string, _ string) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		argv = a
		return 0, nil
	}
	out, _ := runHost(t, "x", "agent", "pane", c.ID, "--now")
	mu.Lock()
	defer mu.Unlock()
	got := strings.Join(argv, "\x00")
	if !strings.Contains(got, "--add-dir\x00"+front) || strings.Contains(got, gone) {
		t.Fatalf("argv %q\n%s", argv, out)
	}
	if !strings.Contains(out, gone) {
		t.Fatalf("a missing dir is not mentioned:\n%s", out)
	}
}

// A directory inside a project dir belongs to the project; the most
// specific path wins across projects (roots and dirs alike).
func TestProjectOfDirUsesDirs(t *testing.T) {
	ws := &wsState{Projects: []workspace.Project{
		{ID: "api", Root: "/w/api", Dirs: []string{"/w/front"}},
		{ID: "tools", Root: "/w/tools", Dirs: []string{"/w/api/tools"}},
		// "a" sorts first and lists zed's root as a dir: the root wins.
		{ID: "a", Root: "/w/a", Dirs: []string{"/w/zed"}},
		{ID: "zed", Root: "/w/zed"},
	}}
	for dir, want := range map[string]string{"/w/zed/x": "zed", "/w/front/src": "api", "/w/api/x": "api", "/w/api/tools/y": "tools", "/w/frontx": ""} {
		p, ok := projectOfDir(ws, dir)
		if (want != "") != ok || p.ID != want {
			t.Errorf("%s: %q %v, want %q", dir, p.ID, ok, want)
		}
	}
}

func TestProjectWhichInDir(t *testing.T) {
	dir, repo, _ := taskTestEnv(t)
	front := filepath.Join(dir, "src", "front")
	if err := os.MkdirAll(front, 0o755); err != nil {
		t.Fatal(err)
	}
	pf := filepath.Join(dir, "config/cairn/projects/api.toml")
	b, err := os.ReadFile(pf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pf, []byte(strings.Replace(string(b), "root = ", "dirs = [\"../front\"]\nroot = ", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = repo
	w := which(t, filepath.Join(front, "a.ts"))
	if w.Project != "api" || w.Root != front || w.Rel != "a.ts" {
		t.Fatalf("which: %+v", w)
	}
	if out := mustRun(t, "", "project", "ls"); !strings.Contains(out, front) {
		t.Fatalf("project ls does not list the dir:\n%s", out)
	}
	if out := mustRun(t, "", "project", "ls", "--json"); !strings.Contains(out, `"dirs": [`) || !strings.Contains(out, front) {
		t.Fatalf("project ls --json:\n%s", out)
	}
}
