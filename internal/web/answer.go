package web

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"

	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/run"
)

// Answering a permission prompt from the app (spec v3 §3.2, §8.1), as the
// terminal UI does it: POST /ui/prompt reads the prompt with the CLI
// (cairn agent approve|deny <id> --json, the action's Preview) and
// remembers the argv it printed; POST /ui/answer runs exactly that argv
// once, after the page asked, naming the conversation and the command.
// The web never sends keys itself, never builds a token, and offers no
// approve the CLI does not print. Both are writes: read-only, Origin,
// Sec-Fetch-Site and the CSRF field are checked by the middleware. POST
// /ui/seen sets a read mark (Needs you's finished turns).

// promptSpec is the parameters of a prompt read, an answer and a read mark
// (verb: approve or deny; a read mark takes conv only).
var promptSpec = ActionSpec{ID: "agents.prompt", Params: []ParamSpec{{Name: "conv", Kind: ParamConv},
	{Name: "verb", Kind: ParamChoice, Choices: []string{"approve", "deny"}}}}

// promptTokenRE is the spelling of a --prompt token (approval.Token, a nonce).
var promptTokenRE = regexp.MustCompile(`^[0-9a-f]{16,64}$`)

// answerIDs are the view actions of the verbs.
var answerIDs = map[string]string{"approve": view.ActionApprove, "deny": view.ActionDeny}

// uiPromptDoc is a prompt read: what the page asks about before it
// answers. Runs is the exact command the answer runs.
type uiPromptDoc struct {
	Conv    string `json:"conv"`
	Verb    string `json:"verb"`
	Label   string `json:"label"`
	Tool    string `json:"tool"`
	Project string `json:"project"`
	Command string `json:"command"`
	Runs    string `json:"runs"`
	Prompt  string `json:"prompt"`
}

// answerKey names a prompt read the page may answer once.
func answerKey(verb, conv, token string) string {
	return "answer\x00" + verb + "\x00" + conv + "\x00" + token
}

// formOf is the POST form without the CSRF field, each value copied.
func formOf(r *http.Request) url.Values {
	form := url.Values{}
	for k, vs := range r.PostForm {
		form[k] = slices.Clone(vs)
	}
	delete(form, csrfField)
	return form
}

// uiPrompt answers POST /ui/prompt (conv, verb): the prompt the
// conversation shows, read and checked by the CLI, or 409 with why there
// is nothing to answer (the CLI's reason, view.ApproveOff when it offers
// deny only).
func (s *Server) uiPrompt(w http.ResponseWriter, r *http.Request) {
	if !s.uiGate(w) {
		return
	}
	ctx := r.Context()
	p, err := ValidateParams(ctx, promptSpec, formOf(r), s.d.Source)
	if err != nil {
		jsonError(w, http.StatusBadRequest, line(err.Error()), "")
		return
	}
	id := answerIDs[p["verb"]]
	c, ok, err := view.FindHomeConv(ctx, s.d.Source, p["conv"])
	if err != nil {
		if ctx.Err() == nil {
			s.errLog.Printf("prompt: %v", err)
			jsonError(w, http.StatusInternalServerError, view.WebServerError, "")
		}
		return
	}
	var a *view.Action
	for _, x := range view.AnswerActions(c) {
		if ok && x.ID == id {
			a = &x
		}
	}
	if a == nil {
		jsonError(w, http.StatusConflict, view.PromptGone, "")
		return
	}
	out, code, err := s.d.Runner.Output(ctx, a.Preview, previewLimit, previewTimeout)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		jsonError(w, http.StatusConflict, line(err.Error()), "")
		return
	}
	pr, why := view.ReadPrompt(out, code, c.ID, id)
	if why == "" && !promptTokenRE.MatchString(pr.Token) {
		why = view.PromptGone
	}
	if why != "" {
		jsonError(w, http.StatusConflict, pLine(why), "")
		return
	}
	s.issue(answerKey(p["verb"], c.ID, pr.Token))
	writeJSON(w, http.StatusOK, uiPromptDoc{Conv: c.ID, Verb: p["verb"], Label: line(c.Label), Tool: line(view.ToolAt(c)), Project: line(c.Project),
		Command: pLine(pr.Command), Runs: s.cairnLine(pr.Argv[1:]), Prompt: pr.Token})
}

// uiAnswer answers POST /ui/answer (conv, verb, prompt): the answer a
// prompt read printed runs as a job, once; a prompt this server did not
// read, or answered already, is 409 and runs nothing. The CLI checks the
// pane again before it sends a key (exit 3 when the prompt changed).
func (s *Server) uiAnswer(w http.ResponseWriter, r *http.Request) {
	if !s.uiGate(w) {
		return
	}
	ctx := r.Context()
	form := formOf(r)
	token := form["prompt"]
	delete(form, "prompt")
	if len(token) != 1 || !promptTokenRE.MatchString(token[0]) {
		jsonError(w, http.StatusBadRequest, view.WebBadParam("prompt", "want the token the prompt read gave"), "")
		return
	}
	p, err := ValidateParams(ctx, promptSpec, form, s.d.Source)
	if err != nil {
		jsonError(w, http.StatusBadRequest, line(err.Error()), "")
		return
	}
	// Busy first: the read stays usable and nothing runs for nothing.
	if err := s.d.Runner.Busy(); err != nil {
		jsonError(w, http.StatusConflict, line(err.Error()), "")
		return
	}
	if !s.shown(answerKey(p["verb"], p["conv"], token[0]), true) {
		jsonError(w, http.StatusConflict, view.WebPromptUnread, "")
		return
	}
	job, err := s.d.Runner.Start(s.jobCtx, []string{"agent", p["verb"], p["conv"], "--prompt", token[0]})
	switch {
	case errors.Is(err, run.ErrBusy), errors.Is(err, run.ErrBinaryChanged):
		jsonError(w, http.StatusConflict, line(err.Error()), "")
		return
	case err != nil:
		s.errLog.Printf("answer: %v", err)
		jsonError(w, http.StatusInternalServerError, view.WebServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, s.uiJobOf(job))
}

// uiSeen answers POST /ui/seen (conv): the conversation's read mark is
// now (a finished turn leaves Needs you).
func (s *Server) uiSeen(w http.ResponseWriter, r *http.Request) {
	if s.o.ReadOnly {
		jsonError(w, http.StatusForbidden, view.WebReadOnly, "")
		return
	}
	spec := ActionSpec{ID: "agents.seen", Params: promptSpec.Params[:1]}
	p, err := ValidateParams(r.Context(), spec, formOf(r), s.d.Source)
	if err != nil {
		jsonError(w, http.StatusBadRequest, line(err.Error()), "")
		return
	}
	if err := s.d.Source.MarkSeen(r.Context(), p["conv"]); err != nil {
		s.errLog.Printf("seen: %v", err)
		jsonError(w, http.StatusInternalServerError, view.WebServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Conv string `json:"conv"`
	}{p["conv"]})
}
