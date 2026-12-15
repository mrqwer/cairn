package view

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/mrqwer/cairn/internal/reconcile"
	"github.com/mrqwer/cairn/internal/tmux"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/workspace"
	"github.com/mrqwer/cairn/internal/workspace/layout"
)

// changesOf counts the ops of project id that apply would run: not notes,
// not skips.
func changesOf(id string, ops []reconcile.Op) int {
	n := 0
	for _, op := range ops {
		if op.Project == id && !op.IsNote() && !IsSkip(op) {
			n++
		}
	}
	return n
}

// ProjectState is the state word of project p (spec §5.2): an active
// project without a running session is missing; N changes to apply are
// "N to apply"; K dead panes left alone are "in sync, K stopped"; else in
// sync.
func ProjectState(p workspace.Project, ops []reconcile.Op, running bool) State {
	if p.Status == workspace.StatusActive && !running {
		return State{WordMissing, ToneCrit}
	}
	if n := changesOf(p.ID, ops); n > 0 {
		return State{itoa(n) + " to apply", ToneWarn}
	}
	if n := len(driftOf(p.ID, ops)); n > 0 {
		return State{itoa(n) + " " + WordByHand, ToneWarn}
	}
	k := 0
	for _, op := range ops {
		if op.Project == p.ID && op.Kind == reconcile.KindReportDead {
			k++
		}
	}
	if k > 0 {
		return State{WordInSync + ", " + itoa(k) + " stopped", ToneIdle}
	}
	return State{WordInSync, ToneOK}
}

// Workspaces actions (spec §5.2).

func upAction() Action {
	return Action{ID: "ws.up", Label: "Run cairn sync", Key: "", Argv: []string{"sync"}, Mode: ModeRun, Web: ModeConfirm,
		Preview: []string{"sync", "--plan", "--json"}}
}

func planAction(id string) Action {
	return Action{ID: "ws.plan", Label: "Plan", Key: "", Argv: argThen([]string{"sync"}, id, "--plan"), Mode: ModeRead, Web: ModeRead}
}

// applyAction applies project id's n changes; with tmux unreadable
// (known false) what apply would change is unknown, and it says so.
func applyAction(id string, n int, known bool) Action {
	a := Action{ID: "ws.apply", Label: "Apply", Key: "", Argv: withArg([]string{"sync"}, id), Mode: ModeRun, Web: ModeConfirm,
		Preview: argThen([]string{"sync"}, id, "--plan", "--json"), Yes: true}
	switch {
	case !known:
		a.Disabled = PlanUnknown
	case n > 0:
		a.Label = "Apply " + ui.Plural(n, "change", "changes")
	default:
		a.Disabled = PlanEmpty
	}
	return a
}

func openAction(id string) Action {
	return Action{ID: "ws.open", Label: "Open in terminal", Key: "", Argv: withArg([]string{"open"}, id), Mode: ModeExec, Web: ModeShow}
}

func editAction(id string) Action {
	return Action{ID: "ws.edit", Label: "Edit project file", Key: "e", Argv: withArg([]string{"project", "edit"}, id), Mode: ModeHandoff, Web: ModeShow}
}

func adoptAction(session string) Action {
	return Action{ID: "ws.adopt", Label: "Adopt", Key: "", Argv: withArg([]string{"project", "import"}, session), Mode: ModeHandoff, Web: ModeShow}
}

func captureAction(session string) Action {
	return Action{ID: "ws.capture", Label: "Capture config", Key: "", Argv: argThen([]string{"project", "import"}, session, "--print"), Mode: ModeRun, Web: ModeRead}
}

// keepAction adds what was made by hand in project id's session to its
// config (cairn project import <id> --keep). The terminal UI hands the terminal
// over, where capture shows the proposal and asks; the web shows the
// proposal (its preview) and runs it after the confirmation.
func keepAction(id string) Action {
	return Action{ID: "ws.keep", Label: "Keep what was made by hand", Key: "", Argv: argThen([]string{"project", "import"}, id, "--keep"),
		Mode: ModeHandoff, Web: ModeConfirm, Preview: argThen([]string{"project", "import"}, id, "--print")}
}

// driftOf is the report-drift ops of project id.
func driftOf(id string, ops []reconcile.Op) []reconcile.Op {
	var out []reconcile.Op
	for _, op := range ops {
		if op.Project == id && op.Kind == reconcile.KindReportDrift {
			out = append(out, op)
		}
	}
	return out
}

// projectActions are the keys of a project row; known is false when tmux
// could not be read (the plan is then unknown). Keep is offered only when
// something was made by hand.
func projectActions(id, rev string, ops []reconcile.Op, known bool) []Action {
	apply := withRev(applyAction(id, changesOf(id, ops), known), rev)
	as := []Action{planAction(id), apply, openAction(id), editAction(id)}
	if known && len(driftOf(id, ops)) > 0 {
		if apply.Disabled == PlanEmpty {
			as[1].Disabled = PlanNothingToApply
		}
		as = append(as, withRev(keepAction(id), rev))
	}
	return as
}

func paneCount(p workspace.Project) int {
	n := 0
	for _, w := range p.Windows {
		n += len(w.Panes)
	}
	return n
}

func tmuxPanes(s tmux.Session) int {
	n := 0
	for _, w := range s.Windows {
		n += len(w.Panes)
	}
	return n
}

func workspacesScreen(ctx context.Context, src Source, p Params) (Screen, error) {
	s := Screen{ID: ScreenWorkspaces, Title: ScreenWorkspaces.Title(), Subtitle: WorkspacesSubtitle,
		Columns: []string{"PROJECT", "SESSION", "LAYOUT", "STATE"}, LoadedAt: src.Now()}
	d, err := src.Workspace(ctx)
	if err != nil {
		return failed(s, err, FixWorkspace)
	}
	s.Actions = []Action{upAction()}
	if d.SnapErr != nil {
		s.Problems = append(s.Problems, tmuxProblem(d.SnapErr))
	}
	running := map[string]bool{}
	for _, ses := range d.Snap.Sessions {
		if ses.Key != "" {
			running[ses.Key] = true
		}
	}
	var ws Workspace
	if d.WS != nil {
		ws = *d.WS
	}
	for _, pr := range ws.Projects {
		if pr.Status != workspace.StatusActive {
			continue
		}
		st := ProjectState(pr, d.Ops, running[pr.ID])
		if d.SnapErr != nil {
			st = State{WordUnknown, ToneIdle}
		}
		s.Rows = append(s.Rows, Row{ID: pr.ID,
			Cells: []string{ui.SafeLine(pr.ID), ui.SafeLine(pr.Session), layoutWords(len(pr.Windows), paneCount(pr)), st.Word},
			State: st, Sub: ui.SafeLine(pr.Root), Actions: projectActions(pr.ID, pr.Rev, d.Ops, d.SnapErr == nil)})
	}
	for _, le := range ws.LoadErrs {
		id := strings.TrimSuffix(filepath.Base(le.File), ".toml")
		fix := editAction(id)
		st := State{WordInvalid, ToneCrit}
		s.Rows = append(s.Rows, Row{ID: id, Cells: []string{ui.SafeLine(id), "", "", st.Word}, State: st,
			Sub: Safe(le.Err.Error()) + "; fix: " + fix.Command(), Actions: []Action{fix}})
	}
	if len(s.Rows) == 0 {
		s.Empty = WorkspacesEmpty
	}
	drift := Panel{Title: DriftTitle}
	for _, pr := range ws.Projects {
		ops := driftOf(pr.ID, d.Ops)
		if pr.Status != workspace.StatusActive || len(ops) == 0 || d.SnapErr != nil {
			continue
		}
		windows := 0
		for _, op := range ops {
			if op.WindowKey == "" {
				windows++
			}
		}
		drift.Rows = append(drift.Rows, Row{ID: pr.ID,
			Cells:   []string{ui.SafeLine(pr.ID), ui.Plural(windows, "window", "windows") + ", " + ui.Plural(len(ops)-windows, "pane", "panes")},
			Actions: []Action{withRev(keepAction(pr.ID), pr.Rev), planAction(pr.ID)}})
	}
	if len(drift.Rows) > 0 {
		s.Panels = append(s.Panels, drift)
	}
	if len(d.Unmanaged) > 0 {
		pn := Panel{Title: UnmanagedTitle}
		for _, u := range d.Unmanaged {
			pn.Rows = append(pn.Rows, Row{ID: u.Name, Cells: []string{ui.SafeLine(u.Name), layoutWords(len(u.Windows), tmuxPanes(u))},
				Actions: []Action{adoptAction(u.Name), captureAction(u.Name)}})
		}
		s.Panels = append(s.Panels, pn)
	}
	if p.ID != "" {
		pr, ok := ws.Project(p.ID)
		if !ok {
			s.Problems = append(s.Problems, projectNotInConfig(p.ID))
			return s, nil
		}
		det, tabs, tab, err := projectDetail(ctx, src, d, pr, running[pr.ID], p.Tab)
		if err != nil {
			return Screen{}, err
		}
		s.Detail, s.Tabs, s.Tab = det, tabs, tab
	}
	return s, nil
}

// projectDetail is the detail of project pr: its fields, the panes of the
// window tab (tab, else the first window), the plan and the config file.
func projectDetail(ctx context.Context, src Source, d WorkspaceData, pr workspace.Project, running bool, tab string) (*Detail, []string, string, error) {
	st := ProjectState(pr, d.Ops, running)
	if d.SnapErr != nil {
		st = State{WordUnknown, ToneIdle}
	}
	det := &Detail{Title: ui.SafeLine(pr.ID), Actions: projectActions(pr.ID, pr.Rev, d.Ops, d.SnapErr == nil)}
	det.Fields = []Field{{"State", st.Word}, {"Root", ui.SafeLine(pr.Root)}, {"Session", ui.SafeLine(pr.Session)}}
	if len(pr.Dirs) > 0 {
		det.Fields = append(det.Fields, Field{"Dirs", strings.Join(safeLines(pr.Dirs), ", ")})
	}
	var tabs []string
	for _, w := range pr.Windows {
		tabs = append(tabs, ui.SafeLine(w.Key))
	}
	sel := -1
	for i, w := range pr.Windows {
		if w.Key == tab {
			sel = i
		}
	}
	if sel < 0 && len(pr.Windows) > 0 {
		sel = 0
	}
	cur := ""
	if sel >= 0 {
		w := pr.Windows[sel]
		cur = ui.SafeLine(w.Key)
		det.Sections = append(det.Sections, windowSection(pr, w, d))
	}
	det.Sections = append(det.Sections, Section{Title: PlanTitle, Lines: planLines(pr.ID, d)})
	path, body, err := src.ProjectFile(ctx, pr.ID)
	if cancelled(err) {
		return nil, nil, "", err
	}
	file := Section{Title: ConfigFileTitle, Code: true}
	if path != "" {
		det.Fields = append(det.Fields, Field{"Config file", ui.SafeLine(path)})
	}
	if err != nil {
		file.Code = false
		file.Lines = []string{"cannot read the config file: " + Safe(err.Error())}
	} else {
		file.Lines = projectFileLines(string(body))
	}
	det.Sections = append(det.Sections, file)
	return det, tabs, cur, nil
}

// paneBoxes are the panes of window w, in config order: title, command,
// live state (running, exited N, not created) and restart policy.
func paneBoxes(pr workspace.Project, w workspace.Window, d WorkspaceData) []PaneBox {
	live := map[string]tmux.Pane{}
	for _, ses := range d.Snap.Sessions {
		if ses.Key != pr.ID {
			continue
		}
		for _, tw := range ses.Windows {
			for _, tp := range tw.Panes {
				live[tp.Key] = tp
			}
		}
	}
	var out []PaneBox
	for i, pn := range w.Panes {
		title := pn.Title
		if title == "" {
			title = itoa(i + 1)
		}
		run := "$SHELL"
		if len(pn.Run) > 0 {
			run = QuoteArgv(pn.Run)
		}
		state := State{WordNotCreated, ToneIdle}
		switch tp, ok := live[pr.ID+"/"+w.Key+"/"+itoa(i+1)]; {
		case d.SnapErr != nil:
			state = State{WordUnknown, ToneIdle}
		case ok && tp.Dead:
			state = State{"exited " + itoa(tp.DeadStatus), ToneWarn}
		case ok:
			state = State{WordRunning, ToneOK}
		}
		out = append(out, PaneBox{Title: Safe(title), Run: Safe(run), State: state, Restart: ui.SafeLine(pn.Restart)})
	}
	return out
}

// windowSection is window w of project pr: its panes one per line, and
// its split tree for a surface that draws it as boxes (nil when the panes
// do not form one; the lines still show them).
func windowSection(pr workspace.Project, w workspace.Window, d WorkspaceData) Section {
	boxes := paneBoxes(pr, w, d)
	sec := Section{Title: "Window " + ui.SafeLine(w.Key)}
	for _, b := range boxes {
		sec.Lines = append(sec.Lines, b.Line())
	}
	if tree, err := layout.Build(w.Panes); err == nil {
		sec.Layout = &PaneLayout{Tree: tree, Panes: boxes}
	}
	return sec
}

// opSymbol marks an op as the CLI's plan does.
func opSymbol(op reconcile.Op) string {
	switch {
	case op.Destructive || strings.HasPrefix(op.Kind, "kill-"):
		return "-"
	case op.IsNote():
		return "·"
	case strings.HasPrefix(op.Kind, "create-"):
		return "+"
	case op.Kind == reconcile.KindRespawnPane:
		return "↻"
	}
	return "~"
}

// planLines is the plan of project id, one line per op, the empty
// sentence when there is none, and the --prune command (never a key) when
// idle extras exist. With tmux unreadable the plan is unknown, and it says
// so instead of claiming tmux matches.
func planLines(id string, d WorkspaceData) []string {
	if d.SnapErr != nil {
		return []string{PlanUnknown}
	}
	var out []string
	for _, op := range d.Ops {
		if op.Project != id {
			continue
		}
		text := op.Detail
		if op.Kind == reconcile.KindSetLayout {
			text = "window " + op.WindowKey + ": set layout"
		}
		line := opSymbol(op) + " " + op.Kind + "  " + Safe(text)
		if op.Kind == reconcile.KindReportExtra {
			line += ", not touched"
		}
		out = append(out, line)
	}
	switch {
	case changesOf(id, d.Ops) > 0:
	case len(driftOf(id, d.Ops)) > 0:
		out = append(out, PlanNothingToApply)
	default:
		out = append(out, PlanEmpty)
	}
	n := 0
	for _, op := range d.Prune {
		if op.Project == id {
			n++
		}
	}
	if n > 0 {
		out = append(out, "· "+ui.Plural(n, "idle extra", "idle extras")+" can be removed: cairn sync "+QuoteArgv([]string{id})+" --prune")
	}
	return out
}
