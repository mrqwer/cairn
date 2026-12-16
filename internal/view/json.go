package view

import (
	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"strings"
)

// JSON output. In --json mode a command writes exactly one JSON document to
// stdout; every array is present ([] when empty). Field names are stable:
//
//	plan --json:   {"ops": [op], "load_errors": [load_error], "notes": [string]}
//	  op:          {"project", "kind", "target", "window", "pane", "detail",
//	                "destructive": bool, "note": bool}
//	  load_error:  {"file", "error"} — a project file that could not be loaded
//	  notes:       e.g. "project demo is archived" (nothing planned for it)
//	status --json: {"projects": [row], "load_errors": [load_error], "agents": agents}
//	  row:         {"id", "session", "running": bool, "windows",
//	                "missing_windows", "missing_panes", "dead_panes", "extra",
//	                "problem": "" or why the project is skipped}

// PlanJSON is the output of plan --json.
type PlanJSON struct {
	Ops        []OpJSON        `json:"ops"`
	LoadErrors []LoadErrorJSON `json:"load_errors"`
	Notes      []string        `json:"notes"`
}

// OpJSON is one reconcile op in plan --json.
type OpJSON struct {
	Project     string `json:"project"`
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	Window      string `json:"window"`
	Pane        string `json:"pane"`
	Detail      string `json:"detail"`
	Destructive bool   `json:"destructive"`
	Note        bool   `json:"note"`
}

// LoadErrorJSON is a project file that could not be loaded.
type LoadErrorJSON struct {
	File  string `json:"file"`
	Error string `json:"error"`
}

// LoadErrorsJSON lists the project files of w that did not load ([] when
// none).
func LoadErrorsJSON(w *Workspace) []LoadErrorJSON {
	out := []LoadErrorJSON{}
	for _, le := range w.LoadErrs {
		out = append(out, LoadErrorJSON{File: le.File, Error: le.Err.Error()})
	}
	return out
}

// PlanJSONOf is plan --json of ops; note, when set, says why nothing was
// planned for the project asked for.
func PlanJSONOf(w *Workspace, ops []reconcile.Op, note string) PlanJSON {
	pj := PlanJSON{Ops: []OpJSON{}, LoadErrors: LoadErrorsJSON(w), Notes: []string{}}
	if note != "" {
		pj.Notes = append(pj.Notes, note)
	}
	for _, op := range ops {
		pj.Ops = append(pj.Ops, OpJSON{Project: op.Project, Kind: op.Kind, Target: op.Target,
			Window: op.WindowKey, Pane: op.PaneKey, Detail: op.Detail, Destructive: op.Destructive, Note: op.IsNote()})
	}
	return pj
}

// StatusJSON is the output of status --json.
type StatusJSON struct {
	Projects   []StatusRow     `json:"projects"`
	LoadErrors []LoadErrorJSON `json:"load_errors"`
	Agents     AgentsStatus    `json:"agents"`
}

// StatusRow is one project in status --json.
type StatusRow struct {
	ID             string `json:"id"`
	Session        string `json:"session"`
	Running        bool   `json:"running"`
	Windows        int    `json:"windows"`
	MissingWindows int    `json:"missing_windows"`
	MissingPanes   int    `json:"missing_panes"`
	DeadPanes      int    `json:"dead_panes"`
	Extra          int    `json:"extra"`
	Problem        string `json:"problem"`
	// Short is Problem for the status table (the full text is in --json).
	Short string `json:"-"`
}

// StatusRows is one row per active project of w ([] when none), counted
// from the session list of snap and the planned ops.
func StatusRows(w *Workspace, snap tmux.Snapshot, ops []reconcile.Op) []StatusRow {
	rows := []StatusRow{}
	for _, p := range w.Projects {
		if p.Status != workspace.StatusActive {
			continue
		}
		row := StatusRow{ID: p.ID, Session: p.Session, Windows: len(p.Windows)}
		for _, s := range snap.Sessions {
			row.Running = row.Running || s.Key == p.ID
		}
		for _, op := range ops {
			if op.Project != p.ID {
				continue
			}
			switch {
			case op.Kind == reconcile.KindCreateSession:
				row.MissingWindows = len(p.Windows)
			case op.Kind == reconcile.KindCreateWindow:
				row.MissingWindows++
			case op.Kind == reconcile.KindCreatePane:
				row.MissingPanes++
			case op.Kind == reconcile.KindRespawnPane || op.Kind == reconcile.KindReportDead:
				row.DeadPanes++
				if row.Problem == "" { // the first dead pane, with what restarts it
					row.Problem = op.Detail + "; fix: " + DeadPaneFix(op, w.Socket)
					row.Short = "dead pane " + op.PaneKey + " · cairn doctor"
				}
			case op.Kind == reconcile.KindReportExtra:
				row.Extra++
			case IsSkip(op):
				row.Problem, row.Short = op.Detail, "" // a skip says why nothing else can be done
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// DeadPaneFix is what restarts a dead pane: cairn sync for one its config
// restarts (respawn-pane op); otherwise tmux's respawn-pane on the server
// read (socket), or a restart policy so that sync restarts it next time.
func DeadPaneFix(op reconcile.Op, socket string) string {
	if op.Kind == reconcile.KindRespawnPane {
		return "cairn sync --plan, then cairn sync"
	}
	tm := "tmux"
	if socket != "" {
		tm += " -L " + socket
	}
	fix := tm + " respawn-pane -k -t " + op.Target
	if strings.Contains(op.Detail, "restart=") { // it has a command: a policy makes sync restart it
		fix += `, or set restart = "always" for it (cairn project edit ` + op.Project + `) and cairn sync restarts it`
	}
	return fix
}
