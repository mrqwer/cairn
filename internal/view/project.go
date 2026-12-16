package view

import (
	"context"

	"github.com/mrqwer/cairn/v3/internal/capture"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// Live states of a project in project ls.
const (
	LiveRunning = "running"
	LiveStopped = "stopped"
	LiveUnknown = "unknown" // tmux could not be read
)

// ProjectJSON is one project in project ls --json.
type ProjectJSON struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Live    string `json:"live"`
	Windows int    `json:"windows"`
	Root    string `json:"root"`
	// Dirs are the project's extra directories (omitted when none).
	Dirs []string `json:"dirs,omitempty"`
	// Rev is the project file's revision, for --expect-rev.
	Rev string `json:"rev"`
}

// LiveSessions is the set of managed session keys running on e's tmux
// server; known is false when tmux could not be read (best effort: no
// tmux, or a broken server).
func LiveSessions(ctx context.Context, e Env) (live map[string]bool, known bool) {
	live = map[string]bool{}
	if e.NewTmux == nil {
		return live, false
	}
	t, err := e.NewTmux(e.Socket)
	if err != nil {
		return live, false
	}
	snap, err := t.Snapshot(ctx)
	if err != nil {
		return live, false
	}
	for _, s := range snap.Sessions {
		if s.Key != "" {
			live[s.Key] = true
		}
	}
	return live, true
}

// Projects lists the projects of w ([] when none), archived ones only with
// all, with their live state from live (LiveUnknown for all when !known).
func Projects(w *Workspace, live map[string]bool, known, all bool) []ProjectJSON {
	out := []ProjectJSON{}
	for _, p := range w.Projects {
		if p.Status == workspace.StatusArchived && !all {
			continue
		}
		state := LiveUnknown
		if known {
			state = LiveStopped
			if live[p.ID] {
				state = LiveRunning
			}
		}
		out = append(out, ProjectJSON{ID: ui.SafeLine(p.ID), Status: ui.SafeLine(p.Status), Live: state, Windows: len(p.Windows), Root: ui.SafeLine(p.Root), Dirs: safeLines(p.Dirs), Rev: p.Rev})
	}
	return out
}

// UnmanagedJSON is one live tmux session cairn does not manage, in
// capture --list --json.
type UnmanagedJSON struct {
	Session string `json:"session"`
	Windows int    `json:"windows"`
	Panes   int    `json:"panes"`
}

// Unmanaged lists the sessions of snap cairn does not manage ([] when
// none).
func Unmanaged(snap tmux.Snapshot) []UnmanagedJSON {
	out := []UnmanagedJSON{}
	for _, s := range capture.Unmanaged(snap) {
		panes := 0
		for _, w := range s.Windows {
			panes += len(w.Panes)
		}
		out = append(out, UnmanagedJSON{Session: ui.SafeLine(s.Name), Windows: len(s.Windows), Panes: panes})
	}
	return out
}

// UnitJSON is one service unit in tmux service status --json.
type UnitJSON struct {
	Unit    string `json:"unit"`
	File    bool   `json:"file"`
	Enabled string `json:"enabled"`
	Active  string `json:"active"`
}

// Units is us for --json ([] when none).
func Units(us []workspace.UnitStatus) []UnitJSON {
	out := []UnitJSON{}
	for _, u := range us {
		out = append(out, UnitJSON{Unit: ui.SafeLine(u.Unit), File: u.File, Enabled: ui.SafeLine(u.Enabled), Active: ui.SafeLine(u.Active)})
	}
	return out
}

// safeLines is ui.SafeLine of each of ss (nil when empty).
func safeLines(ss []string) []string {
	var out []string
	for _, s := range ss {
		out = append(out, ui.SafeLine(s))
	}
	return out
}
