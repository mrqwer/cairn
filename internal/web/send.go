package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/agents/approval"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/run"
)

// uiSend answers POST /ui/send (conv, text): the phone's composer. It
// runs cairn agent send <id> --stdin as a job with the text as its stdin;
// the argv is fixed and the text never reaches it. The typed text is its
// own confirmation (no preview); the CLI finds the live pane, checks the
// state and the screen under the conversation's lock and refuses (exit 3)
// when a prompt shows. A write: read-only, Origin, Sec-Fetch-Site and the
// CSRF field are checked by the middleware.
func (s *Server) uiSend(w http.ResponseWriter, r *http.Request) {
	if !s.uiGate(w) {
		return
	}
	ctx := r.Context()
	form := formOf(r)
	texts := form["text"]
	delete(form, "text")
	if len(texts) != 1 {
		jsonError(w, http.StatusBadRequest, view.WebBadParam("text", "want one text"), "")
		return
	}
	// A browser sends a textarea's line ends as CRLF.
	text := strings.ReplaceAll(texts[0], "\r\n", "\n")
	if err := approval.CheckText(text); err != nil {
		code := http.StatusBadRequest
		if len(text) > approval.MaxText {
			code = http.StatusRequestEntityTooLarge
		}
		jsonError(w, code, view.WebBadParam("text", err.Error()), "")
		return
	}
	p, err := ValidateParams(ctx, ActionSpec{ID: "agents.send", Params: promptSpec.Params[:1]}, form, s.d.Source)
	if err != nil {
		jsonError(w, http.StatusBadRequest, line(err.Error()), "")
		return
	}
	job, err := s.d.Runner.StartInput(s.jobCtx, []string{"agent", "send", p["conv"], "--stdin"}, []byte(text))
	switch {
	case errors.Is(err, run.ErrBusy), errors.Is(err, run.ErrBinaryChanged):
		jsonError(w, http.StatusConflict, line(err.Error()), "")
		return
	case err != nil:
		s.errLog.Printf("send: %v", err)
		jsonError(w, http.StatusInternalServerError, view.WebServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, s.uiJobOf(job))
}
