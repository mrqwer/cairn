package desk

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/hub/inbox"
)

//go:embed static
var staticFS embed.FS

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	st, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(st)))
	mux.HandleFunc("GET /{$}", s.index)

	mux.HandleFunc("GET /api/projects", s.listProjects)
	mux.HandleFunc("POST /api/projects", s.addProject)
	mux.HandleFunc("DELETE /api/projects/{id}", s.removeProject)

	mux.HandleFunc("GET /api/projects/{id}/sessions", s.listSessions)
	mux.HandleFunc("POST /api/projects/{id}/sessions", s.startSession)
	mux.HandleFunc("GET /api/sessions/{key}", s.getSession)
	mux.HandleFunc("GET /api/sessions/{key}/events", s.events)
	mux.HandleFunc("GET /api/sessions/{key}/history", s.sessionPast)
	mux.HandleFunc("GET /api/projects/{id}/history", s.pastConversation)
	mux.HandleFunc("GET /api/projects/{id}/open", s.openState)
	mux.HandleFunc("POST /api/projects/{id}/takeover", s.takeOver)
	mux.HandleFunc("POST /api/projects/{id}/type", s.typePrompt)
	mux.HandleFunc("POST /api/sessions/{key}/send", s.sendPrompt)
	mux.HandleFunc("POST /api/sessions/{key}/approve", s.approve)
	mux.HandleFunc("POST /api/sessions/{key}/stop", s.stopSession)

	mux.HandleFunc("GET /api/projects/{id}/board", s.getBoard)
	mux.HandleFunc("POST /api/projects/{id}/board/tasks", s.addTask)
	mux.HandleFunc("POST /api/projects/{id}/board/tasks/{tid}", s.setTask)
	mux.HandleFunc("DELETE /api/projects/{id}/board/tasks/{tid}", s.removeTask)
	mux.HandleFunc("PUT /api/projects/{id}/board/notes", s.setNotes)

	mux.HandleFunc("POST /api/projects/{id}/review", s.startReview)
	mux.HandleFunc("POST /api/projects/{id}/work", s.startWork)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	mux.HandleFunc("GET /api/accounts", s.listAccounts)
	mux.HandleFunc("POST /api/accounts", s.postAccount)
	mux.HandleFunc("POST /api/accounts/remove", s.removeAccount)
	mux.HandleFunc("POST /api/accounts/enable", s.enableAccount)
	mux.HandleFunc("POST /api/accounts/default", s.defaultAccount)
	// The hub inbox (internal/hub/inbox) behind the same cookie, Host,
	// Origin and CSRF checks as everything else (Handler runs them first).
	mux.Handle("GET /static/hub/", http.StripPrefix("/static/hub/", http.FileServerFS(inbox.Static())))
	mux.HandleFunc("POST /api/hub/join", s.hubJoin)
	mux.Handle("/api/hub/", s.hubHandler())
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

// readJSON decodes the body into v (unknown fields refused).
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		fail(w, http.StatusBadRequest, fmt.Errorf("bad request body: %w", err))
		return false
	}
	return true
}

func (s *Server) index(w http.ResponseWriter, _ *http.Request) {
	b, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	b = bytes.Replace(b, []byte("{{CSRF}}"), []byte(html.EscapeString(s.csrf)), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

func (s *Server) projectOr404(w http.ResponseWriter, r *http.Request) (Project, bool) {
	p, ok := s.store.project(r.PathValue("id"))
	if !ok {
		fail(w, http.StatusNotFound, errors.New("no such project"))
	}
	return p, ok
}

func (s *Server) listProjects(w http.ResponseWriter, _ *http.Request) {
	ps := s.store.projects()
	type row struct {
		Project
		Running int `json:"running"`
	}
	out := make([]row, 0, len(ps))
	for _, p := range ps {
		n := 0
		for _, si := range s.sess.list(p.ID) {
			if si.Running {
				n++
			}
		}
		out = append(out, row{p, n})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) addProject(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	p, err := s.store.add(strings.TrimSpace(in.Path), s.now())
	switch {
	case errors.Is(err, errExists):
		fail(w, http.StatusConflict, err)
	case err != nil:
		fail(w, http.StatusBadRequest, err)
	default:
		writeJSON(w, http.StatusCreated, p)
	}
}

func (s *Server) removeProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	for _, si := range s.sess.list(id) {
		if si.Running {
			fail(w, http.StatusConflict, errors.New("stop this project's conversations first"))
			return
		}
	}
	if err := s.store.remove(id); errors.Is(err, errNotFound) {
		fail(w, http.StatusNotFound, errors.New("no such project"))
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok {
		return
	}
	// history: the tools' own transcripts of this folder, minus what
	// recent already lists.
	hist := []Recent{}
	saved := s.hist.list(p.Path, append(s.enabledAccounts("claude"), s.enabledAccounts("codex")...))
	for _, h := range saved {
		if !slices.ContainsFunc(p.Recent, func(r Recent) bool { return r.ID == h.ID && r.Tool == h.Tool }) {
			hist = append(hist, h)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"running": s.sess.list(p.ID), "recent": p.Recent, "history": hist,
		"conversations": s.conversations(p, saved)})
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Tool    string `json:"tool"`
		Account string `json:"account"`
		Resume  string `json:"resume"`
		Model   string `json:"model"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ss, err := s.sess.start(p, in.Tool, in.Account, strings.TrimSpace(in.Resume), strings.TrimSpace(in.Model))
	if err != nil {
		fail(w, startStatus(err), err)
		return
	}
	writeJSON(w, http.StatusCreated, ss.info())
}

func (s *Server) sessionOr404(w http.ResponseWriter, r *http.Request) (*session, bool) {
	ss, ok := s.sess.get(r.PathValue("key"))
	if !ok {
		fail(w, http.StatusNotFound, errors.New("no such conversation (stopped, or cairn-desk restarted)"))
	}
	return ss, ok
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request) {
	if ss, ok := s.sessionOr404(w, r); ok {
		writeJSON(w, http.StatusOK, ss.info())
	}
}

func (s *Server) sendPrompt(w http.ResponseWriter, r *http.Request) {
	ss, ok := s.sessionOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Prompt string `json:"prompt"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.sess.send(ctx, ss, in.Prompt); err != nil {
		fail(w, startStatus(err), err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) approve(w http.ResponseWriter, r *http.Request) {
	ss, ok := s.sessionOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		ID    string `json:"id"`
		Allow bool   `json:"allow"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.sess.approve(ss, in.ID, in.Allow); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) stopSession(w http.ResponseWriter, r *http.Request) {
	ss, ok := s.sessionOr404(w, r)
	if !ok {
		return
	}
	if err := s.sess.stop(ss); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// events streams a session's log as server-sent events from Last-Event-ID
// (or ?after=) on; "end" follows the last entry of an ended session.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ss, ok := s.sessionOr404(w, r)
	if !ok {
		return
	}
	after := 0
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		after, _ = strconv.Atoi(v)
	} else if v := r.URL.Query().Get("after"); v != "" {
		after, _ = strconv.Atoi(v)
	}
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		es, wake, ended := ss.since(after)
		for _, e := range es {
			b, _ := json.Marshal(e)
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", e.Seq, b); err != nil {
				return
			}
			after = e.Seq
		}
		if ended {
			_, _ = fmt.Fprint(w, "event: end\ndata: {}\n\n")
			_ = rc.Flush()
			return
		}
		if rc.Flush() != nil {
			return
		}
		select {
		case <-wake:
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}

// internalApprove is the approve channel of `cairn-desk mcp`: bearer = the
// named session's own secret (from its 0600 MCP config), never the cookie;
// one session's config cannot raise cards in another. It
// blocks until the person answers in the UI, the session ends or the MCP
// side gives up (request canceled), which denies.
func (s *Server) internalApprove(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Values("Authorization")
	if r.Method != http.MethodPost || len(auth) != 1 || !strings.HasPrefix(auth[0], "Bearer ") ||
		len(r.Header.Values("Origin")) != 0 {
		fail(w, http.StatusUnauthorized, errors.New("unauthorized"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	var in struct {
		Session string          `json:"session"`
		Tool    string          `json:"tool_name"`
		Input   json.RawMessage `json:"input"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	// Unknown session and wrong secret look the same.
	ss, ok := s.sess.get(in.Session)
	if !ok || !tokenEqual(strings.TrimPrefix(auth[0], "Bearer "), ss.secret) {
		fail(w, http.StatusUnauthorized, errors.New("unauthorized"))
		return
	}
	aw, ok := ss.rs.(interface {
		AwaitApproval(ctx context.Context, tool string, input json.RawMessage) (bool, error)
	})
	if !ok {
		fail(w, http.StatusBadRequest, errors.New("this session takes no approvals through MCP"))
		return
	}
	if len(in.Input) == 0 || string(in.Input) == "null" {
		in.Input = json.RawMessage("{}")
	}
	allow, err := aw.AwaitApproval(r.Context(), in.Tool, in.Input)
	msg := ""
	if err != nil {
		msg = err.Error()
	} else if !allow {
		msg = "The person denied this in cairn-desk."
	}
	writeJSON(w, http.StatusOK, map[string]any{"allow": allow && err == nil, "message": msg})
}

func (s *Server) boardOr503(w http.ResponseWriter) bool {
	if s.board == nil {
		fail(w, http.StatusServiceUnavailable, s.boardErr)
		return false
	}
	return true
}

func (s *Server) getBoard(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok {
		return
	}
	if s.board == nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "reason": s.boardErr.Error()})
		return
	}
	ts, err := s.board.Tasks(p.ID)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	n, err := s.board.Notes(p.ID)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": true, "tasks": ts, "notes": n})
}

func (s *Server) addTask(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok || !s.boardOr503(w) {
		return
	}
	var in struct {
		Title string `json:"title"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	t, err := s.board.Add(p.ID, in.Title)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) setTask(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok || !s.boardOr503(w) {
		return
	}
	var in struct {
		Status string `json:"status"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.board.SetStatus(p.ID, r.PathValue("tid"), in.Status); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) removeTask(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok || !s.boardOr503(w) {
		return
	}
	if err := s.board.Remove(p.ID, r.PathValue("tid")); err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setNotes(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok || !s.boardOr503(w) {
		return
	}
	var in struct {
		Notes string `json:"notes"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.board.SetNotes(p.ID, in.Notes); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
