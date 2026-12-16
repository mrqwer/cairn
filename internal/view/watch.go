package view

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/tmux"
)

// Watch intervals (spec §9).
const (
	watchFiles     = time.Second
	watchSnapshot  = 2 * time.Second
	watchHub       = 2 * time.Second
	watchKnowledge = 5 * time.Second
	// watchMaxEntries bounds the entries one signature stats, so a huge
	// directory costs a bounded walk (a change beyond it is seen on entry).
	watchMaxEntries = 4096
	// watchSlack is half the poll period: Tick is called once a second by a
	// ticker that may fire a little early or late, so a watch is due when
	// its interval has passed less this (a 1 s watch runs every tick, a
	// 2 s one every second tick).
	watchSlack = 500 * time.Millisecond
)

// Watcher is the poller of a surface (spec §9): it keeps stat signatures
// (size, mtime, inode) of a small watch set and reports which screens'
// data changed. Doctor and usage are never polled, and tmux is read only
// while Workspaces or a task detail is on screen. It is not safe for
// concurrent use: one Tick at a time.
type Watcher struct {
	e     Env
	src   Source
	now   func() time.Time
	sigs  map[string]string
	last  map[string]time.Time
	snap  *tmux.Snapshot
	snapE string
}

// watchGroup is one row of the watch table.
type watchGroup struct {
	name    string
	every   time.Duration
	screens []ScreenID
	sig     func(w *Watcher, ctx context.Context) string
}

var watchGroups = []watchGroup{
	{"files", watchFiles, []ScreenID{ScreenWorkspaces, ScreenHistory}, (*Watcher).workspaceSig},
	{"agents", watchFiles, []ScreenID{ScreenTasks, ScreenTriage}, (*Watcher).agentsSig},
	{"hub", watchHub, []ScreenID{ScreenConfig}, (*Watcher).hubSig},
	{"knowledge", watchKnowledge, []ScreenID{ScreenKnowledge}, (*Watcher).knowledgeSig},
}

// NewWatcher is a poller of e's files and tmux server on the clock now.
func NewWatcher(e Env, now func() time.Time) *Watcher {
	if now == nil {
		now = time.Now
	}
	return &Watcher{e: e, src: NewSource(e), now: now, sigs: map[string]string{}, last: map[string]time.Time{}}
}

// Tick is called once a second with the screen on display (active) and
// whether a detail is open there. It checks each watch whose interval has
// passed and returns the screens whose data changed since the last check
// (the first check of a watch only records it). Every second: the project
// files and the history log (Workspaces, History), the agent records and
// the tasks (Tasks, and with them the Now line). Every 2 s, only while
// Workspaces or a task detail is on display: one tmux snapshot
// (Workspaces; Tasks too on a task detail). Every 2 s: the hub files,
// managed.json and trust.json (Agent config). Every 5 s: the knowledge
// root's directories to depth 2 (Knowledge).
func (w *Watcher) Tick(ctx context.Context, active ScreenID, detailOpen bool) []ScreenID {
	now := w.now()
	var changed []ScreenID
	add := func(ids ...ScreenID) {
		for _, id := range ids {
			if !containsScreen(changed, id) {
				changed = append(changed, id)
			}
		}
	}
	for _, g := range watchGroups {
		if !w.due(g.name, g.every, now) {
			continue
		}
		sig := g.sig(w, ctx)
		if ctx.Err() != nil {
			return changed
		}
		if old, seen := w.sigs[g.name]; seen && old != sig {
			add(g.screens...)
		}
		w.sigs[g.name] = sig
	}
	taskDetail := active == ScreenTasks && detailOpen
	if active != ScreenWorkspaces && active != ScreenHome && !taskDetail {
		w.snap, w.snapE = nil, "" // a new baseline when it is shown again
		delete(w.last, "snapshot")
		return changed
	}
	if w.due("snapshot", watchSnapshot, now) && w.snapshotChanged(ctx) {
		add(ScreenWorkspaces)
		if active == ScreenHome {
			add(ScreenHome)
		}
		if taskDetail {
			add(ScreenTasks)
		}
	}
	return changed
}

// due reports whether watch name is to be checked at now (its interval
// passed, within watchSlack), and if so records the check.
func (w *Watcher) due(name string, every time.Duration, now time.Time) bool {
	if last, ok := w.last[name]; ok && now.Sub(last) < every-watchSlack {
		return false
	}
	w.last[name] = now
	return true
}

// snapshotChanged reads one tmux snapshot and reports whether it differs
// from the last one read (the first one is the baseline).
func (w *Watcher) snapshotChanged(ctx context.Context) bool {
	var (
		snap tmux.Snapshot
		err  error
	)
	if w.e.NewTmux == nil {
		err = ErrTmuxUnavailable
	} else if t, terr := w.e.NewTmux(w.e.Socket); terr != nil {
		err = terr
	} else {
		snap, err = t.Snapshot(ctx)
	}
	if ctx.Err() != nil {
		return false
	}
	msg := ""
	if err != nil {
		msg, snap = err.Error(), tmux.Snapshot{}
	}
	first := w.snap == nil
	changed := !first && (msg != w.snapE || !reflect.DeepEqual(snap, *w.snap))
	w.snap, w.snapE = &snap, msg
	return changed
}

func (w *Watcher) workspaceSig(context.Context) string {
	var b strings.Builder
	n := 0
	statTree(&b, &n, filepath.Join(w.e.Dirs.Config, "projects"), 1, false)
	statTree(&b, &n, filepath.Join(w.e.Dirs.State, "history.jsonl"), 0, false)
	return b.String()
}

func (w *Watcher) agentsSig(context.Context) string {
	var b strings.Builder
	n := 0
	// The records, curated overlays, lock files and the events the hooks
	// write all live below the agents state directory.
	statTree(&b, &n, AgentStore(w.e.Dirs, w.e.Root).Dir, 2, false)
	statTree(&b, &n, task.Dir(w.e.Dirs), 1, false)
	return b.String()
}

func (w *Watcher) hubSig(context.Context) string {
	var b strings.Builder
	n := 0
	statTree(&b, &n, filepath.Join(w.e.Dirs.Config, "hub"), 3, false)
	statTree(&b, &n, filepath.Join(w.e.Dirs.Config, "profiles"), 4, false)
	statTree(&b, &n, filepath.Join(w.e.Dirs.Config, "cairn.toml"), 0, false)
	statTree(&b, &n, filepath.Join(w.e.Dirs.State, "confighub", "managed.json"), 0, false)
	statTree(&b, &n, filepath.Join(w.e.Dirs.State, "confighub", "trust.json"), 0, false)
	statTree(&b, &n, filepath.Join(w.e.Dirs.State, "agents", "trust.json"), 0, false)
	return b.String()
}

// knowledgeSig is the modification times of the knowledge root's
// directories to depth 2 (hidden ones, such as .git, left out).
func (w *Watcher) knowledgeSig(ctx context.Context) string {
	root, err := w.src.NotesRoot(ctx)
	if err != nil {
		return "error " + err.Error()
	}
	var b strings.Builder
	n := 0
	statTree(&b, &n, root, 2, true)
	return b.String()
}

// statTree writes the signature of path to b: its size, mtime and inode,
// then, for a directory and depth > 0, its entries' signatures to depth
// (only directories when dirsOnly). At most watchMaxEntries are statted
// in all (n counts them).
func statTree(b *strings.Builder, n *int, path string, depth int, dirsOnly bool) {
	if *n >= watchMaxEntries {
		return
	}
	*n++
	st, err := os.Lstat(path)
	if err != nil {
		fmt.Fprintf(b, "%s -\n", path)
		return
	}
	var ino uint64
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		ino = sys.Ino
	}
	fmt.Fprintf(b, "%s %d %d %d\n", path, st.Size(), st.ModTime().UnixNano(), ino)
	if depth <= 0 || !st.IsDir() {
		return
	}
	ents, err := os.ReadDir(path)
	if err != nil {
		return
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		if dirsOnly && (!e.IsDir() || strings.HasPrefix(e.Name(), ".")) {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		statTree(b, n, filepath.Join(path, name), depth-1, dirsOnly)
	}
}

func containsScreen(ids []ScreenID, id ScreenID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}
