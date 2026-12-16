package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// The read API of spec §8.4: GET /api/v1/{name} writes exactly the bytes
// the matching CLI --json prints, built by the same view builders and
// encoded the same way. Changes to it are additive only.

// apiError is an API answer other than 200: {"error": ..., "fix": ...}.
type apiError struct {
	code     int
	msg, fix string
}

func (e *apiError) Error() string { return e.msg }

// fail is a 500 for a load error err, with fix.
func fail(err error, fix string) *apiError {
	return &apiError{http.StatusInternalServerError, view.Safe(err.Error()), fix}
}

// badParam is a 400 for parameter name.
func badParam(name, why string) *apiError {
	return &apiError{http.StatusBadRequest, "parameter " + name + ": " + why, view.WebAPIFix}
}

// apiEndpoint is one document: the query parameters it takes and its
// builder (the CLI command it mirrors is in the comment).
type apiEndpoint struct {
	params []string
	fetch  bool // runs a tool or probes: one at a time (spec §9)
	build  func(s *Server, ctx context.Context, q url.Values) (any, *apiError)
}

// apis are the documents by name.
var apis = map[string]apiEndpoint{
	"status":        {build: (*Server).apiStatus},                                         // cairn status --json
	"plan":          {params: []string{"project"}, build: (*Server).apiPlan},              // cairn plan [P] --json
	"tasks":         {build: (*Server).apiTasks},                                          // cairn task ls --json
	"conversations": {params: []string{"archived"}, build: (*Server).apiConvs},            // cairn agents ls [--archived] --json
	"usage":         {params: []string{"by"}, fetch: true, build: (*Server).apiUsage},     // cairn agents usage --by B --json
	"knowledge":     {params: []string{"q"}, build: (*Server).apiKnowledge},               // cairn knowledge ls|find W --json
	"config/status": {build: (*Server).apiConfigStatus},                                   // cairn config status --json
	"config/diff":   {build: (*Server).apiConfigDiff},                                     // cairn config diff --json
	"history":       {params: []string{"limit"}, build: (*Server).apiHistory},             // cairn history [-n N] --json
	"doctor":        {params: []string{"scope"}, fetch: true, build: (*Server).apiDoctor}, // cairn doctor [S] --json
	"host/plan":     {fetch: true, build: (*Server).apiHostPlan},                          // cairn host plan --json
	"settings":      {build: (*Server).apiSettings},                                       // cairn config explain --json
}

// api answers GET /api/v1/{name...}.
func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	ep, ok := apis[r.PathValue("name")]
	if !ok {
		jsonError(w, http.StatusNotFound, view.WebAPINotFound, view.WebAPIFix)
		return
	}
	q := r.URL.Query()
	for k, vs := range q {
		switch {
		case !contains(ep.params, k):
			jsonError(w, http.StatusBadRequest, "unknown parameter "+view.Safe(k), view.WebAPIFix)
			return
		case len(vs) > 1:
			jsonError(w, http.StatusBadRequest, "parameter "+view.Safe(k)+" given more than once", view.WebAPIFix)
			return
		}
	}
	release, err := s.fetchSlot(r.Context(), ep.fetch)
	if err != nil {
		return
	}
	defer release()
	v, aerr := ep.build(s, r.Context(), q)
	if r.Context().Err() != nil {
		return
	}
	if aerr != nil {
		jsonError(w, aerr.code, aerr.msg, aerr.fix)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// workspace is the workspace with its tmux snapshot, as plan and status
// load it: either failing fails the document, as it fails the CLI.
func (s *Server) workspace(ctx context.Context) (view.WorkspaceData, *view.Workspace, *apiError) {
	wd, err := s.d.Source.Workspace(ctx)
	if err != nil {
		return wd, nil, fail(err, view.FixWorkspace)
	}
	if wd.SnapErr != nil {
		if errors.Is(wd.SnapErr, view.ErrTmuxUnavailable) {
			return wd, nil, &apiError{http.StatusInternalServerError, view.TmuxNotFound, view.FixTmux}
		}
		return wd, nil, &apiError{http.StatusInternalServerError, "cannot read tmux: " + view.Safe(wd.SnapErr.Error()), view.FixWorkspace}
	}
	ws := wd.WS
	if ws == nil {
		ws = &view.Workspace{}
	}
	return wd, ws, nil
}

func (s *Server) apiStatus(ctx context.Context, _ url.Values) (any, *apiError) {
	wd, ws, aerr := s.workspace(ctx)
	if aerr != nil {
		return nil, aerr
	}
	// Every conversation is counted, as status --json counts them; a store
	// that cannot be read leaves the counts empty (the CLI says so on
	// stderr and still prints the document).
	ast, _ := s.d.Source.AllAgents(ctx)
	if ast.Counts == nil {
		ast.Counts = map[string]int{}
	}
	if ast.Waiting == nil {
		ast.Waiting = []view.WaitingConv{}
	}
	if ast.Risky == nil {
		ast.Risky = []view.RiskyConv{}
	}
	return view.StatusJSON{Projects: view.StatusRows(ws, wd.Snap, wd.Ops), LoadErrors: view.LoadErrorsJSON(ws), Agents: ast}, nil
}

func (s *Server) apiPlan(ctx context.Context, q url.Values) (any, *apiError) {
	only := q.Get("project")
	if only != "" {
		if err := view.CheckID(only); err != nil {
			return nil, badParam("project", view.Safe(err.Error()))
		}
	}
	wd, ws, aerr := s.workspace(ctx)
	if aerr != nil {
		return nil, aerr
	}
	note, err := ws.PlanNote(only)
	if err != nil {
		return nil, &apiError{http.StatusNotFound, view.Safe(err.Error()), view.FixWorkspace}
	}
	var ops []reconcile.Op
	if note == "" {
		for _, op := range wd.Ops {
			if only == "" || op.Project == only {
				ops = append(ops, op)
			}
		}
	}
	return view.PlanJSONOf(ws, ops, note), nil
}

func (s *Server) apiTasks(ctx context.Context, _ url.Values) (any, *apiError) {
	rows, err := s.d.Source.TaskList(ctx)
	if err != nil {
		return nil, fail(err, view.FixAgents)
	}
	if rows == nil {
		rows = []view.TaskRow{}
	}
	return rows, nil
}

func (s *Server) apiConvs(ctx context.Context, q url.Values) (any, *apiError) {
	archived, aerr := boolParam(q, "archived")
	if aerr != nil {
		return nil, aerr
	}
	rows, err := s.d.Source.ConversationList(ctx, archived)
	if err != nil {
		return nil, fail(err, view.FixAgents)
	}
	if rows == nil {
		rows = []view.ConvJSON{}
	}
	return rows, nil
}

// boolParam is ?name=1|true (or 0|false, or absent).
func boolParam(q url.Values, name string) (bool, *apiError) {
	switch q.Get(name) {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	}
	return false, badParam(name, "want 1 or 0")
}

func (s *Server) apiUsage(ctx context.Context, q url.Values) (any, *apiError) {
	by := q.Get("by")
	switch by {
	case "":
		by = "tool"
	case "tool", "project", "task":
	default:
		return nil, badParam("by", "want tool, project or task")
	}
	u, err := s.d.Source.Usage(ctx, by)
	if err != nil {
		return nil, fail(err, view.FixUsage)
	}
	return u, nil
}

func (s *Server) apiKnowledge(ctx context.Context, q url.Values) (any, *apiError) {
	words := q.Get("q")
	if words != "" && strings.TrimSpace(words) == "" {
		return nil, badParam("q", "empty query")
	}
	kj, err := s.d.Source.FindNotes(ctx, words)
	if err != nil {
		return nil, fail(err, view.FixKnowledge)
	}
	return kj, nil
}

func (s *Server) apiConfigStatus(ctx context.Context, _ url.Values) (any, *apiError) {
	h, err := s.d.Source.Hub(ctx, false)
	if err != nil {
		return nil, fail(err, view.FixConfig)
	}
	return h.JSON, nil
}

func (s *Server) apiConfigDiff(ctx context.Context, _ url.Values) (any, *apiError) {
	h, err := s.d.Source.Hub(ctx, true)
	if err != nil {
		return nil, fail(err, view.FixConfig)
	}
	return h.JSON, nil
}

// historyLimit is how many events cairn history lists by default.
const historyLimit = 20

func (s *Server) apiHistory(ctx context.Context, q url.Values) (any, *apiError) {
	n := historyLimit
	if v := q.Get("limit"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 0 {
			return nil, badParam("limit", "want a number, 0 for all")
		}
	}
	h, err := s.d.Source.History(ctx, n)
	if err != nil {
		return nil, fail(err, view.FixHistory)
	}
	return h, nil
}

// doctorScopes are the scopes of cairn doctor ("" = every check).
var doctorScopes = []string{"", "host", "workspace", "agents", "knowledge", "confighub", "nvim"}

func (s *Server) apiDoctor(ctx context.Context, q url.Values) (any, *apiError) {
	scope := q.Get("scope")
	if !contains(doctorScopes, scope) {
		return nil, badParam("scope", "want host, workspace, agents, knowledge, confighub or nvim")
	}
	rs, err := s.d.Source.Doctor(ctx, scope)
	if err != nil {
		return nil, fail(err, view.FixDoctor)
	}
	if rs == nil {
		rs = []view.DoctorResult{}
	}
	return rs, nil
}

func (s *Server) apiHostPlan(ctx context.Context, _ url.Values) (any, *apiError) {
	hp, err := s.d.Source.HostPlan(ctx)
	if err != nil {
		return nil, fail(err, view.FixHost)
	}
	return hp, nil
}

func (s *Server) apiSettings(ctx context.Context, _ url.Values) (any, *apiError) {
	ss, err := s.d.Source.Settings(ctx)
	if err != nil {
		return nil, fail(err, view.FixSettings)
	}
	if ss == nil {
		ss = []view.SettingJSON{}
	}
	return ss, nil
}

// writeJSON writes v as the CLI's --json does: two-space indent, one
// trailing newline.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// jsonError is {"error": ..., "fix": ...} with code.
func jsonError(w http.ResponseWriter, code int, msg, fix string) {
	writeJSON(w, code, struct {
		Error string `json:"error"`
		Fix   string `json:"fix"`
	}{msg, fix})
}
