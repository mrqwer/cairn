package reconcile

import (
	"fmt"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// KindReportRenamed is a managed session or window renamed by hand in tmux
// (spec v3 §5): drift, never renamed back by sync. cairn project import
// <p> --keep adopts the new name into the config.
const KindReportRenamed = "report-renamed"

// Rename is one managed object whose live name differs from its config:
// the session (Window "") or the window with config key Window.
type Rename struct {
	Window   string // config key; "" for the session
	Target   string // tmux id
	From, To string // config name, live name
}

// Renames lists the renames in sess, the live session of the defaulted
// project p: its name, then each configured window's, in config order. A
// window that is duplicated in tmux counts once (its first).
func Renames(p workspace.Project, sess tmux.Session) []Rename {
	var out []Rename
	if sess.Name != p.Session {
		out = append(out, Rename{Target: sess.ID, From: p.Session, To: sess.Name})
	}
	live := map[string]tmux.Window{}
	for _, w := range sess.Windows {
		k, ok := strings.CutPrefix(w.Key, p.ID+"/")
		if _, seen := live[k]; ok && !seen {
			live[k] = w
		}
	}
	for _, w := range p.Windows {
		if tw, ok := live[w.Key]; ok && tw.Name != w.Name {
			out = append(out, Rename{Window: w.Key, Target: tw.ID, From: w.Name, To: tw.Name})
		}
	}
	return out
}

func renameOps(p workspace.Project, sess tmux.Session) []Op {
	var ops []Op
	for _, r := range Renames(p, sess) {
		what := "session"
		if r.Window != "" {
			what = "window " + r.Window
		}
		ops = append(ops, Op{Kind: KindReportRenamed, Project: p.ID, Target: r.Target, WindowKey: r.Window,
			Detail: fmt.Sprintf("%s renamed in tmux: %s→%s; keep the new name: cairn project import %s --keep", what, quoteName(r.From), quoteName(r.To), p.ID)})
	}
	return ops
}
