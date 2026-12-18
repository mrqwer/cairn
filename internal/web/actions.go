package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// Web actions (spec §6, §8.4). A page never sends an argv: it names an
// allowlisted action id and typed parameters, the server validates them
// (ValidateParams), builds the action as its screen does
// (view.WebAction) and runs only its WebArgv. GET /actions/{id} runs the
// action's Preview (a read-only cairn command) and shows it with a digest
// of its output; POST /actions/{id} runs the action only when the digest
// is that of a preview this server showed for exactly these parameters
// and of the preview as it is now. The CLI itself, with stdin /dev/null,
// refuses what it keeps to a terminal; WebDisabled and Refuse say so
// before anything runs.

// ActionSpec is an action the web runs: its id and parameters, and what
// its preview's output decides. NotUndoable reports a run that needs the
// task slug typed; Refuse, when it returns a sentence, replaces the run
// (the CLI keeps it to a terminal). The argv and the preview argv come
// from view.WebAction, never from here.
type ActionSpec struct {
	ID          string
	Params      []ParamSpec
	NotUndoable func(preview []byte) bool
	Refuse      func(preview []byte) string
	// ConfirmParam is the parameter a not-undoable run has typed back
	// ("" = task, the task slug); Force adds --force to such a run (a
	// project stop whose preview names unsaved work or this server's own
	// session).
	ConfirmParam string
	Force        bool
}

// confirmParam is the parameter spec's not-undoable run has typed.
func (spec ActionSpec) confirmParam() string {
	if spec.ConfirmParam == "" {
		return "task"
	}
	return spec.ConfirmParam
}

// confirmLabel labels the field it is typed in.
func (spec ActionSpec) confirmLabel() string {
	if spec.confirmParam() == "project" {
		return view.WebConfirmProject
	}
	return view.WebConfirmSlug
}

// Choices of the parameters that pick a flag: the flag without its "--".
var (
	checkoutChoices = flagWords(view.Isolations)
	finishChoices   = flagWords(view.FinishModes)
)

func flagWords(flags []string) []string {
	out := make([]string, len(flags))
	for i, f := range flags {
		out[i] = strings.TrimPrefix(f, "--")
	}
	return out
}

// Allowlist is every action cairn web runs: exactly those whose Web mode
// is confirm (spec §5). There is no trust, adopt, prune, sudo or restore,
// and --force only on a project stop with the project id typed. A new task's tool choices are the server's (Deps.Tools).
var Allowlist = map[string]ActionSpec{
	"ws.up":    {ID: "ws.up"},
	"ws.apply": {ID: "ws.apply", Params: []ParamSpec{{Name: "project", Kind: ParamProject}, revParam}},
	"ws.keep":  {ID: "ws.keep", Params: []ParamSpec{{Name: "project", Kind: ParamProject}, revParam}},
	view.ActionNewTask: {ID: view.ActionNewTask, Params: []ParamSpec{{Name: "title", Kind: ParamTitle},
		{Name: "project", Kind: ParamProject}, {Name: "tool", Kind: ParamChoice},
		{Name: "checkout", Kind: ParamChoice, Choices: checkoutChoices}}},
	"agents.resume": {ID: "agents.resume", Params: []ParamSpec{{Name: "conv", Kind: ParamConv}}},
	view.ActionFinish: {ID: view.ActionFinish, Params: []ParamSpec{{Name: "task", Kind: ParamTask},
		{Name: "mode", Kind: ParamChoice, Choices: finishChoices}}, NotUndoable: finishNotUndoable, Refuse: finishRefuse},
	"agents.archive": {ID: "agents.archive", Params: []ParamSpec{{Name: "conv", Kind: ParamConv, Optional: true},
		{Name: "convs", Kind: ParamConvs, Optional: true}, revParam}},
	"history.undo": {ID: "history.undo", Params: []ParamSpec{{Name: "event", Kind: ParamEvent}}},
	// The home and triage actions (the terminal UI's keys).
	view.ActionRename:    {ID: view.ActionRename, Params: []ParamSpec{{Name: "conv", Kind: ParamConv}, {Name: "name", Kind: ParamTitle}, revParam}},
	view.ActionMove:      {ID: view.ActionMove, Params: []ParamSpec{convsParam, {Name: "project", Kind: ParamProject, None: true}, revParam}},
	view.ActionImportant: {ID: view.ActionImportant, Params: []ParamSpec{convsParam, revParam}},
	view.ActionOpen:      {ID: view.ActionOpen, Params: []ParamSpec{convsParam, revParam}},
	view.ActionUnarchive: {ID: view.ActionUnarchive, Params: []ParamSpec{convsParam, revParam}},
	// A reply types one line into a conversation waiting in its pane.
	view.ActionReply:        {ID: view.ActionReply, Params: []ParamSpec{{Name: "conv", Kind: ParamConv}, {Name: "text", Kind: ParamTitle}}},
	view.ActionNewConv:      {ID: view.ActionNewConv, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, {Name: "tool", Kind: ParamChoice}}},
	view.ActionSwitch:       {ID: view.ActionSwitch, Params: []ParamSpec{{Name: "conv", Kind: ParamConv}, {Name: "account", Kind: ParamSlug}, revParam}},
	view.ActionAccountAdd:   {ID: view.ActionAccountAdd, Params: []ParamSpec{{Name: "tool", Kind: ParamChoice}, {Name: "account", Kind: ParamSlug}}},
	view.ActionAccountLogin: {ID: view.ActionAccountLogin, Params: []ParamSpec{{Name: "tool", Kind: ParamChoice}, {Name: "account", Kind: ParamSlug}}},
	view.ActionAccountDefault: {ID: view.ActionAccountDefault, Params: []ParamSpec{{Name: "tool", Kind: ParamChoice}, {Name: "account", Kind: ParamSlug},
		{Name: "project", Kind: ParamProject, Optional: true}, revParam}},
	"ws.open":         {ID: "ws.open", Params: []ParamSpec{{Name: "project", Kind: ParamProject}}},
	"ws.plan":         {ID: "ws.plan", Params: []ParamSpec{{Name: "project", Kind: ParamProject}}},
	"ws.edit":         {ID: "ws.edit", Params: []ParamSpec{{Name: "project", Kind: ParamProject}}},
	view.ActionNote:   {ID: view.ActionNote, Params: []ParamSpec{{Name: "project", Kind: ParamProject}}},
	view.ActionClean:  {ID: view.ActionClean, Params: []ParamSpec{{Name: "project", Kind: ParamProject, None: true, Optional: true}}},
	view.ActionDoctor: {ID: view.ActionDoctor},
	// The project board (cairn todo).
	view.ActionTodoAdd:    {ID: view.ActionTodoAdd, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, {Name: "title", Kind: ParamTitle}}},
	view.ActionTodoEdit:   {ID: view.ActionTodoEdit, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, todoParam, {Name: "title", Kind: ParamTitle}}},
	view.ActionTodoStart:  {ID: view.ActionTodoStart, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, todoParam}},
	view.ActionTodoDone:   {ID: view.ActionTodoDone, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, todoParam}},
	view.ActionTodoReopen: {ID: view.ActionTodoReopen, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, todoParam}},
	view.ActionTodoRm:     {ID: view.ActionTodoRm, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, todoParam}},
	// The control surface (spec v4): a conversation's restart and delete,
	// a project's windows, session, name and archive.
	view.ActionRestart: {ID: view.ActionRestart, Params: []ParamSpec{{Name: "conv", Kind: ParamConv}}},
	view.ActionRm:      {ID: view.ActionRm, Params: []ParamSpec{{Name: "conv", Kind: ParamConv}, revParam}},
	view.ActionPurge:   {ID: view.ActionPurge, Params: []ParamSpec{{Name: "conv", Kind: ParamConv}}},
	view.ActionStop: {ID: view.ActionStop, Params: []ParamSpec{{Name: "project", Kind: ParamProject}},
		NotUndoable: view.StopRisky, ConfirmParam: "project", Force: true},
	view.ActionWindowAdd:      {ID: view.ActionWindowAdd, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, {Name: "name", Kind: ParamSlug}}},
	view.ActionWindowRm:       {ID: view.ActionWindowRm, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, {Name: "window", Kind: ParamSlug}}},
	view.ActionWindowRename:   {ID: view.ActionWindowRename, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, {Name: "window", Kind: ParamSlug}, {Name: "name", Kind: ParamSlug}}},
	view.ActionProjectRename:  {ID: view.ActionProjectRename, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, {Name: "name", Kind: ParamSlug}}},
	view.ActionProjectArchive: {ID: view.ActionProjectArchive, Params: []ParamSpec{{Name: "project", Kind: ParamProject}, revParam}},
	view.ActionHooksInstall: {ID: view.ActionHooksInstall, Params: []ParamSpec{{Name: "tool", Kind: ParamChoice, Choices: []string{"claude", "codex"}},
		{Name: "account", Kind: ParamSlug, Optional: true}}},
}

// todoParam is a board task's id (the command checks that it exists).
var todoParam = ParamSpec{Name: "id", Kind: ParamSlug}

// convsParam is the conversations a bulk action acts on.
var convsParam = ParamSpec{Name: "convs", Kind: ParamConvs}

// revParam is the revisions the page showed of the items an action
// changes (spec §5): the action passes them with --expect-rev and exits 3
// when one changed since (view.WebAction).
var revParam = ParamSpec{Name: "rev", Kind: ParamRev, Optional: true}

// finishNotUndoable: any step of the finish cannot be undone.
func finishNotUndoable(preview []byte) bool {
	var fp view.FinishPreviewJSON
	if json.Unmarshal(preview, &fp) != nil {
		return true
	}
	return slices.ContainsFunc(fp.Steps, func(s view.FinishStepJSON) bool { return s.NotUndoable })
}

// finishRefuse: a finish that would lose work (needs --force) or is
// blocked runs on a terminal only. A preview that is not a finish
// preview refuses too.
func finishRefuse(preview []byte) string {
	var fp view.FinishPreviewJSON
	if json.Unmarshal(preview, &fp) != nil || fp.Slug == "" {
		return view.WebPreviewFailed
	}
	if fp.NeedsForce || len(fp.Loss) > 0 || len(fp.Blocked) > 0 {
		return view.WebFinishRefused(pLine(fp.Slug), pLine(fp.Mode))
	}
	return ""
}

// Preview bounds (spec §9): the output kept and how long it may take.
const (
	previewLimit   = 1 << 20
	previewTimeout = 30 * time.Second
	// previewTTL is how long a shown preview can be confirmed;
	// maxPreviews bounds how many are remembered (the oldest go first).
	previewTTL  = 15 * time.Minute
	maxPreviews = 64
)

// specOf is the allowlisted action id with this server's tool choices.
func (s *Server) specOf(id string) (ActionSpec, bool) {
	spec, ok := Allowlist[id]
	if !ok {
		return ActionSpec{}, false
	}
	spec.Params = slices.Clone(spec.Params)
	for i, ps := range spec.Params {
		if ps.Name == "tool" {
			spec.Params[i].Choices = slices.Clone(s.d.Tools)
		}
	}
	return spec, true
}

// previewKey names one shown preview: the action, its parameters in
// sorted order (url.Values.Encode sorts, so the order of a query never
// matters) and the digest of what it showed.
func previewKey(id string, p map[string]string, digest string) string {
	v := url.Values{}
	for k, x := range p {
		v.Set(k, x)
	}
	return id + "\x00" + v.Encode() + "\x00" + digest
}

// issue remembers a shown preview.
func (s *Server) issue(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.d.Now()
	for k, exp := range s.previews {
		if now.After(exp) {
			delete(s.previews, k)
		}
	}
	for len(s.previews) >= maxPreviews {
		var oldest string
		for k, exp := range s.previews {
			if oldest == "" || exp.Before(s.previews[oldest]) {
				oldest = k
			}
		}
		delete(s.previews, oldest)
	}
	s.previews[key] = now.Add(previewTTL)
}

// shown reports a preview this server showed and has not run yet; take
// also forgets it (true once).
func (s *Server) shown(key string, take bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.previews[key]
	if !ok || s.d.Now().After(exp) {
		delete(s.previews, key)
		return false
	}
	if take {
		delete(s.previews, key)
	}
	return true
}

// previewed is an action built from its parameters with its preview run.
type previewed struct {
	a      view.Action
	argv   []string // what runs: WebArgv
	out    []byte   // the preview's output, sanitised and redacted
	failed bool     // the preview did not exit 0 (out says why)
	digest string   // sha256 hex of out
	refuse string   // why it does not run from the web ("" = it runs)
	undo   bool     // not undoable: the task slug (or project id) must be typed
}

// preview builds action spec from p and runs its preview. The digest is
// over the output exactly as the runner returns it: escape sequences
// removed and secrets redacted (Runner.Output), the form the page shows.
// An action without a preview is digested over its command line. An
// action WebArgv refuses (Disabled, WebDisabled) runs no preview.
func (s *Server) preview(ctx context.Context, spec ActionSpec, p map[string]string) (previewed, error) {
	a, err := view.WebAction(ctx, s.d.Source, spec.ID, p)
	if err != nil {
		return previewed{}, err
	}
	pr := previewed{a: a, argv: a.WebArgv()}
	if pr.argv == nil {
		pr.refuse = a.Disabled
		if pr.refuse == "" {
			pr.refuse = a.WebDisabled
		}
		return pr, nil
	}
	if a.Preview == nil {
		pr.out = []byte("cairn " + view.QuoteArgv(pr.argv) + "\n")
	} else {
		out, code, err := s.d.Runner.Output(ctx, a.Preview, previewLimit, previewTimeout)
		if ctx.Err() != nil {
			return previewed{}, ctx.Err()
		}
		pr.out = out
		switch {
		case err != nil:
			pr.failed, pr.refuse = true, ui.SafeLine(err.Error())
		case code != 0:
			pr.failed, pr.refuse = true, view.WebPreviewFailed
		case spec.Refuse != nil:
			pr.refuse = spec.Refuse(out)
		}
		pr.undo = spec.NotUndoable != nil && spec.NotUndoable(out)
		if pr.undo && spec.Force && pr.refuse == "" {
			pr.argv = append(slices.Clone(pr.argv), "--force")
		}
	}
	sum := sha256.Sum256(pr.out)
	pr.digest = hex.EncodeToString(sum[:])
	return pr, nil
}

// actionGate answers what refuses every action on this server: read-only
// (403) and no runner (503). It reports whether the request may go on.
func (s *Server) actionGate(w http.ResponseWriter) bool {
	switch {
	case s.o.ReadOnly:
		s.errorPage(w, http.StatusForbidden, view.WebReadOnly)
		return false
	case s.d.Runner == nil:
		s.errorPage(w, http.StatusServiceUnavailable, view.WebNoRunner)
		return false
	}
	return true
}

// actionPage answers GET /actions/{id}?…: the preview page, or the form
// that completes the action's parameters. It changes nothing: the preview
// is a read-only command.
func (s *Server) actionPage(w http.ResponseWriter, r *http.Request) {
	if !s.actionGate(w) {
		return
	}
	spec, ok := s.specOf(r.PathValue("id"))
	if !ok {
		s.errorPage(w, http.StatusBadRequest, view.WebUnknownAction)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		s.errorPage(w, http.StatusBadRequest, view.WebBadParam("query", "cannot be read"))
		return
	}
	ctx := r.Context()
	p, err := ValidateParams(ctx, spec, q, s.d.Source)
	var missing *MissingError
	switch {
	case errors.As(err, &missing):
		pv, ferr := s.formOf(ctx, spec, p, missing.Names)
		if ferr != nil {
			s.actionFailed(w, r, ferr)
			return
		}
		s.writeAction(w, r, http.StatusOK, pv)
		return
	case err != nil:
		s.errorPage(w, http.StatusBadRequest, line(err.Error()))
		return
	}
	pr, err := s.preview(ctx, spec, p)
	if err != nil {
		s.actionFailed(w, r, err)
		return
	}
	pv := previewOf(spec, pr, p)
	if pr.refuse == "" {
		s.issue(previewKey(spec.ID, p, pr.digest))
		pv.Action = "/actions/" + spec.ID
		pv.Hidden = []hiddenField{{csrfField, s.csrf}, {"digest", pr.digest}}
		for _, k := range sortedKeys(p) {
			pv.Hidden = append(pv.Hidden, hiddenField{k, p[k]})
		}
		if pr.undo {
			pv.Confirm = spec.confirmLabel()
		}
	}
	s.writeAction(w, r, http.StatusOK, pv)
}

// actionRun answers POST /actions/{id} (the middleware checked read-only,
// Origin, Sec-Fetch-Site and the CSRF field): the action runs as a job
// when its parameters are valid, its preview was shown for them and is
// still what it shows now, it is not refused, and a not-undoable run has
// the task slug typed. Then 303 to the job.
func (s *Server) actionRun(w http.ResponseWriter, r *http.Request) {
	if !s.actionGate(w) {
		return
	}
	spec, ok := s.specOf(r.PathValue("id"))
	if !ok {
		s.errorPage(w, http.StatusBadRequest, view.WebUnknownAction)
		return
	}
	if r.URL.RawQuery != "" {
		s.errorPage(w, http.StatusBadRequest, view.WebBadParam("query", "an action takes its parameters from the form only"))
		return
	}
	job, aerr := s.startAction(r.Context(), spec, r.PostForm)
	if aerr != nil {
		if aerr.code == 0 { // the request ended
			return
		}
		s.errorPage(w, aerr.code, aerr.msg)
		return
	}
	http.Redirect(w, r, "/jobs/"+strconv.Itoa(job.ID), http.StatusSeeOther)
}

// actionErr is why an action did not run: the status and the sentence
// (code 0: the request ended, nothing to answer).
type actionErr struct {
	code int
	msg  string
}

// startAction runs action spec as a job when its parameters (the form,
// with the csrf field, the preview's digest and the slug confirmation)
// are valid, its preview was shown for them and is still what it shows
// now, it is not refused, and a not-undoable run has the task slug typed.
func (s *Server) startAction(ctx context.Context, spec ActionSpec, post url.Values) (*run.Job, *actionErr) {
	form := url.Values{}
	for k, vs := range post {
		form[k] = slices.Clone(vs)
	}
	digest, confirm := form["digest"], form["confirm"]
	delete(form, csrfField)
	delete(form, "digest")
	delete(form, "confirm")
	if len(digest) > 1 || len(confirm) > 1 {
		return nil, &actionErr{http.StatusBadRequest, view.WebBadParam("digest", "given more than once")}
	}
	p, err := ValidateParams(ctx, spec, form, s.d.Source)
	if err != nil {
		return nil, &actionErr{http.StatusBadRequest, line(err.Error())}
	}
	a, err := view.WebAction(ctx, s.d.Source, spec.ID, p)
	if err != nil {
		return nil, s.failedErr(ctx, spec.ID, err)
	}
	if a.WebArgv() == nil { // refused whatever the preview says
		why := a.Disabled
		if why == "" {
			why = a.WebDisabled
		}
		return nil, &actionErr{http.StatusConflict, line(why)}
	}
	// Busy first: the preview stays usable and no child runs for nothing.
	if err := s.d.Runner.Busy(); err != nil {
		return nil, &actionErr{http.StatusConflict, line(err.Error())}
	}
	if len(digest) != 1 || !s.shown(previewKey(spec.ID, p, digest[0]), false) {
		return nil, &actionErr{http.StatusConflict, view.WebPlanChanged}
	}
	pr, err := s.preview(ctx, spec, p)
	if err != nil {
		return nil, s.failedErr(ctx, spec.ID, err)
	}
	switch {
	case pr.refuse != "":
		return nil, &actionErr{http.StatusConflict, line(pr.refuse)}
	case pr.digest != digest[0]:
		return nil, &actionErr{http.StatusConflict, view.WebPlanChanged}
	case pr.undo && (len(confirm) != 1 || confirm[0] != p[spec.confirmParam()]):
		return nil, &actionErr{http.StatusBadRequest, view.WebConfirmWrong}
	}
	// Once: a second confirmation of the same preview (a replay, a double
	// submit) needs the preview shown again.
	if !s.shown(previewKey(spec.ID, p, digest[0]), true) {
		return nil, &actionErr{http.StatusConflict, view.WebPlanChanged}
	}
	job, err := s.d.Runner.Start(s.jobCtx, pr.argv)
	switch {
	case errors.Is(err, run.ErrBusy), errors.Is(err, run.ErrBinaryChanged):
		return nil, &actionErr{http.StatusConflict, line(err.Error())}
	case err != nil:
		s.errLog.Printf("action %s: %v", spec.ID, err)
		return nil, &actionErr{http.StatusInternalServerError, view.WebServerError}
	}
	return job, nil
}

// failedErr is a load that failed: nothing when the request ended, else
// 500 (logged).
func (s *Server) failedErr(ctx context.Context, id string, err error) *actionErr {
	if ctx.Err() != nil {
		return &actionErr{}
	}
	s.errLog.Printf("action %s: %v", id, err)
	return &actionErr{http.StatusInternalServerError, view.WebServerError}
}

// actionFailed answers a load that failed: nothing when the request
// ended, else 500 (logged).
func (s *Server) actionFailed(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	s.errLog.Printf("action %s: %v", r.PathValue("id"), err)
	s.errorPage(w, http.StatusInternalServerError, view.WebServerError)
}

func sortedKeys(p map[string]string) []string {
	ks := make([]string, 0, len(p))
	for k := range p {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// writeAction writes the page of an action (its preview or its form).
func (s *Server) writeAction(w http.ResponseWriter, r *http.Request, code int, pv previewView) {
	md := mainData{W: frameWords, Preview: &pv}
	in := s.nowInputs(r.Context())
	md.Now = s.nowOf(&in, true)
	var buf bytes.Buffer
	if err := pageTmpl.ExecuteTemplate(&buf, "layout", s.frame("", pv.Title, md)); err != nil {
		s.errLog.Printf("action page: %v", err)
		s.errorPage(w, http.StatusInternalServerError, view.WebServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(buf.Bytes())
}

// The pages of an action: its preview (with the confirm form, or why it
// does not run here) or the form that completes its parameters. Layout
// only: words come from view, data strings pass ui.SafeLine/SafeText.

type hiddenField struct{ Name, Value string }

// fieldInput is one field of a completing form: a line of text or a
// choice.
type fieldInput struct {
	Label, Name string
	Text        bool
	Options     []string
}

type formFields struct {
	Action, Submit, Label string
	Fields                []fieldInput
	Hidden                []hiddenField
}

type previewItem struct {
	Text string
	Pill *pillView
}

type previewSection struct {
	Title string
	Items []previewItem
	Code  string
}

type previewView struct {
	Title, Back, BackLabel string
	RunsLabel, Command     string
	PreviewLabel           string
	PreviewCmd             string
	Sections               []previewSection
	Refuse                 string
	Action                 string // the confirm form's POST target; "" = no run
	Hidden                 []hiddenField
	Confirm                string // the slug field's label, when not undoable
	Run                    string
	Copy, Copied           string
	Form                   *formFields
}

// backOf is the screen an action belongs to, with its detail.
func backOf(id string, p map[string]string) string {
	switch {
	case id == "ws.apply" || id == "ws.keep":
		return screenPath(view.ScreenWorkspaces, p["project"], nil)
	case strings.HasPrefix(id, "project."):
		return screenPath(view.ScreenWorkspaces, p["project"], nil)
	case strings.HasPrefix(id, "ws."):
		return screenPath(view.ScreenWorkspaces, "", nil)
	case strings.HasPrefix(id, "history."):
		return screenPath(view.ScreenHistory, p["event"], nil)
	}
	return screenPath(view.ScreenTasks, "", nil)
}

// previewOf is the page of a previewed action: what runs (or, refused,
// the command to run in a terminal), the preview rendered, and why it
// does not run here when it does not.
func previewOf(spec ActionSpec, pr previewed, p map[string]string) previewView {
	pv := previewView{Title: line(pr.a.Label), Back: backOf(spec.ID, p), BackLabel: view.WebBack, RunsLabel: view.WebRunsCommand,
		Refuse: line(pr.refuse), Run: view.WebRunConfirm, Copy: view.WebCopy, Copied: view.WebCopied}
	if pr.refuse == "" {
		pv.Command = ui.SafeText("cairn " + view.QuoteArgv(pr.argv))
	} else {
		pv.Command = ui.SafeText(pr.a.Command())
	}
	if pr.a.Preview != nil && pr.out != nil {
		pv.PreviewLabel, pv.PreviewCmd = view.WebPreviewOf, ui.SafeLine("cairn "+view.QuoteArgv(pr.a.Preview))
		pv.Sections = previewSections(spec.ID, pr.out, pr.failed)
	}
	return pv
}

// pLine and pText are a string decoded from a preview's JSON as a page
// shows it. The raw output was sanitised and redacted (Runner.Output),
// but a JSON escape (\u001b) is plain text there: a token split by one
// survives, and removing the decoded escape would join it again. So
// each decoded string is sanitised, then redacted again.
func pLine(s string) string { return index.Redact(ui.SafeLine(s)) }
func pText(s string) string { return index.Redact(ui.SafeText(s)) }

// previewSections renders a preview's JSON: plan ops, finish steps (not-undoable ones marked crit) and lists, an event's
// diffs. Output that is not the JSON expected is shown as text.
func previewSections(id string, out []byte, failed bool) []previewSection {
	raw := []previewSection{{Code: pText(string(out))}}
	if failed {
		return raw
	}
	list := func(title string, xs []string) []previewSection {
		if len(xs) == 0 {
			return nil
		}
		sec := previewSection{Title: title}
		for _, x := range xs {
			sec.Items = append(sec.Items, previewItem{Text: pLine(x)})
		}
		return []previewSection{sec}
	}
	switch id {
	case "ws.up", "ws.apply":
		var pj view.PlanJSON
		if json.Unmarshal(out, &pj) != nil {
			return raw
		}
		sec := previewSection{}
		for _, op := range pj.Ops {
			sec.Items = append(sec.Items, previewItem{Text: pLine(op.Kind + "  " + op.Detail)})
		}
		if len(sec.Items) == 0 {
			sec.Items = []previewItem{{Text: view.PlanEmpty}}
		}
		out := []previewSection{sec}
		for _, le := range pj.LoadErrors {
			out = append(out, previewSection{Items: []previewItem{{Text: pLine(le.File + ": " + le.Error)}}})
		}
		return out
	case view.ActionFinish:
		var fp view.FinishPreviewJSON
		if json.Unmarshal(out, &fp) != nil {
			return raw
		}
		steps := previewSection{}
		for _, st := range fp.Steps {
			it := previewItem{Text: pLine(st.Text)}
			if st.NotUndoable {
				it.Pill = &pillView{Text: view.WebNotUndoable, Tone: string(view.ToneCrit)}
			}
			steps.Items = append(steps.Items, it)
		}
		secs := []previewSection{steps}
		secs = append(secs, list(view.WebLoss, fp.Loss)...)
		secs = append(secs, list(view.WebBlocked, fp.Blocked)...)
		secs = append(secs, list(view.WebUnmerged, fp.Unmerged)...)
		secs = append(secs, list(view.WebUnpushed, fp.Unpushed)...)
		return append(secs, list(view.WebChangedFiles, fp.ChangedFiles)...)
	case "history.undo":
		var sh view.HistoryShowJSON
		if json.Unmarshal(out, &sh) != nil {
			return raw
		}
		secs := []previewSection{{Items: []previewItem{{Text: pLine(sh.Summary)}}}}
		for _, f := range sh.Files {
			secs = append(secs, previewSection{Title: pLine(f.Path), Code: pText(f.Diff)})
		}
		return secs
	}
	return raw
}

// formOf is the page that asks for the parameters missing from p (the
// new task's title, project, tool and checkout; the finish mode): a GET
// form back to the preview, so nothing runs from it.
func (s *Server) formOf(ctx context.Context, spec ActionSpec, p map[string]string, missing []string) (previewView, error) {
	a, err := view.WebAction(ctx, s.d.Source, spec.ID, p)
	if err != nil {
		return previewView{}, err
	}
	pv := previewView{Title: line(a.Label), Back: backOf(spec.ID, p), BackLabel: view.WebBack}
	f := &formFields{Action: "/actions/" + spec.ID, Submit: view.WebPreviewButton, Label: view.WebFillIn}
	for _, ps := range spec.Params {
		if v, ok := p[ps.Name]; ok {
			f.Hidden = append(f.Hidden, hiddenField{ps.Name, v})
			continue
		}
		if !slices.Contains(missing, ps.Name) {
			continue
		}
		fi := fieldInput{Name: ps.Name, Label: fieldLabel(ps.Name)}
		switch ps.Kind {
		case ParamChoice:
			fi.Options = ps.Choices
		case ParamProject:
			d, err := s.d.Source.Workspace(ctx)
			if err != nil {
				return previewView{}, err
			}
			if d.WS != nil {
				for _, pj := range d.WS.Projects {
					if pj.Status == workspace.StatusActive {
						fi.Options = append(fi.Options, line(pj.ID))
					}
				}
			}
		default:
			fi.Text = true
		}
		f.Fields = append(f.Fields, fi)
	}
	pv.Form = f
	return pv, nil
}

// fieldLabel is the label of a parameter in a form, as the terminal UI's
// forms say it.
func fieldLabel(name string) string {
	switch name {
	case "title":
		return view.FieldTitle
	case "project":
		return view.FieldProject
	case "tool":
		return view.FieldTool
	case "checkout":
		return view.FieldCheckout
	case "mode":
		return view.FieldFinishMode
	case "name":
		return view.FieldName
	case "window":
		return view.FieldWindow
	}
	return name
}

// runHref is the preview page of a when the web runs it (allowlisted, not
// refused), with its parameters read back from its argv as the screens
// build it; "" otherwise. The new task and the finish mode are asked by
// the page's form.
func runHref(a view.Action) string {
	if _, ok := Allowlist[a.ID]; !ok || a.WebArgv() == nil {
		return ""
	}
	last := func() string { return a.Argv[len(a.Argv)-1] }
	q := url.Values{}
	switch a.ID {
	case "ws.apply":
		q.Set("project", last())
	case "ws.keep":
		q.Set("project", a.Argv[len(a.Argv)-2])
	case "agents.resume", "agents.archive":
		q.Set("conv", last())
	case view.ActionFinish:
		if len(a.Argv) < 3 {
			return ""
		}
		q.Set("task", a.Argv[2])
	case "history.undo":
		q.Set("event", last())
	}
	if len(a.Rev) > 0 { // what the screen showed: a change since is a conflict
		q.Set("rev", strings.Join(a.Rev, ","))
	}
	if len(q) == 0 {
		return "/actions/" + a.ID
	}
	return "/actions/" + a.ID + "?" + q.Encode()
}
