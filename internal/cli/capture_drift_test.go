package cli

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/workspace"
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
	for _, want := range []string{"report-drift", `window "logs" (@9) was made by hand`, "pane %8 in window web/run", "cairn project import web --print"} {
		if !strings.Contains(out, want) {
			t.Fatalf("plan lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "nothing to do") {
		t.Fatalf("plan claims nothing to do:\n%s", out)
	}

	fd.calls = nil
	if out := mustRun(t, "", "capture", "web"); !strings.Contains(out, "# keep it: cairn capture web --write\n") {
		t.Fatalf("capture hint:\n%s", out)
	}
	out = mustRun(t, "", "project", "import", "web", "--print")
	for _, want := range []string{`key = "logs"`, `window logs pane 1: running "tail"`, "# keep it: cairn project import web --keep\n"} {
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
	if last := evs[0]; last.Kind != "capture.drift" || len(last.Files) != 1 || last.Files[0].Path != path {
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

// adoptedWeb adopts session "web" of liveSnapshot and returns the fake
// server and the markers right after the adoption.
func adoptedWeb(t *testing.T) (*fakeDriver, []string) {
	t.Helper()
	root, fd := wsTestEnv(t)
	fd.live = liveSnapshot()
	fd.idle = true
	mustRun(t, "", "adopt", "web", "--root", root)
	return fd, liveMarkers(fd.live)
}

// A managed pane broken out into a window of its own (tmux break-pane):
// the window is unmarked but its pane is not; capture refuses instead of
// claiming the pane for the new window, and writes nothing.
func TestCaptureDriftRefusesBrokenOutManagedPane(t *testing.T) {
	fd, marked := adoptedWeb(t)
	path := projectPath(t, "web")
	before, _ := os.ReadFile(path)
	web := &fd.live.Sessions[0]
	code := &web.Windows[0]
	moved := code.Panes[1]
	code.Panes = code.Panes[:1]
	code.Panes[0].W = 200
	moved.Index, moved.Left, moved.W = 0, 0, 200
	web.Windows = append(web.Windows, tmux.Window{ID: "@9", Name: "npm", W: 200, H: 50, Panes: []tmux.Pane{moved}})
	fd.calls = nil
	_, _, err := runSplit(t, "capture", "web", "--write")
	if err == nil || !strings.Contains(err.Error(), "web/code/2") {
		t.Fatalf("err %v", err)
	}
	if m := fd.mutations(); len(m) != 0 {
		t.Fatalf("mutations %v", m)
	}
	m := liveMarkers(fd.live)
	slices.Sort(m)
	slices.Sort(marked)
	if !slices.Equal(m, marked) {
		t.Fatalf("markers %v", m)
	}
	if got, _ := os.ReadFile(path); string(got) != string(before) {
		t.Fatalf("file changed:\n%s", got)
	}
}

// A new window named like a stale managed window (removed from the config
// but still alive) gets a key of its own, so plan binds the right one.
func TestCaptureDriftKeyAvoidsLiveWindowKeys(t *testing.T) {
	fd, _ := adoptedWeb(t)
	web := &fd.live.Sessions[0]
	web.Windows = append(web.Windows,
		tmux.Window{ID: "@7", Name: "old", Key: "web/old", W: 200, H: 50, Panes: []tmux.Pane{{ID: "%7", Key: "web/old/1", PID: 107, W: 200, H: 50, Cwd: "/home/u/web", Cmd: "zsh"}}},
		tmux.Window{ID: "@9", Name: "old", W: 200, H: 50, Panes: []tmux.Pane{{ID: "%9", PID: 109, W: 200, H: 50, Cwd: "/home/u/web", Cmd: "zsh"}}})
	mustRun(t, "", "capture", "web", "--write")
	if m := liveMarkers(fd.live); !slices.Contains(m, "@9=web/old-2") || !slices.Contains(m, "%9=web/old-2/1") {
		t.Fatalf("markers %v", m)
	}
	out := mustRun(t, "", "plan", "web")
	if strings.Contains(out, "duplicate") || !strings.Contains(out, "window web/old is not in the config") {
		t.Fatalf("plan:\n%s", out)
	}
}

// Undo of a capture takes the markers it set back, so --prune can never
// close what the user made by hand; restore sets them again.
func TestCaptureDriftUndoRemovesMarkersRestoreSetsThem(t *testing.T) {
	fd, marked := adoptedWeb(t)
	web := &fd.live.Sessions[0]
	web.Windows = append(web.Windows, tmux.Window{ID: "@9", Name: "logs", W: 200, H: 50, Panes: []tmux.Pane{
		{ID: "%9", PID: 109, W: 200, H: 50, Cwd: "/home/u/web", Cmd: "zsh"}}})
	mustRun(t, "", "capture", "web", "--write")
	captured := liveMarkers(fd.live)
	evs := histEvents(t)
	ev := evs[0]
	if ev.Kind != "capture.drift" || len(ev.Ops) == 0 {
		t.Fatalf("event %+v", ev)
	}
	out := mustRun(t, "", "undo")
	if !strings.Contains(out, "removed 2 markers") {
		t.Fatalf("undo:\n%s", out)
	}
	if m := liveMarkers(fd.live); !slices.Equal(m, marked) {
		t.Fatalf("markers after undo\n got %v\nwant %v", m, marked)
	}
	out = mustRun(t, "", "plan", "web", "--prune")
	if strings.Contains(out, "kill") || !strings.Contains(out, "report-drift") {
		t.Fatalf("plan --prune after undo:\n%s", out)
	}
	out = mustRun(t, "", "history", "restore", ev.ID)
	if !strings.Contains(out, "set 2 markers") {
		t.Fatalf("restore:\n%s", out)
	}
	if m := liveMarkers(fd.live); !slices.Equal(m, captured) {
		t.Fatalf("markers after restore\n got %v\nwant %v", m, captured)
	}
	if out := mustRun(t, "", "plan", "web"); !strings.Contains(out, "nothing to do") {
		t.Fatalf("plan after restore:\n%s", out)
	}
}

// A configured project id always means that project: with its session
// not running, capture says so instead of picking a session by name.
func TestCaptureDriftProjectIDWins(t *testing.T) {
	fd, _ := adoptedWeb(t)
	fd.live.Sessions[0].Key = "" // web's session is gone as far as cairn knows
	fd.live.Sessions[2].Name = "web"
	for i := range fd.live.Sessions[0].Windows {
		fd.live.Sessions[0].Windows[i].Key = ""
	}
	fd.live.Sessions[0].Name = "web-old"
	if _, _, err := runSplit(t, "capture", "web"); err == nil || !strings.Contains(err.Error(), "no live tmux session") {
		t.Fatalf("err %v", err)
	}
}

// On a terminal capture --write shows the proposal and asks; no changes
// nothing, yes writes; --yes does not ask.
func TestCaptureDriftAsksOnATerminal(t *testing.T) {
	fd, marked := adoptedWeb(t)
	old := interactive
	interactive = func(io.Reader) bool { return true }
	t.Cleanup(func() { interactive = old })
	web := &fd.live.Sessions[0]
	web.Windows = append(web.Windows, tmux.Window{ID: "@9", Name: "logs", W: 200, H: 50, Panes: []tmux.Pane{
		{ID: "%9", PID: 109, W: 200, H: 50, Cwd: "/home/u/web", Cmd: "zsh"}}})
	out := mustRun(t, "n\n", "capture", "web", "--write")
	if !strings.Contains(out, `key = "logs"`) || !strings.Contains(out, "Keep them in project web? [y/N]") || !strings.Contains(out, "nothing changed") {
		t.Fatalf("output:\n%s", out)
	}
	if m := liveMarkers(fd.live); !slices.Equal(m, marked) || len(histEvents(t)) != 1 {
		t.Fatalf("declined capture changed something: %v", m)
	}
	if out := mustRun(t, "y\n", "capture", "web", "--write"); !strings.Contains(out, "wrote ") {
		t.Fatalf("output:\n%s", out)
	}
	mustRun(t, "", "undo")
	if out := mustRun(t, "", "capture", "web", "--write", "--yes"); strings.Contains(out, "[y/N]") || !strings.Contains(out, "wrote ") {
		t.Fatalf("--yes output:\n%s", out)
	}
}

// capturedLogs adopts web, opens window "logs" by hand and captures it.
func capturedLogs(t *testing.T) (*fakeDriver, []string, []string) {
	t.Helper()
	fd, marked := adoptedWeb(t)
	web := &fd.live.Sessions[0]
	web.Windows = append(web.Windows, tmux.Window{ID: "@9", Name: "logs", W: 200, H: 50, Panes: []tmux.Pane{
		{ID: "%9", PID: 109, W: 200, H: 50, Cwd: "/home/u/web", Cmd: "zsh"}}})
	mustRun(t, "", "capture", "web", "--write", "--yes")
	return fd, marked, liveMarkers(fd.live)
}

// Redo (undo of the undo) brings the captured window back into the config:
// its markers come back too, so apply does not open a second one.
func TestCaptureDriftRedoSetsMarkersAgain(t *testing.T) {
	fd, _, captured := capturedLogs(t)
	mustRun(t, "", "undo")
	undoEv := histEvents(t)[0]
	out := mustRun(t, "", "undo", undoEv.ID)
	if !strings.Contains(out, "set 2 markers") {
		t.Fatalf("redo:\n%s", out)
	}
	if m := liveMarkers(fd.live); !slices.Equal(m, captured) {
		t.Fatalf("markers after redo\n got %v\nwant %v", m, captured)
	}
	if out := mustRun(t, "", "plan", "web"); !strings.Contains(out, "nothing to do") || strings.Contains(out, "create-window") {
		t.Fatalf("plan after redo:\n%s", out)
	}
}

// Restoring an event older than the capture takes the captured windows out
// of the config: their markers go too, so --prune cannot close them.
func TestCaptureDriftRestoreOfOlderEventRemovesMarkers(t *testing.T) {
	fd, marked, _ := capturedLogs(t)
	evs := histEvents(t)
	adoptEv := evs[len(evs)-1]
	if adoptEv.Kind != "adopt" {
		t.Fatalf("events %+v", evs)
	}
	out := mustRun(t, "", "history", "restore", adoptEv.ID)
	if !strings.Contains(out, "removed 2 markers") {
		t.Fatalf("restore:\n%s", out)
	}
	if m := liveMarkers(fd.live); !slices.Equal(m, marked) {
		t.Fatalf("markers after restore\n got %v\nwant %v", m, marked)
	}
	if out := mustRun(t, "", "plan", "web", "--prune"); strings.Contains(out, "kill") {
		t.Fatalf("plan --prune:\n%s", out)
	}
}

// Undo on a server that does not hold the markers says so instead of
// claiming it removed them.
func TestCaptureDriftUndoSaysWhenNoMarkersFound(t *testing.T) {
	fd, _, _ := capturedLogs(t)
	fd.live = liveSnapshot() // another server: nothing of the capture on it
	out := mustRun(t, "", "undo")
	if strings.Contains(out, "removed") || !strings.Contains(out, "none of the 2 markers") {
		t.Fatalf("undo:\n%s", out)
	}
}

// After undo the captured window is moved (move-window keeps its ids) into
// an unmanaged session; redo must not mark it there, and says so.
func TestCaptureDriftRedoSkipsWindowMovedToAnotherSession(t *testing.T) {
	fd, marked, _ := capturedLogs(t)
	mustRun(t, "", "undo")
	undoEv := histEvents(t)[0]
	web := &fd.live.Sessions[0]
	w := web.Windows[len(web.Windows)-1]
	web.Windows = web.Windows[:len(web.Windows)-1]
	fd.live.Sessions[1].Windows = append(fd.live.Sessions[1].Windows, w) // my_proj, unmanaged
	fd.calls = nil
	out := mustRun(t, "", "undo", undoEv.ID)
	if m := fd.mutations(); len(m) != 0 {
		t.Fatalf("redo marked objects outside the session: %v\n%s", m, out)
	}
	if m := liveMarkers(fd.live); !slices.Equal(m, marked) {
		t.Fatalf("markers %v", m)
	}
	for _, want := range []string{"not marked: window @9 (web/logs)", "not marked: pane %9 (web/logs/1)", "not in session web"} {
		if !strings.Contains(out, want) {
			t.Fatalf("redo lacks %q:\n%s", want, out)
		}
	}
}

// Within the session: after undo, the captured pane is moved into another
// window, and a pane cairn manages already carries the value one of the
// marks would set. Redo marks neither, and names both.
func TestCaptureDriftRedoSkipsPaneMovedOrValueTaken(t *testing.T) {
	fd, marked := adoptedWeb(t)
	web := &fd.live.Sessions[0]
	run := &web.Windows[1]
	run.Panes[0].W = 100
	run.Panes = append(run.Panes, tmux.Pane{ID: "%8", Index: 1, PID: 108, Left: 101, W: 99, H: 50, Cwd: "/home/u/web", Cmd: "zsh"})
	web.Windows = append(web.Windows, tmux.Window{ID: "@9", Name: "logs", W: 200, H: 50, Panes: []tmux.Pane{
		{ID: "%9", PID: 109, W: 200, H: 50, Cwd: "/home/u/web", Cmd: "zsh"}}})
	mustRun(t, "", "capture", "web", "--write", "--yes")
	mustRun(t, "", "undo")
	undoEv := histEvents(t)[0]
	// %8 moves from window run (@2) into window code (@1).
	run = &web.Windows[1]
	p8 := run.Panes[1]
	run.Panes = run.Panes[:1]
	web.Windows[0].Panes = append(web.Windows[0].Panes, p8)
	// Another pane now carries web/logs/1 (as if apply had created it).
	web.Windows[2].Panes = append(web.Windows[2].Panes, tmux.Pane{ID: "%10", Key: "web/logs/1", Index: 1, PID: 110, Cwd: "/home/u/web", Cmd: "zsh"})
	fd.calls = nil
	out := mustRun(t, "", "undo", undoEv.ID)
	for _, want := range []string{"not marked: pane %8 (web/run/2)", "not in window", "not marked: pane %9 (web/logs/1)", "%10 already carries"} {
		if !strings.Contains(out, want) {
			t.Fatalf("redo lacks %q:\n%s", want, out)
		}
	}
	for _, m := range fd.mutations() {
		if strings.Contains(m, "%8") || strings.Contains(m, "%9") {
			t.Fatalf("redo did %q\n%s", m, out)
		}
	}
	_ = marked
}

// Keeping what was made by hand despite unparsable tmux lines needs
// --force; the refusal names the flags of the spelling that ran.
func TestKeepSkippedLinesHintsTheFlagsThatRan(t *testing.T) {
	root, fd := wsTestEnv(t)
	fd.live = liveSnapshot()
	fd.idle = true
	mustRun(t, "", "project", "import", "web", "--root", root)
	web := &fd.live.Sessions[0]
	web.Windows = append(web.Windows, tmux.Window{ID: "@9", Name: "logs", W: 200, H: 50, Panes: []tmux.Pane{
		{ID: "%9", PID: 109, W: 200, H: 50, Cwd: "/home/u/web", Cmd: "tail"}}})
	fd.live.Skipped = []string{"broken line"}
	_, _, err := runSplit(t, "project", "import", "web", "--keep", "--yes")
	if err == nil || !strings.Contains(err.Error(), "cairn project import web --print") || !strings.Contains(err.Error(), "re-run with --force") {
		t.Fatalf("import --keep: %v", err)
	}
	_, _, err = runSplit(t, "capture", "web", "--write", "--yes")
	if err == nil || !strings.Contains(err.Error(), "(cairn capture web)") || !strings.Contains(err.Error(), "--write --force") {
		t.Fatalf("capture --write: %v", err)
	}
	mustRun(t, "", "project", "import", "web", "--keep", "--yes", "--force")
	if data, _ := os.ReadFile(projectPath(t, "web")); !strings.Contains(string(data), `key = "logs"`) {
		t.Fatalf("not kept with --force:\n%s", data)
	}
}
