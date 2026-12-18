package web

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
)

func validConvID(id string) bool {
	return id != "" && !strings.ContainsAny(id, "/\\") && !strings.HasPrefix(id, "-") && len(id) <= 64
}

// uiScreen answers GET /ui/screen?conv=<id>: the last lines of the
// conversation's live pane (safe, redacted), or live:false.
func (s *Server) uiScreen(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("conv")
	if !validConvID(id) {
		jsonError(w, http.StatusBadRequest, "parameter conv: want a conversation id", view.WebAPIFix)
		return
	}
	sc, err := s.d.Source.Screen(r.Context(), id)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		jsonError(w, http.StatusNotFound, view.Safe(err.Error()), view.FixAgents)
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

// uiKeys answers POST /ui/keys (conv, key): one allowed key pressed in
// the conversation's pane, as the job cairn agent keys <id> <key>. The
// argv is fixed; the key is one of view.KeyAllow or nothing runs. A
// write: read-only, Origin, Sec-Fetch-Site and CSRF are checked by the
// middleware.
func (s *Server) uiKeys(w http.ResponseWriter, r *http.Request) {
	if !s.uiGate(w) {
		return
	}
	form := formOf(r)
	keys := form["key"]
	delete(form, "key")
	if len(keys) != 1 || !slices.Contains(view.KeyAllow, keys[0]) {
		jsonError(w, http.StatusBadRequest, view.WebBadParam("key", "want one of the allowed keys"), "")
		return
	}
	p, err := ValidateParams(r.Context(), ActionSpec{ID: "agents.send", Params: promptSpec.Params[:1]}, form, s.d.Source)
	if err != nil {
		jsonError(w, http.StatusBadRequest, line(err.Error()), "")
		return
	}
	job, err := s.d.Runner.Start(s.jobCtx, []string{"agent", "keys", p["conv"], keys[0]})
	switch {
	case errors.Is(err, run.ErrBusy), errors.Is(err, run.ErrBinaryChanged):
		jsonError(w, http.StatusConflict, line(err.Error()), "")
		return
	case err != nil:
		s.errLog.Printf("keys: %v", err)
		jsonError(w, http.StatusInternalServerError, view.WebServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, s.uiJobOf(job))
}
