package view_test

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// countingTmux is a fake tmux client that counts its snapshots.
type countingTmux struct {
	mu   sync.Mutex
	n    int
	snap tmux.Snapshot
}

func (c *countingTmux) Snapshot(context.Context) (tmux.Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return c.snap, nil
}

func (c *countingTmux) PaneIdle(int) (bool, error) { return true, nil }

func (c *countingTmux) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// watchHome is a temp home whose tmux snapshots are counted, and a watcher
// over it on a clock the test moves.
func watchHome(t *testing.T) (*viewtest.Home, *countingTmux, *view.Watcher, *time.Time) {
	t.Helper()
	h := viewtest.NewHome(t)
	ct := &countingTmux{}
	h.Env.NewTmux = func(string) (view.Tmux, error) { return ct, nil }
	clk := now0
	return h, ct, view.NewWatcher(h.Env, func() time.Time { return clk }), &clk
}

func TestWatcherIntervalsAndNoSnapshotOffWorkspaces(t *testing.T) {
	_, ct, w, clk := watchHome(t)
	ctx := context.Background()
	for range 10 {
		w.Tick(ctx, view.ScreenTasks, false)
		*clk = clk.Add(time.Second)
	}
	if n := ct.count(); n != 0 {
		t.Fatalf("10 s on Tasks: %d snapshots, want 0", n)
	}
	for range 10 {
		w.Tick(ctx, view.ScreenWorkspaces, false)
		*clk = clk.Add(time.Second)
	}
	if n := ct.count(); n != 5 {
		t.Fatalf("10 s on Workspaces: %d snapshots, want 5 (every 2 s)", n)
	}
	// A task detail reads tmux too (its session's state); the Tasks list
	// does not.
	for range 4 {
		w.Tick(ctx, view.ScreenTasks, true)
		*clk = clk.Add(time.Second)
	}
	if n := ct.count(); n != 7 {
		t.Fatalf("4 s on a task detail: %d snapshots in all, want 7", n)
	}
}

func TestWatcherSnapshotChangeReloadsWorkspaces(t *testing.T) {
	_, ct, w, clk := watchHome(t)
	ctx := context.Background()
	if got := w.Tick(ctx, view.ScreenWorkspaces, false); len(got) != 0 {
		t.Fatalf("first tick is the baseline, got %v", got)
	}
	*clk = clk.Add(2 * time.Second)
	if got := w.Tick(ctx, view.ScreenWorkspaces, false); len(got) != 0 {
		t.Fatalf("nothing changed, got %v", got)
	}
	ct.mu.Lock()
	ct.snap = tmux.Snapshot{Sessions: []tmux.Session{{ID: "$1", Name: "api"}}}
	ct.mu.Unlock()
	*clk = clk.Add(2 * time.Second)
	if got := w.Tick(ctx, view.ScreenWorkspaces, false); !slices.Contains(got, view.ScreenWorkspaces) {
		t.Fatalf("new session: got %v, want Workspaces", got)
	}
}

func TestWatcherDetectsProjectFileChange(t *testing.T) {
	h, _, w, clk := watchHome(t)
	ctx := context.Background()
	h.AddProject(activeProject("api"))
	if got := w.Tick(ctx, view.ScreenTasks, false); len(got) != 0 {
		t.Fatalf("first tick is the baseline, got %v", got)
	}
	*clk = clk.Add(time.Second)
	if got := w.Tick(ctx, view.ScreenTasks, false); len(got) != 0 {
		t.Fatalf("nothing changed, got %v", got)
	}
	p := activeProject("api")
	p.Name = "the api service"
	h.AddProject(p)
	*clk = clk.Add(time.Second)
	got := w.Tick(ctx, view.ScreenTasks, false)
	if !slices.Contains(got, view.ScreenWorkspaces) || !slices.Contains(got, view.ScreenHistory) {
		t.Fatalf("project file edited: got %v, want Workspaces and History", got)
	}
	// A new project file is a change too, and so is the history log.
	h.AddProject(activeProject("web"))
	*clk = clk.Add(time.Second)
	if got := w.Tick(ctx, view.ScreenTasks, false); !slices.Contains(got, view.ScreenWorkspaces) {
		t.Fatalf("project added: got %v", got)
	}
	h.WriteFile(filepath.Join(h.Env.Dirs.State, "history.jsonl"), "{}\n")
	*clk = clk.Add(time.Second)
	if got := w.Tick(ctx, view.ScreenTasks, false); !slices.Contains(got, view.ScreenHistory) {
		t.Fatalf("history appended: got %v", got)
	}
}

func TestWatcherGroupsAndIntervals(t *testing.T) {
	h, _, w, clk := watchHome(t)
	ctx := context.Background()
	w.Tick(ctx, view.ScreenTasks, false)

	// Tasks: a conversation record changed, seen within a second.
	h.PutConv(convWith("01CA", "working"))
	*clk = clk.Add(time.Second)
	if got := w.Tick(ctx, view.ScreenTasks, false); !slices.Contains(got, view.ScreenTasks) {
		t.Fatalf("record written: got %v, want Tasks", got)
	}

	// Agent config: hub files are checked every 2 s.
	h.WriteFile(filepath.Join(h.Env.Dirs.Config, "hub", "hub.toml"), "version = 1\n")
	*clk = clk.Add(time.Second)
	got := w.Tick(ctx, view.ScreenTasks, false)
	*clk = clk.Add(time.Second)
	got = append(got, w.Tick(ctx, view.ScreenTasks, false)...)
	if !slices.Contains(got, view.ScreenConfig) {
		t.Fatalf("hub.toml written: got %v, want Agent config within 2 s", got)
	}

	// Knowledge: the root's directories every 5 s.
	h.WriteFile(filepath.Join(h.Env.Dirs.Data, "knowledge", "decisions", "a.md"), "# A\n")
	got = nil
	for range 5 {
		*clk = clk.Add(time.Second)
		got = append(got, w.Tick(ctx, view.ScreenTasks, false)...)
	}
	if !slices.Contains(got, view.ScreenKnowledge) {
		t.Fatalf("note directory added: got %v, want Knowledge within 5 s", got)
	}
}

func TestWatcherNeverRunsDoctor(t *testing.T) {
	// The home's Doctor and ccusage runner fail the test when called.
	h, _, w, clk := watchHome(t)
	h.AddProject(activeProject("api"))
	ctx := context.Background()
	for _, id := range view.Screens {
		for range 6 {
			w.Tick(ctx, id, true)
			*clk = clk.Add(time.Second)
		}
	}
}

func TestWatcherBoundedWalk(t *testing.T) {
	h, _, w, clk := watchHome(t)
	for i := range 50 {
		h.AddProject(workspace.Project{ID: "p" + itoa(i), Session: "p" + itoa(i), Root: "/r", Status: workspace.StatusActive})
	}
	ctx := context.Background()
	w.Tick(ctx, view.ScreenTasks, false)
	*clk = clk.Add(time.Second)
	if got := w.Tick(ctx, view.ScreenTasks, false); len(got) != 0 {
		t.Fatalf("stable home reported %v", got)
	}
}

func convWith(id, state string) conv.Conversation {
	return conv.Conversation{ID: id, Tool: "claude", Name: "c" + id, State: state}
}

func itoa(n int) string { return strconv.Itoa(n) }

// The poll's ticker is not exact: a tick may come a little early or late.
// The 1 s watches still run on every tick, the snapshot on every second
// one and the knowledge root on every fifth.
func TestWatcherIntervalsUnderJitter(t *testing.T) {
	for _, step := range []time.Duration{999 * time.Millisecond, 1050 * time.Millisecond} {
		t.Run(step.String(), func(t *testing.T) {
			h, ct, w, clk := watchHome(t)
			ctx := context.Background()
			w.Tick(ctx, view.ScreenWorkspaces, false)
			knowledgeAt := 0
			for i := 1; i <= 10; i++ {
				*clk = clk.Add(step)
				p := activeProject("api")
				p.Name = strings.Repeat("x", i) // a new size every tick
				h.AddProject(p)
				if i == 3 {
					h.WriteFile(filepath.Join(h.Env.Dirs.Data, "knowledge", "d"+itoa(i), "a.md"), "# A\n")
				}
				got := w.Tick(ctx, view.ScreenWorkspaces, false)
				if !slices.Contains(got, view.ScreenWorkspaces) {
					t.Fatalf("tick %d: project change not seen (%v)", i, got)
				}
				if slices.Contains(got, view.ScreenKnowledge) && knowledgeAt == 0 {
					knowledgeAt = i
				}
			}
			if n := ct.count(); n != 6 {
				t.Fatalf("snapshots in 11 ticks: %d, want 6 (every second tick)", n)
			}
			if knowledgeAt != 5 {
				t.Fatalf("knowledge change seen at tick %d, want 5 (every fifth)", knowledgeAt)
			}
		})
	}
}
