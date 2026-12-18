package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/usage"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
)

// The app (spec ux-v2 §9 and the owner's extended scope): one page that
// loads once and then lives on JSON. GET / is its shell; /ui/... are its
// documents and its actions. Every action is an allowlisted id with typed
// parameters, built by view.WebAction and run as the cairn binary (the
// same argv the terminal UI runs for the same key); the page shows that
// argv before it runs and the job's output after. Writes go through the
// same middleware as the classic pages (read-only, Origin, Sec-Fetch-Site,
// CSRF field) and the same preview digest.

// appShell is the page of GET /: the shell the app draws into. No data:
// the first /ui/state fills it.
var appShell = template.Must(template.New("app").Parse(`<!DOCTYPE html>
<html lang="en" data-theme="{{.Theme}}"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="theme-color" content="#0f0f0f">
<link rel="manifest" href="/manifest.webmanifest">
<link rel="apple-touch-icon" href="{{.Touch}}">
<meta name="apple-mobile-web-app-capable" content="yes">
<meta name="cairn-csrf" content="{{.CSRF}}">
<meta name="cairn-readonly" content="{{.ReadOnly}}">
<title>cairn</title>
<link rel="icon" href="{{.Icon}}">
<link rel="stylesheet" href="{{.CSS}}">
<script type="module" src="{{.JS}}"></script>
</head><body><div id="app" class="app"><div class="boot"><span>cairn</span>
<p class="bootfail">cairn did not load. <a href="">Reload</a>, or use the classic pages: <a href="/workspaces">workspaces</a>.</p></div></div>
<noscript><p class="noscript">The app needs JavaScript. The classic pages work without it: <a href="/workspaces">workspaces</a>.</p></noscript>
</body></html>
`))

type shellData struct {
	Theme, CSRF, Icon, Touch, CSS, JS string
	ReadOnly                          bool
}

// appRoot answers GET /: the app's shell.
func (s *Server) appRoot(w http.ResponseWriter, _ *http.Request) {
	theme := s.o.Theme
	if theme != "auto" {
		theme = "dark"
	}
	var buf bytes.Buffer
	if err := appShell.Execute(&buf, shellData{Theme: theme, CSRF: s.csrf, Icon: StaticPath("cairn.svg"), Touch: StaticPath("icon-192.png"), CSS: StaticPath("app.css"),
		JS: StaticPath("app.js"), ReadOnly: s.o.ReadOnly}); err != nil {
		s.errorPage(w, http.StatusInternalServerError, view.WebServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

// appRoutes adds the app's routes to mux.
func (s *Server) appRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", s.appRoot)
	mux.HandleFunc("GET /ui/state", s.uiState)
	mux.HandleFunc("GET /ui/tail", s.uiTail)
	mux.HandleFunc("GET /ui/chat", s.uiChat)
	mux.HandleFunc("GET /ui/screen", s.uiScreen)
	mux.HandleFunc("GET /ui/changes", s.uiChanges)
	mux.HandleFunc("GET /ui/jobs", s.uiJobs)
	mux.HandleFunc("GET /ui/history", s.uiHistory)
	mux.HandleFunc("GET /ui/accounts", s.uiAccounts)
	mux.HandleFunc("GET /ui/usage", s.uiUsage)
	mux.HandleFunc("GET /ui/harness", s.uiHarness)
	mux.HandleFunc("GET /ui/action/{id}", s.uiPreview)
	mux.HandleFunc("POST /ui/action/{id}", s.uiRun)
	mux.HandleFunc("POST /ui/jobs/{n}/cancel", s.uiCancel)
	mux.HandleFunc("POST /ui/prompt", s.uiPrompt)
	mux.HandleFunc("POST /ui/answer", s.uiAnswer)
	mux.HandleFunc("POST /ui/send", s.uiSend)
	mux.HandleFunc("POST /ui/note", s.uiNote)
	mux.HandleFunc("POST /ui/keys", s.uiKeys)
	mux.HandleFunc("POST /ui/seen", s.uiSeen)
}

// The documents of the app. Every string comes from the view models,
// which sanitised it (ui.SafeLine); the page sets it as text, never as
// markup.

type uiTone struct {
	Text string `json:"text"`
	Tone string `json:"tone"`
}

type uiWindow struct {
	Key  string `json:"key"`
	Live bool   `json:"live"`
}

type uiGit struct {
	Branch  string   `json:"branch"`
	Changed int      `json:"changed"`
	Lines   []string `json:"lines"`
}

type uiNote struct {
	Name string   `json:"name"`
	Path string   `json:"path"`
	Now  []string `json:"now"`
	Next []string `json:"next"`
}

type uiProject struct {
	ID      string     `json:"id"`
	Root    string     `json:"root"`
	Running bool       `json:"running"`
	Live    int        `json:"live"`
	Total   int        `json:"total"`
	State   uiTone     `json:"state"`
	Changes int        `json:"changes"`
	Windows []uiWindow `json:"windows"`
	Convs   []string   `json:"convs"` // ids, most relevant first (the home's order)
	Git     *uiGit     `json:"git,omitempty"`
	Note    *uiNote    `json:"note,omitempty"`
	Rev     string     `json:"rev"` // the project file's revision: an action passes it back as rev
	Board   *uiBoard   `json:"board,omitempty"`
}

type uiConv struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Title     string `json:"title"`
	Tool      string `json:"tool"`
	Project   string `json:"project"`
	State     string `json:"state"`
	Glyph     string `json:"glyph"`
	Tone      string `json:"tone"`
	At        int64  `json:"at"` // last activity, Unix ms (0: unknown)
	Live      bool   `json:"live"`
	Open      bool   `json:"open"`
	Important bool   `json:"important"`
	Archived  bool   `json:"archived"`
	Task      string `json:"task,omitempty"`
	Accounts  bool   `json:"accounts"`
	Account   string `json:"account,omitempty"`
	Rev       string `json:"rev"` // its revision: an action passes it back as rev
	ToolAt    string `json:"toolAt"`
	// Of a Needs you row (view.NeedWhat, view.AnswerActions): what it waits
	// for, what it waits on, the answers it takes (action ids).
	Waiting string   `json:"waiting,omitempty"`
	Need    string   `json:"need,omitempty"`
	Answers []string `json:"answers,omitempty"`
	// Context health (view.ConvCtx): "73%" ("" unknown), its tone, the
	// compactions; Observed: the state was observed from a process
	// started by hand (lighter glyph, never approvable).
	Ctx         string `json:"ctx,omitempty"`
	CtxTone     string `json:"ctxTone,omitempty"`
	Compactions int    `json:"compactions,omitempty"`
	Observed    bool   `json:"observed,omitempty"`
	// Route is routing's hint when its account is at 90 % of a limit
	// ("↷ work · limits 31%", spec v3 §8.6) and RouteAccount the account the
	// switch form preselects.
	Route        string `json:"route,omitempty"`
	RouteAccount string `json:"routeAccount,omitempty"`
}

type uiKey struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type uiProblem struct {
	Msg string `json:"msg"`
	Fix string `json:"fix"`
}

type uiState struct {
	Now        []uiTone    `json:"now"`
	Projects   []uiProject `json:"projects"`
	Unassigned []string    `json:"unassigned"`
	Convs      []uiConv    `json:"convs"`
	Needs      []string    `json:"needs"`   // Needs you, in its order (view.Home.NeedsYou)
	Working    []string    `json:"working"` // Working, in its order (view.Home.WorkingNow)
	Problems   []uiProblem `json:"problems"`
	Empty      string      `json:"empty"`
	Tools      []string    `json:"tools"`
	ReadOnly   bool        `json:"readOnly"`
	Busy       string      `json:"busy"`
	Keys       []uiKey     `json:"keys"` // the one key map (view.KeyMap), for the help
	At         int64       `json:"at"`
}

func ids(cs []view.HomeConv) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.ID
	}
	return out
}

func unixMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// uiState answers GET /ui/state: the home view (view.LoadHome, the
// terminal UI's model) with every conversation.
func (s *Server) uiState(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s.MaybeImport()
	sc, all, err := view.LoadHome(ctx, s.d.Source)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		s.errLog.Printf("state: %v", err)
		jsonError(w, http.StatusInternalServerError, view.Safe(err.Error()), view.FixWorkspace)
		return
	}
	st := uiState{Empty: sc.Empty, Tools: s.d.Tools, ReadOnly: s.o.ReadOnly, At: unixMs(s.d.Source.Now()),
		Projects: []uiProject{}, Unassigned: []string{}, Convs: make([]uiConv, 0, len(all)), Problems: []uiProblem{}, Now: []uiTone{}, Needs: []string{}, Working: []string{}}
	for _, k := range view.KeyMap {
		st.Keys = append(st.Keys, uiKey{k.Key, k.Label})
	}
	if st.Tools == nil {
		st.Tools = []string{}
	}
	if s.d.Runner != nil {
		if err := s.d.Runner.Busy(); err != nil {
			st.Busy = line(err.Error())
		}
	}
	for _, p := range sc.Problems {
		st.Problems = append(st.Problems, uiProblem{line(p.Msg), line(p.Fix)})
	}
	needs := map[string]view.HomeConv{}
	if h := sc.Home; h != nil {
		st.Needs, st.Working = ids(h.NeedsYou), ids(h.WorkingNow)
		for _, c := range h.NeedsYou {
			needs[c.ID] = c
		}
		s.mu.Lock()
		in := view.NowInputs{Doctor: s.doctor, Import: s.importing, NoNotes: s.d.NoNotes}
		s.mu.Unlock()
		for _, p := range view.StripLine(h, in, s.d.Source.Now()).Parts {
			st.Now = append(st.Now, uiTone{line(p.Text), tone(p.Tone)})
		}
		for _, hp := range h.Projects {
			up := uiProject{ID: hp.ID, Root: hp.Root, Running: hp.Running, Live: hp.Live, Total: hp.Total,
				State: uiTone{line(hp.State.Word), tone(hp.State.Tone)}, Changes: hp.Changes, Windows: []uiWindow{}, Convs: ids(hp.Convs), Rev: hp.Rev}
			for _, win := range hp.Windows {
				up.Windows = append(up.Windows, uiWindow{win.Key, win.Live})
			}
			if g := hp.Git; g != nil {
				up.Git = &uiGit{Branch: line(g.Branch), Changed: g.Changed, Lines: lines(g.Lines)}
			}
			if n := hp.Note; n != nil {
				up.Note = &uiNote{Name: line(n.Name), Path: line(n.Path), Now: lines(n.Now), Next: lines(n.Next)}
			}
			up.Board = boardOf(hp.Board)
			st.Projects = append(st.Projects, up)
		}
		// The page has no implicit projects yet: their conversations
		// stay in its unassigned list.
		st.Unassigned = ids(h.Unassigned)
		for _, ip := range h.Implicit {
			st.Unassigned = append(st.Unassigned, ids(ip.Convs)...)
		}
	}
	for _, c := range all {
		g, t := c.Glyph()
		uc := uiConv{Observed: c.Observed, Ctx: c.Ctx.CtxCell(), Compactions: c.Ctx.Compactions, ID: c.ID, Label: line(c.Label), Title: line(c.Title), Tool: c.Tool, Project: c.Project,
			State: line(c.State), Glyph: g, Tone: tone(t), At: unixMs(c.At), Live: c.Live, Open: c.Open, Important: c.Important,
			Archived: c.Archived, Task: line(c.Task), Accounts: c.Accounts, Account: line(c.Account), Rev: c.Rev, ToolAt: line(view.ToolAt(c))}
		if c.Ctx.Known() {
			uc.CtxTone = tone(c.Ctx.Tone())
		}
		if c.Route != nil {
			uc.Route, uc.RouteAccount = line(c.Route.Text()), line(c.Route.Account)
		}
		if n, ok := needs[c.ID]; ok {
			uc.Waiting, uc.Need = n.Waiting, line(view.NeedWhat(n))
			for _, a := range view.AnswerActions(n) {
				uc.Answers = append(uc.Answers, a.ID)
			}
		}
		st.Convs = append(st.Convs, uc)
	}
	writeJSON(w, http.StatusOK, st)
}

// lines are xs as safe lines, never nil.
func lines(xs []string) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		out = append(out, line(x))
	}
	return out
}

// uiTail answers GET /ui/tail?conv=<id>: the conversation's last
// transcript lines (redacted, as the terminal UI's preview reads them).
func (s *Server) uiTail(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("conv")
	if id == "" || strings.ContainsAny(id, "/\\") || strings.HasPrefix(id, "-") || len(id) > 64 {
		jsonError(w, http.StatusBadRequest, "parameter conv: want a conversation id", view.WebAPIFix)
		return
	}
	t, err := s.d.Source.Transcript(r.Context(), id, 12)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		jsonError(w, http.StatusNotFound, view.Safe(err.Error()), view.FixAgents)
		return
	}
	if t.Lines == nil {
		t.Lines = []view.TailLine{}
	}
	writeJSON(w, http.StatusOK, t)
}

// uiChat answers GET /ui/chat?conv=<id>&before=<int>&n=<1..200>: one page
// of the conversation's whole history, oldest first (redacted).
func (s *Server) uiChat(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("conv")
	if id == "" || strings.ContainsAny(id, "/\\") || strings.HasPrefix(id, "-") || len(id) > 64 {
		jsonError(w, http.StatusBadRequest, "parameter conv: want a conversation id", view.WebAPIFix)
		return
	}
	n := view.DefaultChatMsgs
	if v := q.Get("n"); v != "" {
		x, err := strconv.Atoi(v)
		if err != nil || x < 1 || x > view.MaxChatMsgs {
			jsonError(w, http.StatusBadRequest, fmt.Sprintf("parameter n: want 1..%d", view.MaxChatMsgs), view.WebAPIFix)
			return
		}
		n = x
	}
	var before int64
	if v := q.Get("before"); v != "" {
		x, err := strconv.ParseInt(v, 10, 64)
		if err != nil || x < 0 {
			jsonError(w, http.StatusBadRequest, "parameter before: want an offset from a previous page", view.WebAPIFix)
			return
		}
		before = x
	}
	c, err := s.d.Source.Chat(r.Context(), id, before, n)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		jsonError(w, http.StatusNotFound, view.Safe(err.Error()), view.FixAgents)
		return
	}
	if c.Msgs == nil {
		c.Msgs = []view.ChatMsg{}
	}
	writeJSON(w, http.StatusOK, c)
}

// uiChanges answers GET /ui/changes?project=<id>: the files the project's
// work trees changed and their diffs (read-only git, capped, redacted).
func (s *Server) uiChanges(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("project")
	if err := view.CheckID(id); err != nil {
		jsonError(w, http.StatusBadRequest, "parameter project: want a project id", view.WebAPIFix)
		return
	}
	c, err := s.d.Source.Changes(r.Context(), id)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		jsonError(w, http.StatusNotFound, view.Safe(err.Error()), view.WebAPIFix)
		return
	}
	if c.Trees == nil {
		c.Trees = []view.ChangedTree{}
	}
	for i := range c.Trees {
		if c.Trees[i].Files == nil {
			c.Trees[i].Files = []view.ChangedFile{}
		}
	}
	writeJSON(w, http.StatusOK, c)
}

// uiJob is one command the app ran: its argv as a shell line, whether it
// ended, how, when, and its output (sanitised and redacted by the runner).
type uiJob struct {
	ID        int      `json:"id"`
	Command   string   `json:"command"`
	Started   int64    `json:"started"`
	Ended     int64    `json:"ended"`
	Done      bool     `json:"done"`
	Code      int      `json:"code"`
	Word      string   `json:"word"`
	Tone      string   `json:"tone"`
	Lines     []string `json:"lines"`
	Truncated bool     `json:"truncated"`
}

func (s *Server) uiJobOf(j *run.Job) uiJob {
	jv := s.jobViewOf(j)
	return uiJob{ID: j.ID, Command: jv.Command, Started: unixMs(j.Started), Ended: unixMs(j.Ended), Done: j.Done, Code: j.Code,
		Word: jv.Word, Tone: jv.Tone, Lines: lines(jv.Lines), Truncated: j.Truncated}
}

// uiJobs answers GET /ui/jobs: the last 20 commands, oldest first.
func (s *Server) uiJobs(w http.ResponseWriter, _ *http.Request) {
	out := []uiJob{}
	if s.d.Runner != nil {
		for _, j := range s.d.Runner.Jobs() {
			out = append(out, s.uiJobOf(j))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// uiHistory answers GET /ui/history: the last 50 recorded changes.
func (s *Server) uiHistory(w http.ResponseWriter, r *http.Request) {
	h, err := s.d.Source.History(r.Context(), 50)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		jsonError(w, http.StatusInternalServerError, view.Safe(err.Error()), view.FixHistory)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

// uiPreviewDoc is what the app shows before an action runs: the exact
// command, the preview (a read-only cairn command) and its output, why
// the web does not run it, and the digest the run must bring back.
type uiPreviewDoc struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Command    string   `json:"command"`
	PreviewCmd string   `json:"previewCmd,omitempty"`
	Preview    string   `json:"preview,omitempty"`
	Refuse     string   `json:"refuse,omitempty"`
	Digest     string   `json:"digest,omitempty"`
	ConfirmTyp string   `json:"confirmSlug,omitempty"`
	Missing    []string `json:"missing,omitempty"`
	Destroys   bool     `json:"destructive"`
}

// destructive are the actions the app asks about, naming the items:
// they hide, remove or rewrite something (archive, clean, undo, apply,
// finish).
var destructive = map[string]bool{view.ActionTodoRm: true, "agents.archive": true, view.ActionClean: true, "history.undo": true, "ws.apply": true,
	"ws.up": true, view.ActionFinish: true, view.ActionHooksInstall: true, view.ActionRestart: true, view.ActionRm: true, view.ActionPurge: true, view.ActionStop: true,
	view.ActionWindowRm: true, view.ActionProjectArchive: true}

// uiGate is actionGate for the app: a JSON refusal.
func (s *Server) uiGate(w http.ResponseWriter) bool {
	switch {
	case s.o.ReadOnly:
		jsonError(w, http.StatusForbidden, view.WebReadOnly, "")
		return false
	case s.d.Runner == nil:
		jsonError(w, http.StatusServiceUnavailable, view.WebNoRunner, "")
		return false
	}
	return true
}

// uiPreview answers GET /ui/action/{id}?…: the action's preview, as the
// classic preview page shows it; it changes nothing.
func (s *Server) uiPreview(w http.ResponseWriter, r *http.Request) {
	if !s.uiGate(w) {
		return
	}
	spec, ok := s.specOf(r.PathValue("id"))
	if !ok {
		jsonError(w, http.StatusBadRequest, view.WebUnknownAction, "")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		jsonError(w, http.StatusBadRequest, view.WebBadParam("query", "cannot be read"), "")
		return
	}
	ctx := r.Context()
	p, err := ValidateParams(ctx, spec, q, s.d.Source)
	var missing *MissingError
	switch {
	case errors.As(err, &missing):
		writeJSON(w, http.StatusOK, uiPreviewDoc{ID: spec.ID, Missing: missing.Names})
		return
	case err != nil:
		jsonError(w, http.StatusBadRequest, line(err.Error()), "")
		return
	}
	pr, err := s.preview(ctx, spec, p)
	if err != nil {
		if ctx.Err() == nil {
			s.errLog.Printf("action %s: %v", spec.ID, err)
			jsonError(w, http.StatusInternalServerError, view.WebServerError, "")
		}
		return
	}
	doc := uiPreviewDoc{ID: spec.ID, Label: line(pr.a.Label), Refuse: line(pr.refuse), Destroys: destructive[spec.ID]}
	if pr.refuse == "" {
		doc.Command = s.cairnLine(pr.argv)
		s.issue(previewKey(spec.ID, p, pr.digest))
		doc.Digest = pr.digest
		if pr.undo {
			doc.ConfirmTyp = spec.confirmLabel()
		}
	} else {
		doc.Command = ui.SafeText(pr.a.Command())
	}
	if pr.a.Preview != nil && pr.out != nil {
		doc.PreviewCmd = ui.SafeLine(s.cairnLine(pr.a.Preview))
		doc.Preview = pText(string(pr.out))
	}
	writeJSON(w, http.StatusOK, doc)
}

// uiRun answers POST /ui/action/{id} (the middleware checked read-only,
// Origin, Sec-Fetch-Site and the CSRF field): {"job": n} once it started.
func (s *Server) uiRun(w http.ResponseWriter, r *http.Request) {
	if !s.uiGate(w) {
		return
	}
	spec, ok := s.specOf(r.PathValue("id"))
	if !ok {
		jsonError(w, http.StatusBadRequest, view.WebUnknownAction, "")
		return
	}
	if r.URL.RawQuery != "" {
		jsonError(w, http.StatusBadRequest, view.WebBadParam("query", "an action takes its parameters from the form only"), "")
		return
	}
	job, aerr := s.startAction(r.Context(), spec, r.PostForm)
	if aerr != nil {
		if aerr.code != 0 {
			jsonError(w, aerr.code, aerr.msg, "")
		}
		return
	}
	writeJSON(w, http.StatusOK, s.uiJobOf(job))
}

// uiCancel answers POST /ui/jobs/{n}/cancel: SIGINT to a running job.
func (s *Server) uiCancel(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobOfPath(r.PathValue("n"))
	if !ok {
		jsonError(w, http.StatusNotFound, view.WebNotFound, "")
		return
	}
	if !j.Done {
		_ = s.d.Runner.CancelJob(j.ID)
	}
	writeJSON(w, http.StatusOK, struct {
		ID int `json:"id"`
	}{j.ID})
}

// uiAccount is one account as cairn account ls --json prints it.
type uiAccount struct {
	Tool     string   `json:"tool"`
	Name     string   `json:"name"`
	LoggedIn bool     `json:"logged_in"`
	Running  int      `json:"running"`
	Dir      string   `json:"dir"`
	Default  bool     `json:"default"`
	Projects []string `json:"projects"`
}

// accountsArgv is the read-only command the Accounts view shows.
var accountsArgv = []string{"account", "ls", "--json"}

// uiAccounts answers GET /ui/accounts: cairn account ls --json (the
// same binary, read-only), every string a safe line, with its command.
func (s *Server) uiAccounts(w http.ResponseWriter, r *http.Request) {
	if s.d.Runner == nil {
		jsonError(w, http.StatusServiceUnavailable, view.WebNoRunner, "")
		return
	}
	ctx := r.Context()
	out, code, err := s.d.Runner.Output(ctx, accountsArgv, previewLimit, previewTimeout)
	if ctx.Err() != nil {
		return
	}
	var as []uiAccount
	if err == nil && code == 0 {
		err = json.Unmarshal(out, &as)
	} else if err == nil {
		err = errors.New(line(string(out)))
	}
	if err != nil {
		jsonError(w, http.StatusBadGateway, "cairn "+view.QuoteArgv(accountsArgv)+": "+view.Safe(err.Error()), "cairn account ls")
		return
	}
	for i := range as {
		a := &as[i]
		a.Tool, a.Name, a.Dir, a.Projects = line(a.Tool), line(a.Name), line(a.Dir), lines(a.Projects)
	}
	writeJSON(w, http.StatusOK, struct {
		Command  string      `json:"command"`
		Accounts []uiAccount `json:"accounts"`
	}{s.cairnLine(accountsArgv), as})
}

// uiUsageWindow and uiUsageAccount are the usage cache as the page reads
// it: every string a safe line, times in Unix ms (0: unknown).
type uiUsageWindow struct {
	Label    string  `json:"label"`
	Percent  float64 `json:"percent"`
	ResetsAt int64   `json:"resets_at"`
}

type uiUsageAccount struct {
	Tool        string          `json:"tool"`
	Name        string          `json:"name"`
	Email       string          `json:"email"`
	Plan        string          `json:"plan"`
	State       string          `json:"state"`
	Note        string          `json:"note"`
	Stale       bool            `json:"stale"`
	FetchedAt   int64           `json:"fetched_at"`
	Windows     []uiUsageWindow `json:"windows"`
	Worst       float64         `json:"worst"`
	Running     int             `json:"running"`
	Waiting     int             `json:"waiting"`
	TokensToday int64           `json:"tokens_today"`
	Tokens7d    int64           `json:"tokens_7d"`
}

// uiUsage answers GET /ui/usage: the usage cache (no network, no
// credential: the cache holds none); an old cache, or ?refresh=1, asks
// the refresher for a new one, which a later read shows.
func (s *Server) uiUsage(w http.ResponseWriter, r *http.Request) {
	rep, ok := usage.Load(s.d.Dirs)
	now := time.Now
	if s.d.Now != nil {
		now = s.d.Now
	}
	if force := r.URL.Query().Get("refresh") == "1"; s.d.RefreshUsage != nil && (force || !ok || now().Sub(rep.UpdatedAt) > usage.MaxAge) {
		s.d.RefreshUsage(force)
	}
	as := make([]uiUsageAccount, 0, len(rep.Accounts))
	for _, a := range rep.Accounts {
		if s.remote {
			a.Email = "" // no address over a plain-HTTP remote listener
		}
		u := uiUsageAccount{Tool: line(a.Tool), Name: line(a.Name), Email: line(a.Email), Plan: line(a.Plan), State: line(a.State),
			Note: line(a.Note), Stale: a.Stale, FetchedAt: unixMs(a.FetchedAt), Windows: []uiUsageWindow{}, Worst: a.Worst(),
			Running: a.Running, Waiting: a.Waiting, TokensToday: a.TokensToday, Tokens7d: a.Tokens7d}
		for _, x := range a.Windows {
			u.Windows = append(u.Windows, uiUsageWindow{Label: line(x.Label), Percent: x.Percent, ResetsAt: unixMs(x.ResetsAt)})
		}
		as = append(as, u)
	}
	writeJSON(w, http.StatusOK, struct {
		UpdatedAt int64            `json:"updated_at"`
		Accounts  []uiUsageAccount `json:"accounts"`
	}{unixMs(rep.UpdatedAt), as})
}
