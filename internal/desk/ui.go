package desk

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/webui"
)

// The shared frontend (internal/webui, the same app cairn web serves) on
// the desk: GET / is its page, /static/… its files, /ui/… the documents
// and actions it calls, answered from the desk's own sessions (JSON
// protocols), the terminal-hosted ones (hostSource) and the tools' saved
// transcripts. What needs tmux (a pane's screen, raw keys, windows) is
// off in caps, and the page hides it.

// deskActions are the action ids the desk runs (POST /ui/action/{id}).
var deskActions = []string{actNew, actResume, actStop, actProjectAdd, actProjectRemove,
	"todo.add", "todo.start", "todo.done", "todo.reopen", "todo.edit", "todo.rm"}

func deskCaps() webui.Caps {
	return webui.Caps{Approvals: true, Queue: true, Hub: true, Desk: true, Actions: deskActions}
}

// uiState is the frontend's server-side state: the last jobs (every desk
// action ends at once: a job is its outcome) and the change feed /events
// follows.
type uiState struct {
	mu   sync.Mutex
	jobs []uiJob
	next int
	wake chan struct{}
}

func newUIState() *uiState { return &uiState{wake: make(chan struct{})} }

// changed wakes every /events stream.
func (u *uiState) changed() {
	if u == nil {
		return
	}
	u.mu.Lock()
	close(u.wake)
	u.wake = make(chan struct{})
	u.mu.Unlock()
}

func (u *uiState) waiter() <-chan struct{} {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.wake
}

// uiJob is one action's outcome as the Commands panel shows it.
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
	// Open is the conversation the page opens after it (a start, a resume).
	Open string `json:"open,omitempty"`
}

const maxJobs = 20

// done records an ended job: err nil is success, else its message is the
// last line (the page shows it as the reason).
func (u *uiState) done(now time.Time, command string, err error, lines ...string) uiJob {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.next++
	ms := now.UnixMilli()
	j := uiJob{ID: u.next, Command: ui.SafeLine(command), Started: ms, Ended: ms, Done: true, Word: "done", Tone: "ok", Lines: []string{}}
	for _, l := range lines {
		j.Lines = append(j.Lines, ui.SafeLine(l))
	}
	if err != nil {
		j.Code, j.Word, j.Tone = 1, "failed", "crit"
		j.Lines = append(j.Lines, ui.SafeLine("cairn-desk: "+err.Error()))
	}
	u.jobs = append(u.jobs, j)
	if len(u.jobs) > maxJobs {
		u.jobs = slices.Delete(u.jobs, 0, len(u.jobs)-maxJobs)
	}
	return j
}

func (u *uiState) list() []uiJob {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.jobs)
}

// uiRoutes adds the frontend's routes to mux.
func (s *Server) uiRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", s.appPage)
	mux.HandleFunc("GET /static/{name}", s.static)
	mux.HandleFunc("GET /static/js/{name}", s.static)
	mux.HandleFunc("GET /static/hub/{name}", s.static)
	mux.HandleFunc("GET /sw.js", s.plainStatic("sw.js"))
	mux.HandleFunc("GET /manifest.webmanifest", s.plainStatic("manifest.webmanifest"))
	mux.HandleFunc("GET /events", s.uiEvents)
	mux.HandleFunc("GET /ui/state", s.uiStateDoc)
	mux.HandleFunc("GET /ui/tail", s.uiTail)
	mux.HandleFunc("GET /ui/chat", s.uiChat)
	mux.HandleFunc("GET /ui/changes", s.uiChanges)
	mux.HandleFunc("GET /ui/jobs", s.uiJobs)
	mux.HandleFunc("POST /ui/jobs/{n}/cancel", s.uiCancel)
	mux.HandleFunc("GET /ui/accounts", s.uiAccounts)
	mux.HandleFunc("GET /ui/usage", s.uiUsage)
	mux.HandleFunc("GET /ui/action/{id}", s.uiPreview)
	mux.HandleFunc("POST /ui/action/{id}", s.uiRun)
	mux.HandleFunc("POST /ui/send", s.uiSend)
	mux.HandleFunc("POST /ui/prompt", s.uiPrompt)
	mux.HandleFunc("POST /ui/answer", s.uiAnswer)
	mux.HandleFunc("POST /ui/seen", s.uiSeen)
	mux.HandleFunc("POST /ui/note", s.uiNote)
	mux.HandleFunc("POST /ui/queue/drop", s.uiQueueDrop)
	mux.HandleFunc("POST /ui/queue/move", s.uiQueueMove)
}

// appPage is the app's page (no classic pages on the desk).
func (s *Server) appPage(w http.ResponseWriter, _ *http.Request) {
	var b bytes.Buffer
	if err := webui.WriteShell(&b, webui.Shell{Theme: "dark", CSRF: s.csrf}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b.Bytes())
}

// static serves a content-hashed file of the frontend.
func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	switch {
	case strings.HasPrefix(r.URL.Path, "/static/js/"):
		name = "js/" + name
	case strings.HasPrefix(r.URL.Path, "/static/hub/"):
		name = "hub/" + name
	}
	f, ok := webui.ByHash[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", f.Ctype)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	_, _ = w.Write(f.Body)
}

// plainStatic serves the installable app's files at their plain paths.
func (s *Server) plainStatic(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		f := webui.ByHash[strings.TrimPrefix(webui.Path(name), "/static/")]
		w.Header().Set("Content-Type", f.Ctype)
		if name == "sw.js" {
			w.Header().Set("Service-Worker-Allowed", "/")
		}
		_, _ = w.Write(f.Body)
	}
}

// uiEvents is the change feed: "changed" when a session, a project or the
// board changes (and every few seconds while a terminal hosts a session,
// whose changes the desk does not hear of).
func (s *Server) uiEvents(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "retry: 2000\n\n")
	if rc.Flush() != nil {
		return
	}
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	ping := 0
	for {
		wake := s.ui.waiter()
		select {
		case <-r.Context().Done():
			return
		case <-wake:
			// Coalesce a burst (a streaming answer) into one event.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
			if _, err := fmt.Fprint(w, "event: changed\ndata: {}\n\n"); err != nil {
				return
			}
		case <-tick.C:
			if hs, _ := s.host().List(); len(hs) > 0 {
				if _, err := fmt.Fprint(w, "event: changed\ndata: {}\n\n"); err != nil {
					return
				}
			} else if ping++; ping%5 == 0 {
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return
				}
			}
		}
		if rc.Flush() != nil {
			return
		}
	}
}

// uiError is a refusal the page shows: {"error": …}.
func uiError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": ui.SafeLine(err.Error())})
}

func (s *Server) uiJobs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.ui.list())
}

// uiCancel: desk jobs end at once; there is nothing to cancel.
func (s *Server) uiCancel(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || !slices.ContainsFunc(s.ui.list(), func(j uiJob) bool { return j.ID == n }) {
		uiError(w, http.StatusNotFound, errors.New("no such job"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"id": n})
}

func (s *Server) uiSeen(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// uiUsage: plan usage is cairn's (its refresher); the desk shows none.
func (s *Server) uiUsage(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"updated_at": 0, "accounts": []any{}})
}

// uiAccount is one account as the Accounts screen lists it.
type uiAccount struct {
	Tool     string   `json:"tool"`
	Name     string   `json:"name"`
	LoggedIn bool     `json:"logged_in"`
	Running  int      `json:"running"`
	Dir      string   `json:"dir"`
	Default  bool     `json:"default"`
	Projects []string `json:"projects"`
}

// uiAccounts lists cairn's accounts of claude and codex (main: the tool's
// own folder) with how many desk conversations run on each.
func (s *Server) uiAccounts(w http.ResponseWriter, _ *http.Request) {
	running := map[string]int{}
	for _, ss := range s.sess.all("") {
		if si := ss.info(); si.Running {
			running[si.Tool+"/"+accountName(ss.Account)]++
		}
	}
	out := []uiAccount{}
	for _, t := range deskTools {
		for _, a := range s.accountsOf(t) {
			out = append(out, uiAccount{Tool: t, Name: ui.SafeLine(a.Name), LoggedIn: a.LoggedIn, Running: running[t+"/"+a.Name],
				Dir: ui.SafeLine(a.Dir), Default: a.Name == "main", Projects: []string{}})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"command": "", "accounts": out})
}

func accountName(a string) string {
	if a == "" {
		return "main"
	}
	return a
}

// formOf parses a /ui write's form (the middleware checked it is one).
func formOf(r *http.Request) map[string][]string {
	if err := r.ParseForm(); err != nil {
		return map[string][]string{}
	}
	return r.PostForm
}

// one is the single value of form field k ("" when absent or repeated).
func one(f map[string][]string, k string) string {
	if v := f[k]; len(v) == 1 {
		return v[0]
	}
	return ""
}
