package capture

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// ErrNothing is a Drift of a session with nothing made by hand.
var ErrNothing = errors.New("nothing made by hand to capture; its session matches the config")

// Drift captures what was made by hand in the managed session s of project
// p (spec §7, drift): windows without a cairn marker become new windows of
// p, and panes without a marker inside p's configured windows become new
// panes appended to them, classified like Session does. p is the
// undefaulted project as read from its file and is not changed; opts.Root
// must be its root, expanded. The result's Project is p with the additions
// and its Mapping holds only the added panes, so adopt.Markers on it marks
// exactly the new windows and panes (the others already carry their
// markers). Panes in windows of p that are not configured, and windows of
// other projects, are left out.
func Drift(p workspace.Project, s tmux.Session, opts Options) (Result, error) {
	if s.Key != p.ID {
		return Result{}, fmt.Errorf("session %q is not the managed session of project %s", s.Name, p.ID)
	}
	q := p
	q.Windows = make([]workspace.Window, len(p.Windows))
	keys := map[string]bool{}
	for i, w := range p.Windows {
		w.Panes = append([]workspace.Pane(nil), w.Panes...)
		q.Windows[i] = w
		keys[configKey(w)] = true
	}
	// Live windows of p keep their keys too: a stale managed window (no
	// longer in the config) must not share its key with a new one.
	for _, w := range s.Windows {
		if k, ok := strings.CutPrefix(w.Key, p.ID+"/"); ok {
			keys[k] = true
		}
	}
	var notes []string
	var mapping []PaneRef
	seen := map[string]bool{}
	for wi, w := range s.Windows {
		if w.Key == "" {
			for _, tp := range w.Panes {
				if tp.Key != "" {
					return Result{}, fmt.Errorf("window %q (%s) holds pane %s, which cairn manages as %s; move it back (tmux join-pane) or close the window, then capture again",
						w.Name, w.ID, tp.ID, tp.Key)
				}
			}
			key := uniqueKey(windowKey(w.Name, wi+1), keys)
			win, ids, wnotes := captureWindow(w, key, opts.Root, opts.IsIdle)
			q.Windows = append(q.Windows, win)
			notes = append(notes, wnotes...)
			for i, id := range ids {
				mapping = append(mapping, PaneRef{Window: w.Name, WindowID: w.ID, WindowKey: key, Pane: i + 1, PaneID: id})
			}
			continue
		}
		k, ok := strings.CutPrefix(w.Key, p.ID+"/")
		if !ok || seen[k] {
			continue // another project's window, or a duplicate (plan reports it)
		}
		seen[k] = true
		for ci := range q.Windows {
			if configKey(q.Windows[ci]) == k {
				refs, pnotes := driftPanes(&q.Windows[ci], w, k, p.ID, opts)
				mapping = append(mapping, refs...)
				notes = append(notes, pnotes...)
			}
		}
	}
	if len(mapping) == 0 {
		return Result{}, fmt.Errorf("project %s: %w", p.ID, ErrNothing)
	}
	c := q
	c.Root = opts.Root
	if errs := validate(c); len(errs) > 0 {
		return Result{}, fmt.Errorf("captured project is invalid: %s", strings.Join(errs, "; "))
	}
	return Result{Project: q, Notes: notes, SessionID: s.ID, Mapping: mapping}, nil
}

// configKey is a window's key as ApplyDefaults gives it.
func configKey(w workspace.Window) string {
	if w.Key != "" {
		return w.Key
	}
	k, _ := workspace.TrySlug(w.Name)
	return k
}

// driftPanes appends the unmarked panes of live window w to cw (config key
// k). Their split, source pane and size come from the live layout when it
// lists the configured panes first, in config order; otherwise each is
// appended beside the previous pane and a note says so.
func driftPanes(cw *workspace.Window, w tmux.Window, k, id string, opts Options) ([]PaneRef, []string) {
	panes := append([]tmux.Pane(nil), w.Panes...)
	sort.Slice(panes, func(i, j int) bool { return panes[i].Index < panes[j].Index })
	var added []tmux.Pane
	for _, tp := range panes {
		if tp.Key == "" {
			added = append(added, tp)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	n := len(cw.Panes)
	seq, src, err := sequence(panes, w.W, w.H)
	fits := err == nil && len(seq) == n+len(added)
	for i := 0; fits && i < len(seq); i++ {
		want := ""
		if i < n {
			want = fmt.Sprintf("%s/%s/%d", id, k, i+1)
		}
		fits = panes[src[i]].Key == want
	}
	if fits {
		added = added[:0]
		for i := n; i < len(seq); i++ {
			added = append(added, panes[src[i]])
		}
	}
	var refs []PaneRef
	var notes []string
	for j, tp := range added {
		pos := n + j + 1
		var pn workspace.Pane
		if fits {
			pn = seq[pos-1]
		} else if pos > 1 {
			pn = workspace.Pane{Split: workspace.SplitH}
		}
		pn.Cwd = relCwd(tp.Cwd, opts.Root)
		var note string
		pn.Role, pn.Run, note = role(tp, opts.IsIdle)
		if note != "" {
			notes = append(notes, fmt.Sprintf("window %s pane %d: %s", k, pos, note))
		}
		cw.Panes = append(cw.Panes, pn)
		refs = append(refs, PaneRef{Window: w.Name, WindowID: w.ID, WindowKey: k, Pane: pos, PaneID: tp.ID})
	}
	if !fits {
		notes = append(notes, fmt.Sprintf("window %s: the place of the hand-made panes cannot be read from the layout; they are appended with split = \"h\", adjust split/size by hand", k))
	}
	return refs, notes
}
