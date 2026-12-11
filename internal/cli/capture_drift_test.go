package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/tmux"
	"github.com/mrqwer/cairn/internal/workspace"
)

// After an adoption the user opens a window and splits a pane by hand:
// plan reports them, capture proposes them, capture --write keeps them
// (file text kept, history, markers) and plan has nothing left to say.
func TestCaptureDriftOfManagedProject(t *testing.T) {
	root, fd := wsTestEnv(t)
	fd.live = liveSnapshot()
	fd.idle = true
	mustRun(t, "", "adopt", "web", "--root", root)
	path := projectPath(t, "web")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before := append([]byte("# my own comment\n"), data...)
	if err := os.WriteFile(path, before, 0o644); err != nil {
		t.Fatal(err)
	}
	web := &fd.live.Sessions[0]
	run := &web.Windows[1] // "run": one pane, split by hand
	run.Panes[0].W = 100
	run.Panes = append(run.Panes, tmux.Pane{ID: "%8", Index: 1, PID: 108, Left: 101, W: 99, H: 50, Cwd: "/home/u/web", Cmd: "zsh"})
	web.Windows = append(web.Windows, tmux.Window{ID: "@9", Name: "logs", W: 200, H: 50, Panes: []tmux.Pane{
		{ID: "%9", PID: 109, W: 200, H: 50, Cwd: "/home/u/web", Cmd: "tail"}}})

	out := mustRun(t, "", "plan", "web")
	for _, want := range []string{"report-drift", `window "logs" (@9) was made by hand`, "pane %8 in window web/run", "cairn capture web"} {
		if !strings.Contains(out, want) {
			t.Fatalf("plan lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "nothing to do") {
		t.Fatalf("plan claims nothing to do:\n%s", out)
	}

	fd.calls = nil
	out = mustRun(t, "", "capture", "web")
	for _, want := range []string{`key = "logs"`, `window logs pane 1: running "tail"`, "cairn capture web --write"} {
		if !strings.Contains(out, want) {
			t.Fatalf("capture lacks %q:\n%s", want, out)
		}
	}
	if m := fd.mutations(); len(m) != 0 {
		t.Fatalf("capture without --write touched tmux: %v", m)
	}
	if got, _ := os.ReadFile(path); string(got) != string(before) {
		t.Fatalf("capture without --write changed the file:\n%s", got)
	}

	out = mustRun(t, "", "capture", "web", "--write")
	want := []string{
		"SetOption window @9 @cairn_w web/logs",
		"SetOption pane %8 @cairn_p web/run/2",
		"SetOption pane %9 @cairn_p web/logs/1",
	}
	if m := fd.mutations(); !slices.Equal(m, want) {
		t.Fatalf("mutations\n got %q\nwant %q\n%s", m, want, out)
	}
	after, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(after), "# my own comment\n") {
		t.Fatalf("file text not kept:\n%s", after)
	}
	p, err := workspace.Decode(after)
	if err != nil || len(p.Windows) != 3 || len(p.Windows[1].Panes) != 2 || p.Windows[2].Key != "logs" {
		t.Fatalf("file %v:\n%s", err, after)
	}
	evs := histEvents(t)
	if last := evs[0]; last.Kind != "capture" || len(last.Files) != 1 || last.Files[0].Path != path {
		t.Fatalf("history: %+v", last)
	}
	if out := mustRun(t, "", "plan", "web"); !strings.Contains(out, "nothing to do") || strings.Contains(out, "report-drift") {
		t.Fatalf("plan after capture:\n%s", out)
	}
	if _, _, err := runSplit(t, "capture", "web"); err == nil || !strings.Contains(err.Error(), "nothing made by hand") {
		t.Fatalf("second capture: %v", err)
	}
	mustRun(t, "", "undo")
	if got, _ := os.ReadFile(path); string(got) != string(before) {
		t.Fatalf("undo did not restore the file:\n%s", got)
	}
}

func TestCaptureDriftRefusesFlagsOfANewProject(t *testing.T) {
	root, fd := wsTestEnv(t)
	fd.live = liveSnapshot()
	mustRun(t, "", "adopt", "web", "--root", root)
	if _, _, err := runSplit(t, "capture", "web", "--id", "x"); err == nil || !strings.Contains(err.Error(), "--id") {
		t.Fatalf("--id on a managed project: %v", err)
	}
}

// A capture whose history record fails leaves the file and the markers as
// they were: the session keeps its own markers.
func TestCaptureDriftHistoryFailureUndoesEverything(t *testing.T) {
	root, fd := wsTestEnv(t)
	fd.live = liveSnapshot()
	mustRun(t, "", "adopt", "web", "--root", root)
	path := projectPath(t, "web")
	before, _ := os.ReadFile(path)
	marked := liveMarkers(fd.live)
	web := &fd.live.Sessions[0]
	web.Windows = append(web.Windows, tmux.Window{ID: "@9", Name: "logs", W: 200, H: 50, Panes: []tmux.Pane{
		{ID: "%9", PID: 109, W: 200, H: 50, Cwd: "/home/u/web", Cmd: "zsh"}}})
	hist := filepath.Join(testDirs(t).State, "history.jsonl")
	if err := os.Remove(hist); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hist, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSplit(t, "capture", "web", "--write"); err == nil || !strings.Contains(err.Error(), "history") {
		t.Fatalf("err %v", err)
	}
	if m := liveMarkers(fd.live); !slices.Equal(m, marked) {
		t.Fatalf("markers\n got %v\nwant %v", m, marked)
	}
	if got, _ := os.ReadFile(path); string(got) != string(before) {
		t.Fatalf("file changed:\n%s", got)
	}
}
