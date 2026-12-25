package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/hub/hubmcp"
	"github.com/mrqwer/cairn/v4/internal/hub/notifypolicy"
)

// HubEnv is cairn-desk's side of the shared hub commands and tools: the
// tokens and drafts live under its own state dir (<state>/hub), never
// cairn's. hub.url is not a separate setting here: the token file holds it.
// hub.mode is the Settings panel's: a new handoff (or a draft) that names no
// mode gets it.
func HubEnv(state string) hubcli.Env {
	return hubcli.Env{Prog: "cairn-desk", StateDir: func() (string, error) { return state, nil },
		DefaultMode: func() string {
			s, _ := loadSettings(state) // a broken file gives the defaults
			return s.Hub.Mode
		}}
}

// Settings are the person's hub preferences, in <state>/settings.json.
type Settings struct {
	Hub HubSettings `json:"hub"`
}

// HubSettings: when notifications show (digest times, quiet hours) and the
// mode a handoff gets when its draft names none.
type HubSettings struct {
	Digest string `json:"digest"` // "09:00,14:00"; "" = no digest
	Quiet  string `json:"quiet"`  // "19:00-09:00"; "" = none
	Mode   string `json:"mode"`   // facts-auto | review | manual
}

func defaultSettings() Settings {
	return Settings{Hub: HubSettings{Digest: "09:00,14:00", Quiet: "19:00-09:00", Mode: string(handoff.ModeFactsAuto)}}
}

// check validates s and returns its notification policy.
func (s Settings) check() (notifypolicy.Config, error) {
	cfg, err := notifypolicy.Parse(s.Hub.Digest, s.Hub.Quiet)
	if err != nil {
		return cfg, err
	}
	switch handoff.Mode(s.Hub.Mode) {
	case handoff.ModeFactsAuto, handoff.ModeReview, handoff.ModeManual:
	default:
		return cfg, fmt.Errorf("mode %q: want facts-auto, review or manual", s.Hub.Mode)
	}
	return cfg, nil
}

func settingsPath(state string) string { return filepath.Join(state, "settings.json") }

// loadSettings reads the settings file; missing keys keep their defaults.
// A broken file is an error (the person sees why), not silently reset.
func loadSettings(state string) (Settings, error) {
	s := defaultSettings()
	b, err := os.ReadFile(settingsPath(state))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return defaultSettings(), fmt.Errorf("%s: %w", settingsPath(state), err)
	}
	if _, err := s.check(); err != nil {
		return defaultSettings(), fmt.Errorf("%s: %w", settingsPath(state), err)
	}
	return s, nil
}

// settingsStore keeps the current settings for the inbox (read per decision).
type settingsStore struct {
	state string
	mu    sync.Mutex
	s     Settings
	cfg   notifypolicy.Config
}

// openSettings never fails: a broken file gives the defaults and the error
// to log (the next save from the Settings panel rewrites it).
func openSettings(state string) (*settingsStore, error) {
	s, err := loadSettings(state)
	cfg, _ := s.check()
	return &settingsStore{state: state, s: s, cfg: cfg}, err
}

func (st *settingsStore) get() Settings {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s
}

func (st *settingsStore) notify() notifypolicy.Config {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.cfg
}

func (st *settingsStore) set(s Settings) error {
	s.Hub.Digest, s.Hub.Quiet, s.Hub.Mode = strings.TrimSpace(s.Hub.Digest), strings.TrimSpace(s.Hub.Quiet), strings.TrimSpace(s.Hub.Mode)
	cfg, err := s.check()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := writeAtomic(settingsPath(st.state), b); err != nil {
		return err
	}
	st.s, st.cfg = s, cfg
	return nil
}

func (s *Server) getSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.settings.get())
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var in Settings
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.settings.set(in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, s.settings.get())
}

// hubJoin is the Hub tab's join form: the same as `cairn-desk hub join URL
// CODE`. It refuses when already joined (switching hubs drops the tokens,
// which is left to the command line).
func (s *Server) hubJoin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL  string `json:"url"`
		Code string `json:"code"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if t, err := hubcli.LoadToken(s.o.State); err == nil {
		fail(w, http.StatusConflict, fmt.Errorf("already joined %s as %s; use `cairn-desk hub join` to switch", t.URL, t.Member))
		return
	}
	u, err := hubURL(in.URL)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	code := strings.TrimSpace(in.Code)
	if code == "" || len(code) > 64 {
		fail(w, http.StatusBadRequest, errors.New("paste the join code from `hub invite` (like ABCDE-FGHIJ)"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	member, role, person, agent, err := (&client.Client{URL: u}).Join(ctx, code)
	if err != nil {
		fail(w, hubStatus(err), err)
		return
	}
	if err := hubcli.SaveToken(s.o.State, hubcli.Token{URL: u, Member: member, Role: role, Person: person, Agent: agent, Joined: s.now().UTC()}); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	select { // follow the new hub now
	case s.rejoin <- struct{}{}:
	default:
	}
	out := map[string]string{"url": u, "member": member, "role": role}
	if strings.HasPrefix(u, "http://") {
		out["warning"] = "plain http: your token travels in clear (fine on a trusted LAN only)"
	}
	writeJSON(w, http.StatusOK, out)
}

// hubStatus maps a hub client error to the page's status: the hub's own
// 4xx passes through, except 401 (bad code or token), which becomes 403: a
// 401 means "this page is signed out" to the desk's page; anything else
// (unreachable, 5xx) is a bad gateway.
func hubStatus(err error) int {
	var ae *client.APIError
	if errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 {
		if ae.Status == http.StatusUnauthorized {
			return http.StatusForbidden
		}
		return ae.Status
	}
	return http.StatusBadGateway
}

// hubURL accepts an http(s) URL with a host and no credentials, query or
// fragment (what `hub join` accepts), without a trailing slash.
func hubURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || len(raw) > 2048 {
		return "", fmt.Errorf("%q is not a hub URL such as https://hub.example.com:8740", raw)
	}
	return strings.TrimRight(raw, "/"), nil
}

// hubHandler is the inbox under /api/hub/ (prefix stripped).
func (s *Server) hubHandler() http.Handler { return http.StripPrefix("/api/hub", s.inbox) }

// reviewPrompt is the first prompt of a "Start review" conversation (the
// review-handoff prompt). It carries only the id: the agent reads the handoff
// through handoff_show, whose text it is told to treat as data.
func reviewPrompt(id string) string { return hubmcp.ReviewPrompt(id) }

// handoffID accepts "12" or "#12".
func handoffID(raw string) (string, bool) {
	id := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if id == "" || len(id) > 12 {
		return "", false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return id, true
}

// startStatus is the HTTP status of a failed session start: 429 at the session limit.
func startStatus(err error) int {
	if errors.Is(err, errTooMany) {
		return http.StatusTooManyRequests
	}
	if errors.Is(err, errRunning) || errors.Is(err, errElsewhere) {
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

// startReview opens a conversation in the project whose composer holds the
// first-pass prompt for a handoff; the person reads and sends it. The hub
// never starts an agent: this runs only from the person's own click.
func (s *Server) startReview(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Tool    string `json:"tool"`
		Account string `json:"account"`
		Handoff string `json:"handoff"`
		Model   string `json:"model"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id, ok := handoffID(in.Handoff)
	if !ok {
		fail(w, http.StatusBadRequest, errors.New("handoff: a number such as 12"))
		return
	}
	c, tok, err := HubEnv(s.o.State).Client(false)
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	v, err := c.Get(ctx, id)
	if err != nil {
		fail(w, hubStatus(err), err)
		return
	}
	ss, err := s.sess.start(p, in.Tool, in.Account, "", strings.TrimSpace(in.Model))
	if err != nil {
		fail(w, startStatus(err), err)
		return
	}
	if v.Receiver == "" && v.To == tok.Role && v.From != tok.Member && !v.State.Terminal() {
		// A role handoff nobody took: the person's click takes it, so their agent may post.
		// Only once the session runs: a failed start must not leave it taken.
		if _, err := c.Post(ctx, id, handoff.Message{Op: "claim"}); err != nil {
			_ = s.sess.stop(ss)
			fail(w, hubStatus(err), err)
			return
		}
	}
	ss.mu.Lock()
	ss.draft = reviewPrompt(id)
	ss.mu.Unlock()
	writeJSON(w, http.StatusCreated, ss.info())
}

// startWork is Start work on a completed handoff the person received (or an open verify
// handoff: that work is the verification): the
// board task "<ref> <title>" (once) and a conversation in the project whose
// composer holds the build prompt (final spec, contract, "yes, if",
// acceptance criteria). Nothing is sent until the person sends it. A board
// that cannot take the task is reported (task_error), not fatal.
func (s *Server) startWork(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Tool    string `json:"tool"`
		Account string `json:"account"`
		Handoff string `json:"handoff"`
		Model   string `json:"model"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id, ok := handoffID(in.Handoff)
	if !ok {
		fail(w, http.StatusBadRequest, errors.New("handoff: a number such as 12"))
		return
	}
	c, tok, err := HubEnv(s.o.State).Client(false)
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	v, err := c.Get(ctx, id)
	if err != nil {
		fail(w, hubStatus(err), err)
		return
	}
	if err := hubcli.CheckWork(v, tok.Member, tok.Role); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	out := struct {
		sessionInfo
		Task      *Task  `json:"task,omitempty"`
		TaskError string `json:"task_error,omitempty"`
	}{}
	ss, err := s.sess.start(p, in.Tool, in.Account, "", strings.TrimSpace(in.Model))
	if err != nil {
		fail(w, startStatus(err), err)
		return
	}
	ss.mu.Lock()
	ss.draft = hubcli.WorkPrompt(v)
	ss.mu.Unlock()
	if s.board == nil {
		out.TaskError = s.boardErr.Error()
	} else if t, err := addOnce(s.board, p.ID, hubcli.WorkTitle(v)); err != nil {
		out.TaskError = err.Error()
	} else {
		out.Task = &t
	}
	out.sessionInfo = ss.info()
	writeJSON(w, http.StatusCreated, out)
}

// addOnce adds a task titled title to board key unless an open one has it.
func addOnce(b Board, key, title string) (Task, error) {
	ts, err := b.Tasks(key)
	if err != nil {
		return Task{}, err
	}
	for _, t := range ts {
		if t.Title == title && t.Status != "done" {
			return t, nil
		}
	}
	return b.Add(key, title)
}
