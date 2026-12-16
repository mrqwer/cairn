package capture

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// managed is project "gw" (root /srv/gw) with one window "main" of one
// pane, and its live session as adopted: every object marked.
func managed() (workspace.Project, tmux.Session) {
	p := workspace.Project{ID: "gw", Root: "~/gw", Windows: []workspace.Window{{Key: "main", Name: "main", Panes: []workspace.Pane{{}}}}}
	s := tmux.Session{ID: "$1", Name: "gw", Key: "gw", Windows: []tmux.Window{
		{ID: "@1", Name: "main", Key: "gw/main", W: winW, H: winH, Panes: []tmux.Pane{
			{ID: "%1", Key: "gw/main/1", W: winW, H: winH, Cwd: "/srv/gw", Cmd: "zsh", PID: 1}}},
	}}
	return p, s
}

func TestDriftAddsHandMadeWindow(t *testing.T) {
	p, s := managed()
	s.Windows = append(s.Windows, tmux.Window{ID: "@2", Name: "main", W: winW, H: winH, Panes: []tmux.Pane{
		{ID: "%2", W: 120, H: winH, Cwd: "/srv/gw/app", Cmd: "nvim", PID: 2},
		{ID: "%3", Index: 1, Left: 121, W: 79, H: winH, Cwd: "/srv/gw", Cmd: "npm", PID: 3}}})
	r, err := Drift(p, s, Options{Root: "/srv/gw"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Project.Root != "~/gw" || len(r.Project.Windows) != 2 || len(p.Windows) != 1 {
		t.Fatalf("project %+v (input changed: %v)", r.Project, len(p.Windows) != 1)
	}
	w := r.Project.Windows[1]
	if w.Key != "main-2" || len(w.Panes) != 2 || w.Panes[0].Role != workspace.RoleEditor || w.Panes[0].Cwd != "app" ||
		w.Panes[1].Role != workspace.RoleCommand || w.Panes[1].Split != workspace.SplitH {
		t.Fatalf("window %+v", w)
	}
	want := []PaneRef{
		{Window: "main", WindowID: "@2", WindowKey: "main-2", Pane: 1, PaneID: "%2"},
		{Window: "main", WindowID: "@2", WindowKey: "main-2", Pane: 2, PaneID: "%3"},
	}
	if len(r.Mapping) != 2 || r.Mapping[0] != want[0] || r.Mapping[1] != want[1] || r.SessionID != "$1" {
		t.Fatalf("mapping %+v", r.Mapping)
	}
	if !strings.Contains(strings.Join(r.Notes, "\n"), `running "npm"`) {
		t.Fatalf("notes %q", r.Notes)
	}
}

func TestDriftAddsHandMadePaneToManagedWindow(t *testing.T) {
	p, s := managed()
	w := &s.Windows[0]
	w.Panes[0].W = 100
	w.Panes = append(w.Panes, tmux.Pane{ID: "%2", Index: 1, Left: 101, W: 99, H: winH, Cwd: "/srv/gw", Cmd: "zsh", PID: 2})
	r, err := Drift(p, s, Options{Root: "/srv/gw"})
	if err != nil {
		t.Fatal(err)
	}
	got := r.Project.Windows[0].Panes
	if len(got) != 2 || got[1].Split != workspace.SplitH || got[1].From != 1 || got[1].Size != 50 || got[1].Role != workspace.RoleShell {
		t.Fatalf("panes %+v", got)
	}
	if len(r.Mapping) != 1 || r.Mapping[0] != (PaneRef{Window: "main", WindowID: "@1", WindowKey: "main", Pane: 2, PaneID: "%2"}) {
		t.Fatalf("mapping %+v", r.Mapping)
	}
}

// A pane whose place cannot be read from the layout is still kept,
// appended with a default split, and a note says so.
func TestDriftPaneWithUnreadableLayoutIsAppended(t *testing.T) {
	p, s := managed()
	w := &s.Windows[0]
	w.Panes = append(w.Panes, tmux.Pane{ID: "%2", Index: 1, W: winW, H: winH, Cwd: "/srv/gw", Cmd: "zsh", PID: 2}) // overlaps (zoomed)
	r, err := Drift(p, s, Options{Root: "/srv/gw"})
	if err != nil {
		t.Fatal(err)
	}
	got := r.Project.Windows[0].Panes
	if len(got) != 2 || got[1].Split != workspace.SplitH {
		t.Fatalf("panes %+v", got)
	}
	if !strings.Contains(strings.Join(r.Notes, "\n"), "split") {
		t.Fatalf("notes %q", r.Notes)
	}
}

func TestDriftRefusals(t *testing.T) {
	p, s := managed()
	if _, err := Drift(p, s, Options{Root: "/srv/gw"}); err == nil || !strings.Contains(err.Error(), "nothing made by hand") {
		t.Fatalf("in sync: %v", err)
	}
	s.Key = "other"
	if _, err := Drift(p, s, Options{Root: "/srv/gw"}); err == nil {
		t.Fatal("session of another project accepted")
	}
}

// Only the first live window of a key is the configured one (as in plan):
// a duplicate's hand-made panes are not added to it.
func TestDriftIgnoresDuplicateWindow(t *testing.T) {
	p, s := managed()
	s.Windows = append(s.Windows, tmux.Window{ID: "@2", Name: "main", Key: "gw/main", W: winW, H: winH, Panes: []tmux.Pane{
		{ID: "%2", W: winW, H: winH, Cwd: "/srv/gw", Cmd: "zsh", PID: 2}}})
	if _, err := Drift(p, s, Options{Root: "/srv/gw"}); err == nil || !strings.Contains(err.Error(), "nothing made by hand") {
		t.Fatalf("duplicate window captured: %v", err)
	}
}

func TestDriftRefusesManagedPaneInHandMadeWindow(t *testing.T) {
	p, s := managed()
	s.Windows = append(s.Windows, tmux.Window{ID: "@2", Name: "npm", W: winW, H: winH, Panes: []tmux.Pane{
		{ID: "%2", Key: "gw/main/2", W: winW, H: winH, Cwd: "/srv/gw", Cmd: "zsh", PID: 2}}})
	if _, err := Drift(p, s, Options{Root: "/srv/gw"}); err == nil || !strings.Contains(err.Error(), "gw/main/2") {
		t.Fatalf("err %v", err)
	}
}
