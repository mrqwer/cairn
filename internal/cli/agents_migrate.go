package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/reconcile"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/workspace"
)

func newAgentsMigrateWindowsCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "migrate-windows [--project p]",
		Short: "Move conversations from a project's old agents window into windows of their own",
		Long: "Move the conversations bound in a project's old \"agents\" window into windows of their\n" +
			"own (\"✻ <name>\"), in the project file and live: a running tool keeps running (its pane\n" +
			"moves with tmux break-pane). The agents window goes from the file with its last\n" +
			"conversation. One history event; cairn undo restores the file (the live windows stay).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			ws, err := loadWorkspace()
			if err != nil {
				return err
			}
			if project != "" {
				if _, err := ws.RequireProject(project); err != nil {
					return err
				}
			}
			unlock, err := lockApply(cmd)
			if err != nil {
				return err
			}
			defer unlock()
			out := cmd.OutOrStdout()
			var edits []fileEdit
			moved := map[string][]string{} // project → conversation ids
			var order []string
			for _, p := range ws.Projects {
				if project != "" && p.ID != project {
					continue
				}
				var ids []string
				f, warn, err := projectEdit(e.dirs, p.ID, func(raw *workspace.Project, before []byte) func(workspace.Project) ([]byte, bool) {
					ids = legacyAgentIDs(*raw)
					for _, id := range ids {
						raw.RemoveAgentPane(id)
						key, name := workspace.ConvWindow(id, e.labelOf(id))
						raw.AddAgentPaneIn(key, name, id)
					}
					if len(ids) == 0 {
						return nil
					}
					return func(want workspace.Project) ([]byte, bool) { return migrateText(before, want, ids, e.labelOf) }
				})
				if err != nil {
					return err
				}
				if len(ids) == 0 {
					continue
				}
				if warn != "" {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warn)
				}
				edits = append(edits, f)
				moved[p.ID] = ids
				order = append(order, p.ID)
			}
			if len(edits) == 0 {
				_, _ = fmt.Fprintln(out, "no conversation is in an old agents window")
				return nil
			}
			if err := commitEdits(e.dirs, "agents.migrate-windows", fmt.Sprintf("move conversations of %s into windows of their own", strings.Join(order, ", ")), edits); err != nil {
				return err
			}
			ws2, err := loadWorkspace()
			if err != nil {
				return err
			}
			for _, id := range order {
				if np, ok := ws2.Project(id); ok {
					e.syncPaneKeys(np)
				}
			}
			d, derr := newDriver(socketName(cmd))
			for _, pid := range order {
				live := map[string]bool{}
				if derr == nil {
					if live, err = migrateLive(ctxOf(cmd), d, ws2, pid, moved[pid], e.labelOf); err != nil {
						return fmt.Errorf("%s: config moved, live windows: %w (see: cairn plan %s)", pid, err, pid)
					}
				}
				for _, id := range moved[pid] {
					how := "its window opens with: cairn apply " + pid
					if live[id] {
						how = "moved live, the tool keeps running"
					}
					_, _ = fmt.Fprintf(out, "%s: %s → ✻ %s (%s)\n", pid, id, ui.SafeLine(e.labelOf(id)), how)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "only this project (default: every project)")
	return cmd
}

// labelOf is the window label of conversation id (its id when it has no
// record).
func (e *agentsEnv) labelOf(id string) string {
	if c, ok, err := e.store.Get(id); err == nil && ok {
		return e.windowLabel(c)
	}
	return convLabel(conv.Conversation{ID: id, Name: id})
}

// legacyAgentIDs are the conversations bound in p's old agents window.
func legacyAgentIDs(p workspace.Project) []string {
	var ids []string
	for _, w := range p.Windows {
		if w.Key != workspace.AgentWindow {
			continue
		}
		for _, pn := range w.Panes {
			if pn.Role == workspace.RoleAgent {
				ids = append(ids, pn.Agent)
			}
		}
	}
	return ids
}

// migrateText moves ids one at a time in the text of a project file, so
// that comments and layout stay; the result must decode to want.
func migrateText(data []byte, want workspace.Project, ids []string, label func(string) string) ([]byte, bool) {
	text := data
	for _, id := range ids {
		cur, err := workspace.Decode(text)
		if err != nil {
			return nil, false
		}
		wi := -1
		for i, w := range cur.Windows {
			for _, pn := range w.Panes {
				if pn.Role == workspace.RoleAgent && pn.Agent == id {
					wi = i
				}
			}
		}
		n := len(cur.Windows)
		_, pos, ok := cur.RemoveAgentPane(id)
		if !ok {
			return nil, false
		}
		if text, ok = removePaneText(text, cur, wi, pos, len(cur.Windows) < n); !ok {
			return nil, false
		}
		key, name := workspace.ConvWindow(id, label(id))
		cur.AddAgentPaneIn(key, name, id)
		if text, ok = addPaneText(text, cur, len(cur.Windows)-1); !ok {
			return nil, false
		}
	}
	return accept(string(text), want)
}

// migrateLive moves the live panes of ids out of project's agents window
// into windows of their own (break-pane: the process keeps running), marks
// them, then applies the project (non-destructive) for the rest. It
// returns the conversations moved live. The caller holds the apply lock.
func migrateLive(ctx context.Context, d wsDriver, ws *wsState, project string, ids []string, label func(string) string) (map[string]bool, error) {
	snap, err := d.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	live := map[string]bool{}
	running := false
	for _, s := range snap.Sessions {
		if s.Key != project {
			continue
		}
		running = true
		for _, w := range s.Windows {
			if w.Key != project+"/"+workspace.AgentWindow {
				continue
			}
			for _, tp := range w.Panes {
				if !want[tp.Agent] || live[tp.Agent] {
					continue
				}
				key, name := workspace.ConvWindow(tp.Agent, label(tp.Agent))
				wid, err := d.BreakPane(ctx, tp.ID, name)
				if err != nil {
					return live, err
				}
				for _, o := range []struct{ scope, target, name, value string }{
					{"window", wid, "@cairn_w", project + "/" + key},
					{"window", wid, "automatic-rename", "off"},
					{"pane", tp.ID, "@cairn_p", project + "/" + key + "/1"},
				} {
					if err := d.SetOption(ctx, o.scope, o.target, o.name, o.value); err != nil {
						return live, err
					}
				}
				live[tp.Agent] = true
			}
		}
	}
	if !running {
		return live, nil
	}
	if snap, err = d.Snapshot(ctx); err != nil {
		return live, err
	}
	ops := nonDestructive(reconcile.Plan(ws.Projects, snap, reconcile.Options{Only: project}))
	for _, r := range reconcile.Apply(ctx, d, ws.Projects, ops) {
		if r.Err != nil {
			return live, fmt.Errorf("%s: %w", opText(r.Op), r.Err)
		}
	}
	return live, nil
}
