package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/harness"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// The Harness screen (spec §8.3): what each AI tool is set up with, the
// memory chain of a project and the state of cairn's hooks, read by
// running the read-only cairn commands below; installing hooks is the
// harness.install action (agent hooks install, shown with its diff).

type uiHookRow struct {
	Tool     string   `json:"tool"`
	Accounts []string `json:"accounts"`
	Target   string   `json:"target"`
	State    string   `json:"state"`
	Detail   string   `json:"detail,omitempty"`
}

type uiHarness struct {
	Commands  []string          `json:"commands"`
	Inventory harness.Inventory `json:"inventory"`
	Memory    *harness.Memory   `json:"memory,omitempty"`
	Hooks     []uiHookRow       `json:"hooks"`
	Errors    []string          `json:"errors,omitempty"`
	Project   string            `json:"project,omitempty"`
}

// harnessArgv are the read-only commands of the Harness screen; with a
// project, its own items and its memory chain too.
func harnessArgv(project string) (ls, memory, hooks []string) {
	ls = []string{"config", "ls", "--json"}
	if project != "" {
		ls = append(ls, "--project", project)
		memory = []string{"config", "memory", project, "--json"}
	}
	return ls, memory, []string{"agent", "hooks", "status", "--json"}
}

// uiHarness answers GET /ui/harness[?project=P].
func (s *Server) uiHarness(w http.ResponseWriter, r *http.Request) {
	if s.d.Runner == nil {
		jsonError(w, http.StatusServiceUnavailable, view.WebNoRunner, "")
		return
	}
	project := r.URL.Query().Get("project")
	if project != "" {
		if err := view.CheckID(project); err != nil {
			jsonError(w, http.StatusBadRequest, "parameter project: "+view.Safe(err.Error()), view.WebAPIFix)
			return
		}
	}
	ctx := r.Context()
	doc := uiHarness{Project: project, Hooks: []uiHookRow{},
		Inventory: harness.Inventory{Columns: []harness.Source{}, Rows: []harness.Row{}, Drift: []string{}}}
	run := func(argv []string, v any) {
		if argv == nil {
			return
		}
		doc.Commands = append(doc.Commands, s.cairnLine(argv))
		// Raw, then parsed: safeHarness redacts every string value.
		out, code, err := s.d.Runner.OutputJSON(ctx, argv, previewLimit, previewTimeout)
		if err == nil && code != 0 {
			err = errors.New(red(string(out)))
		}
		if err == nil {
			err = json.Unmarshal(out, v)
		}
		if err != nil {
			doc.Errors = append(doc.Errors, "cairn "+view.QuoteArgv(argv)+": "+view.Safe(err.Error()))
		}
	}
	ls, memory, hooks := harnessArgv(project)
	run(ls, &doc.Inventory)
	if memory != nil {
		doc.Memory = &harness.Memory{}
		run(memory, doc.Memory)
	}
	run(hooks, &doc.Hooks)
	if ctx.Err() != nil {
		return
	}
	safeHarness(&doc)
	writeJSON(w, http.StatusOK, doc)
}

// red is a value of cairn's JSON as the page may show it: redacted, one
// safe line. Member names (map keys) are cairn's column and tool names,
// made one line but never masked; so are column, tool and account names,
// which cells are keyed by.
func red(s string) string { return line(index.Redact(s)) }

func reds(xs []string) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		out = append(out, red(x))
	}
	return out
}

// safeHarness redacts every string value of doc and makes it one safe
// line: the commands' output is read raw, the page sets them as text, and
// they come from files of the user's.
func safeHarness(d *uiHarness) {
	inv := &d.Inventory
	for i := range inv.Columns {
		c := &inv.Columns[i]
		c.Key, c.Tool, c.Account, c.Dir = line(c.Key), line(c.Tool), line(c.Account), red(c.Dir)
	}
	for i := range inv.Rows {
		r := &inv.Rows[i]
		r.Kind, r.ID, r.Scope, r.Drift = red(r.Kind), red(r.ID), red(r.Scope), red(r.Drift)
		cells := make(map[string]harness.Cell, len(r.Cells))
		for k, c := range r.Cells {
			cells[line(k)] = harness.Cell{State: red(c.State), Path: red(c.Path), Detail: red(c.Detail)}
		}
		r.Cells = cells
	}
	inv.Drift = reds(inv.Drift)
	if m := d.Memory; m != nil {
		m.Root, m.Drift = red(m.Root), reds(m.Drift)
		for i := range m.Files {
			f := &m.Files[i]
			f.Path, f.Tools, f.Warn = red(f.Path), reds(f.Tools), red(f.Warn)
		}
		totals := make(map[string]int, len(m.Totals))
		for k, v := range m.Totals {
			totals[line(k)] = v
		}
		m.Totals = totals
	}
	for i := range d.Hooks {
		h := &d.Hooks[i]
		h.Tool, h.Accounts, h.Target, h.State, h.Detail = line(h.Tool), lines(h.Accounts), red(h.Target), red(h.State), red(h.Detail)
	}
}
