package view_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/view"
)

func TestImplicitRoot(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	mk := func(p string) {
		if err := os.MkdirAll(filepath.Join(dir, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mk("home/.git") // a dotfiles repository at home
	mk("home/src/api/.git")
	mk("home/src/api/cmd/x")
	mk("home/src/wt")
	if err := os.WriteFile(filepath.Join(home, "src/wt/.git"), []byte("gitdir: /x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mk("home/scratch/a")
	r := fsx.Root{Dir: "/"}
	for cwd, want := range map[string]string{
		home + "/src/api/cmd/x": home + "/src/api",
		home + "/src/api":       home + "/src/api",
		home + "/src/wt":        home + "/src/wt", // a worktree's .git file
		home + "/scratch/a":     home + "/scratch/a",
		home:                    home,
		home + "/gone/dir":      home + "/gone/dir", // no longer there: itself
		"":                      "",
		"relative":              "",
	} {
		if got := view.ImplicitRoot(r, home, cwd); got != want {
			t.Errorf("ImplicitRoot(%q) = %q, want %q", cwd, got, want)
		}
	}
}

// TestHomeImplicitProjects: conversations of no declared project are
// grouped by their repository, named by the shortest unique tail, never
// a declared id, newest first; those without a cwd stay unassigned.
func TestHomeImplicitProjects(t *testing.T) {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	f := homeFake()
	f.WS.WS.Dirs.Home = "/home/u"
	f.TasksData.Convs = append(f.TasksData.Convs,
		conv.Conversation{ID: "01A1", Name: "a1", Tool: "claude", Cwd: "/home/u/work/api/x", LastActivityAt: at.Add(-2 * time.Hour)},
		conv.Conversation{ID: "01A2", Name: "a2", Tool: "claude", Cwd: "/home/u/work/api", LastActivityAt: at.Add(-5 * time.Hour)},
		conv.Conversation{ID: "01B", Name: "b", Tool: "codex", Cwd: "/home/u/play/api", LastActivityAt: at.Add(-time.Hour)},
		conv.Conversation{ID: "01T", Name: "t", Tool: "codex", Cwd: "/home/u/tools", LastActivityAt: at.Add(-30 * time.Hour)},
		conv.Conversation{ID: "01H", Name: "h", Tool: "codex", Cwd: "/home/u", LastActivityAt: at.Add(-40 * time.Hour)},
		conv.Conversation{ID: "01OFF", Name: "off", Tool: "codex", Project: "off", Cwd: "/src/off", LastActivityAt: at.Add(-50 * time.Hour)},
		conv.Conversation{ID: "01N", Name: "n", Tool: "codex"},
	)
	f.TasksData.Roots = map[string]string{"01A1": "/home/u/work/api", "01A2": "/home/u/work/api", "01B": "/home/u/play/api",
		"01T": "/home/u/tools", "01H": "/home/u", "01OFF": "/src/off"}
	h := view.BuildHome(&f.WS, &f.TasksData)
	type row struct {
		ID, Root string
		Convs    int
	}
	var got []row
	for _, p := range h.Implicit {
		if !p.Implicit {
			t.Errorf("%s not marked implicit", p.ID)
		}
		got = append(got, row{p.ID, p.Root, len(p.Convs)})
	}
	want := []row{{"play/api", "/home/u/play/api", 1}, {"work/api", "/home/u/work/api", 2}, {"tools", "/home/u/tools", 1},
		{"~", "/home/u", 1}, {"src/off", "/src/off", 1}} // "off" is a declared (archived) project's id
	if !reflect.DeepEqual(got, want) {
		t.Errorf("implicit = %+v, want %+v", got, want)
	}
	if len(h.Unassigned) != 1 || h.Unassigned[0].ID != "01N" {
		t.Errorf("unassigned = %+v", h.Unassigned)
	}
	if len(h.Projects) != 1 || len(h.Projects[0].Convs) != 3 {
		t.Errorf("declared = %+v", h.Projects)
	}
	// Without roots (a source that has none) everything stays unassigned.
	f.TasksData.Roots = nil
	if h := view.BuildHome(&f.WS, &f.TasksData); len(h.Implicit) != 0 || len(h.Unassigned) != 7 {
		t.Errorf("no roots: implicit %d, unassigned %d", len(h.Implicit), len(h.Unassigned))
	}
}

// TestImplicitRoots: each conversation's implicit root, by id.
func TestImplicitRoots(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "r/.git"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := view.ImplicitRoots(fsx.Root{Dir: "/"}, dir, []conv.Conversation{
		{ID: "a", Cwd: filepath.Join(dir, "r/sub")}, {ID: "b", Cwd: filepath.Join(dir, "r")}, {ID: "c"}})
	want := map[string]string{"a": filepath.Join(dir, "r"), "b": filepath.Join(dir, "r")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("roots = %v, want %v", got, want)
	}
}

func TestImportingLine(t *testing.T) {
	p := view.ImportProgress{Done: 32, Total: 214, ByTool: map[string]int{"codex": 34, "claude": 180}}
	if got, want := view.ImportingLine(p), "importing 214 conversations… (claude 180 · codex 34)"; got != want {
		t.Errorf("line %q, want %q", got, want)
	}
	if got := view.ImportingLine(view.ImportProgress{Total: 3, ByTool: map[string]int{"claude": 3}}); got != "importing 3 conversations…" {
		t.Errorf("one tool: %q", got)
	}
	strip := view.StripLine(&view.Home{Waiting: 1}, view.NowInputs{Import: &p}, time.Time{}).String()
	if want := view.ImportingLine(p) + " · ● 1 waiting"; strip != want {
		t.Errorf("strip %q, want %q", strip, want)
	}
	p.Done = p.Total
	if strip := view.StripLine(nil, view.NowInputs{Import: &p}, time.Time{}); len(strip.Parts) != 0 {
		t.Errorf("finished import still shown: %q", strip.String())
	}
}

func TestPromoteAction(t *testing.T) {
	a := view.PromoteAction("/home/u/My Repo")
	if want := []string{"project", "add", "my-repo", "--root=/home/u/My Repo", "--template=shell"}; !reflect.DeepEqual(a.Argv, want) {
		t.Errorf("argv %q, want %q", a.Argv, want)
	}
	if !view.Confirms(a) {
		t.Error("promote runs without a confirm")
	}
}
