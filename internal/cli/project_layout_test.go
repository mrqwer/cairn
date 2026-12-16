package cli

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/rev"
)

const commentedProject = `# my api
id = "api"
root = "ROOT"

# the editor
[[windows]]
key = "code"
name = "code" # where I work

[[windows.panes]]
role = "editor"
run = ["nvim"]

[[windows]]
name = "run"
`

func writeCommented(t *testing.T, root string) string {
	t.Helper()
	p := projectPath(t, "api")
	writeFile(t, p, strings.ReplaceAll(commentedProject, "ROOT", root))
	return p
}

func liveWindows(fd *fakeDriver, key string) []string {
	var out []string
	for _, s := range fd.sessions {
		if s.key != key {
			continue
		}
		for _, w := range s.windows {
			out = append(out, w.key+"="+w.name)
		}
	}
	return out
}

func TestWindowAddKeepsCommentsAndCreatesLive(t *testing.T) {
	dir, fd := wsTestEnv(t)
	path := writeCommented(t, dir)
	mustRun(t, "", "sync")
	out := mustRun(t, "", "project", "window", "add", "api", "logs", "--cmd", "tail -f x.log", "--at", "1")
	if !strings.Contains(out, "added window logs") || !strings.Contains(out, "created it in tmux") {
		t.Fatalf("out:\n%s", out)
	}
	got := readFile(t, path)
	for _, want := range []string{"# my api", "# the editor", "# where I work", `key = "logs"`, `run = ["tail", "-f", "x.log"]`} {
		if !strings.Contains(got, want) {
			t.Fatalf("file lacks %q:\n%s", want, got)
		}
	}
	if strings.Index(got, `"logs"`) > strings.Index(got, `"code"`) {
		t.Fatalf("logs not first:\n%s", got)
	}
	if w := liveWindows(fd, "api"); !slices.Equal(w, []string{"api/logs=logs", "api/code=code", "api/run=run"}) {
		t.Fatalf("live %v", w)
	}
	evs := histEvents(t)
	if e := evs[0]; e.Kind != "project.window.add" || len(e.Files) != 1 {
		t.Fatalf("event %+v", e)
	}
	if _, err := runHost(t, "", "project", "window", "add", "api", "Logs"); err == nil {
		t.Fatal("duplicate key accepted")
	}
	mustRun(t, "", "project", "window", "add", "api", "sh", "--cmd", "make test && echo ok")
	if got := readFile(t, path); !strings.Contains(got, `run = ["sh", "-c", "make test && echo ok"]`) {
		t.Fatalf("sh -c:\n%s", got)
	}
}

func TestWindowRmClosesOnlyIdleLiveWindow(t *testing.T) {
	dir, fd := wsTestEnv(t)
	path := writeCommented(t, dir)
	mustRun(t, "", "sync")
	fd.idle = false
	out := mustRun(t, "", "project", "window", "rm", "api", "run")
	if !strings.Contains(out, "left open") || strings.Contains(readFile(t, path), `name = "run"`) {
		t.Fatalf("busy rm:\n%s\n%s", out, readFile(t, path))
	}
	if !strings.Contains(readFile(t, path), "# where I work") {
		t.Fatal("comment lost")
	}
	if _, err := runHost(t, "", "project", "window", "rm", "api", "code"); err == nil || !strings.Contains(err.Error(), "only window") {
		t.Fatalf("last window: %v", err)
	}
	mustRun(t, "", "project", "window", "add", "api", "extra")
	fd.idle = true
	out = mustRun(t, "", "project", "window", "rm", "api", "extra")
	if !strings.Contains(out, "closed its tmux window") {
		t.Fatalf("idle rm:\n%s", out)
	}
	for _, w := range liveWindows(fd, "api") {
		if strings.HasPrefix(w, "api/extra") {
			t.Fatalf("live %v", liveWindows(fd, "api"))
		}
	}
	mustRun(t, "", "undo")
	if !strings.Contains(readFile(t, path), `"extra"`) {
		t.Fatal("undo did not bring the window back")
	}
}

func TestWindowRenameWritesImpliedKeyAndRenamesLive(t *testing.T) {
	dir, fd := wsTestEnv(t)
	path := writeCommented(t, dir)
	mustRun(t, "", "sync")
	mustRun(t, "", "project", "window", "rename", "api", "run", "server")
	got := readFile(t, path)
	if !strings.Contains(got, "[[windows]]\nkey = \"run\"\nname = \"server\"") || !strings.Contains(got, "# where I work") {
		t.Fatalf("file:\n%s", got)
	}
	if w := liveWindows(fd, "api"); !slices.Contains(w, "api/run=server") {
		t.Fatalf("live %v", w)
	}
	// A trailing comment on the name line stays.
	mustRun(t, "", "project", "window", "rename", "api", "code", "editor")
	if got := readFile(t, path); !strings.Contains(got, `name = "editor" # where I work`) {
		t.Fatalf("file:\n%s", got)
	}
	// By name too, and the plan shows no drift afterwards.
	mustRun(t, "", "project", "window", "rename", "api", "server", "srv")
	if out := mustRun(t, "", "sync", "--plan"); strings.Contains(out, "renamed") {
		t.Fatalf("plan:\n%s", out)
	}
}

func TestWindowMvReordersFileAndLive(t *testing.T) {
	dir, fd := wsTestEnv(t)
	path := writeCommented(t, dir)
	mustRun(t, "", "sync")
	mustRun(t, "", "project", "window", "mv", "api", "run", "--at", "1")
	got := readFile(t, path)
	if strings.Index(got, `name = "run"`) > strings.Index(got, `key = "code"`) || !strings.HasPrefix(got, "# my api\n") ||
		!strings.Contains(got, "# the editor\n[[windows]]\nkey = \"code\"") {
		t.Fatalf("file:\n%s", got)
	}
	if w := liveWindows(fd, "api"); !slices.Equal(w, []string{"api/run=run", "api/code=code"}) {
		t.Fatalf("live %v", w)
	}
	if _, err := runHost(t, "", "project", "window", "mv", "api", "run"); err == nil {
		t.Fatal("mv without --at accepted")
	}
}

func TestDirAddRm(t *testing.T) {
	dir, _ := wsTestEnv(t)
	path := writeCommented(t, dir)
	mustRun(t, "", "project", "dir", "add", "api", "~/docs")
	mustRun(t, "", "project", "dir", "add", "api", "/srv/x/")
	got := readFile(t, path)
	if !strings.Contains(got, `dirs = ["~/docs", "/srv/x"]`) || !strings.Contains(got, "# my api") {
		t.Fatalf("file:\n%s", got)
	}
	if out := mustRun(t, "", "project", "dir", "add", "api", "~/docs"); !strings.Contains(out, "already has") {
		t.Fatalf("again: %s", out)
	}
	mustRun(t, "", "project", "dir", "rm", "api", "~/docs")
	mustRun(t, "", "project", "dir", "rm", "api", "/srv/x")
	if got := readFile(t, path); strings.Contains(got, "dirs") {
		t.Fatalf("file:\n%s", got)
	}
}

// Every layout command checks --expect-rev under the apply lock: a stale
// revision writes nothing and exits 3; --json gives the new revision.
func TestLayoutExpectRevAndJSON(t *testing.T) {
	dir, _ := wsTestEnv(t)
	path := writeCommented(t, dir)
	before := readFile(t, path)
	stale := rev.Of([]byte("other"))
	for _, args := range [][]string{
		{"project", "window", "add", "api", "x"},
		{"project", "window", "rm", "api", "run"},
		{"project", "window", "rename", "api", "run", "y"},
		{"project", "window", "mv", "api", "run", "--at", "1"},
		{"project", "dir", "add", "api", "/d"},
		{"project", "dir", "rm", "api", "/d"},
		{"project", "rename", "api", "api2"},
	} {
		_, err := runHost(t, "", append(args, "--expect-rev", stale)...)
		var ce *ChangedError
		if !errors.As(err, &ce) {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if readFile(t, path) != before {
		t.Fatal("a stale command wrote")
	}
	out := mustRun(t, "", "project", "dir", "add", "api", "/d", "--json", "--expect-rev", rev.Of([]byte(before)))
	var r projectResult
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.Project != "api" || !r.Changed || r.Rev != rev.Of([]byte(readFile(t, path))) {
		t.Fatalf("json %q %+v %v", out, r, err)
	}
}

func TestProjectRenameMovesFileSessionConversationsAndUndoes(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	path := writeCommented(t, dir)
	putConvs(t, dir,
		conv.Conversation{ID: "01A", Tool: "claude", NativeID: "a", Cwd: dir, Project: "api", State: conv.StateStopped},
		conv.Conversation{ID: "01B", Tool: "claude", NativeID: "b", Cwd: dir, Project: "demo", State: conv.StateStopped},
	)
	mustRun(t, "", "sync", "api")
	out := mustRun(t, "", "project", "rename", "api", "backend")
	if !strings.Contains(out, "renamed project api to backend") || !strings.Contains(out, "moved 1 conversations") {
		t.Fatalf("out:\n%s", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("old file kept")
	}
	got := readFile(t, projectPath(t, "backend"))
	if !strings.Contains(got, `id = "backend"`) || !strings.Contains(got, "# where I work") {
		t.Fatalf("new file:\n%s", got)
	}
	s := fd.session(t, "backend")
	if s.name != "backend" || !slices.Equal(liveWindows(fd, "backend"), []string{"backend/code=code", "backend/run=run"}) {
		t.Fatalf("live %s %v", s.name, liveWindows(fd, "backend"))
	}
	for _, w := range s.windows {
		for _, p := range w.panes {
			if !strings.HasPrefix(p.key, "backend/") {
				t.Fatalf("pane marker %s", p.key)
			}
		}
	}
	projects := func() map[string]string {
		m := map[string]string{}
		l, _ := testStore(dir).List(conv.Filter{Archived: true})
		for _, c := range l {
			m[c.ID] = c.Project
		}
		return m
	}
	if p := projects(); p["01A"] != "backend" || p["01B"] != "demo" {
		t.Fatalf("conversations %v", p)
	}
	evs := histEvents(t)
	if e := evs[0]; e.Kind != kindProjectRename || len(e.Files) != 3 {
		t.Fatalf("one event: %+v", e)
	}
	if out := mustRun(t, "", "sync", "--plan", "backend"); strings.Contains(out, "create") || strings.Contains(out, "renamed") {
		t.Fatalf("plan after rename:\n%s", out)
	}
	if _, err := runHost(t, "", "project", "rename", "backend", "demo"); err == nil {
		t.Fatal("rename onto an existing project accepted")
	}

	mustRun(t, "", "undo")
	if readFile(t, path) == "" || projects()["01A"] != "api" {
		t.Fatalf("undo: %v", projects())
	}
	if s := fd.session(t, "api"); s.name != "api" {
		t.Fatalf("session after undo %s", s.name)
	}
}

func TestProjectRenameKeepsExplicitSession(t *testing.T) {
	dir, fd := wsTestEnv(t)
	writeFile(t, projectPath(t, "api"), "id = \"api\"\nroot = \""+dir+"\"\nsession = \"work\"\n\n[[windows]]\nname = \"main\"\n")
	mustRun(t, "", "sync")
	mustRun(t, "", "project", "rename", "api", "b")
	if got := readFile(t, projectPath(t, "b")); !strings.Contains(got, `session = "work"`) {
		t.Fatalf("file:\n%s", got)
	}
	if s := fd.session(t, "b"); s.name != "work" {
		t.Fatalf("session %s", s.name)
	}
}

func TestArchiveKill(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	putConvs(t, dir, conv.Conversation{ID: "01A", Tool: "claude", NativeID: "a", Cwd: dir, Project: "demo", State: conv.StateWorking})
	mustRun(t, "", "sync", "demo")
	if _, err := runHost(t, "", "project", "archive", "demo", "--kill"); err == nil || !strings.Contains(err.Error(), "running conversations") {
		t.Fatalf("running: %v", err)
	}
	if len(fd.sessions) != 1 || strings.Contains(readFile(t, projectPath(t, "demo")), "archived") {
		t.Fatal("refused archive changed something")
	}
	out := mustRun(t, "", "project", "archive", "demo", "--kill", "--yes")
	if !strings.Contains(out, "closed its tmux session") || len(fd.sessions) != 0 || !strings.Contains(readFile(t, projectPath(t, "demo")), "archived") {
		t.Fatalf("out:\n%s\nsessions %d", out, len(fd.sessions))
	}
}

// Undo (and redo) of a window rename renames the live window too, so no
// rename drift is left that sync could not fix.
func TestWindowRenameUndoRenamesLive(t *testing.T) {
	dir, fd := wsTestEnv(t)
	writeCommented(t, dir)
	mustRun(t, "", "sync")
	mustRun(t, "", "project", "window", "rename", "api", "run", "srv")
	out := mustRun(t, "", "undo")
	if !strings.Contains(out, "live tmux window was renamed") {
		t.Fatalf("hint:\n%s", out)
	}
	if w := liveWindows(fd, "api"); !slices.Contains(w, "api/run=run") {
		t.Fatalf("live after undo %v", w)
	}
	if plan := mustRun(t, "", "sync", "--plan"); strings.Contains(plan, "renamed") {
		t.Fatalf("plan:\n%s", plan)
	}
	evs := histEvents(t)
	mustRun(t, "", "undo", evs[0].ID) // redo
	if w := liveWindows(fd, "api"); !slices.Contains(w, "api/run=srv") {
		t.Fatalf("live after redo %v", w)
	}
}

func TestRenameKeepsTrailingComments(t *testing.T) {
	dir, _ := wsTestEnv(t)
	writeFile(t, projectPath(t, "api"), "id = \"api\" # the id\nroot = \""+dir+"\"\ndirs = [\"/a\"] # extra\n\n[[windows]]\nname = \"main\"\n")
	mustRun(t, "", "project", "rename", "api", "b")
	mustRun(t, "", "project", "dir", "add", "b", "/c")
	got := readFile(t, projectPath(t, "b"))
	if !strings.Contains(got, `id = "b" # the id`) || !strings.Contains(got, `dirs = ["/a", "/c"] # extra`) {
		t.Fatalf("file:\n%s", got)
	}
}

// Moving managed windows keeps the hand-made windows between them in
// their order and next to each other.
func TestOrderLiveWindowsMovesLittle(t *testing.T) {
	dir, fd := wsTestEnv(t)
	writeCommented(t, dir)
	mustRun(t, "", "sync")
	s := fd.session(t, "api")
	s.windows = append(s.windows, &fWindow{id: "@h1", name: "h1"}, &fWindow{id: "@h2", name: "h2"})
	mustRun(t, "", "project", "window", "add", "api", "new", "--at", "1")
	var names []string
	for _, w := range s.windows {
		names = append(names, w.name)
	}
	if !slices.Equal(names, []string{"new", "code", "run", "h1", "h2"}) {
		t.Fatalf("live order %v", names)
	}
}
