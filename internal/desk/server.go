package desk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/hub/drafts"
	"github.com/mrqwer/cairn/v4/internal/hub/inbox"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// Options configure a desk server.
type Options struct {
	// Port to listen on (127.0.0.1); 0 picks a free one.
	Port int
	// State is cairn-desk's state directory (StateDir).
	State string
	// Claude and Codex override the tool binaries (default: on PATH).
	Claude, Codex string
	// ChildEnv is added to the environment of every agent process.
	ChildEnv []string
	// MCPCommand is how claude starts our MCP server (default: this
	// executable with "mcp").
	MCPCommand []string
	// Toast shows an OS notification (default Toast); for the hub inbox.
	Toast func(title, body string) error
	// Home is where the tools' default logins keep their transcripts
	// (~/.claude, ~/.codex); "" lists no tool history.
	Home string
	// Dirs are cairn's folders (accounts registry, tool files); zero:
	// only the tools' own folders ("main").
	Dirs xdg.Dirs
	// Host is the terminal session host (nil: the sessions `cairn-desk run`
	// registered under State).
	Host hostSource
	// Now and Log are test seams.
	Now func() time.Time
	Log io.Writer
}

// Server is one cairn-desk run: a loopback HTTP server behind a per-run
// token (cookie), with Host, Origin and CSRF checks on top.
type Server struct {
	o     Options
	ln    net.Listener
	port  int
	token string // the browser's secret (cookie)
	csrf  string // header every write carries (random per run, server-side)
	hosts map[string]bool

	store    *store
	board    Board
	boardErr error
	sess     *sessions
	hist     *history
	logger   *log.Logger
	settings *settingsStore
	inbox    *inbox.Inbox
	rejoin   chan struct{} // restarts the hub follower after a join

	cmu   sync.Mutex
	codes map[string]time.Time // single-use launch codes → expiry

	adOnce sync.Once
	ads    map[string]adapter.Adapter
	ui     *uiState // the shared frontend's jobs and change feed (ui.go)
}

// Env names of the approve channel (set in the MCP config of a session).
const (
	envURL     = "CAIRN_DESK_URL"
	envSecret  = "CAIRN_DESK_SECRET"
	envSession = "CAIRN_DESK_SESSION"
)

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported OSes
	}
	return hex.EncodeToString(b)
}

// New opens the state, listens on 127.0.0.1 and returns the server (not
// yet serving).
func New(o Options) (*Server, error) {
	if o.State == "" {
		return nil, errors.New("cairn-desk: no state directory")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = os.Stderr
	}
	if o.Toast == nil {
		o.Toast = Toast
	}
	if o.Host == nil {
		o.Host = hostRegistry{state: o.State}
	}
	st, err := openStore(o.State)
	if err != nil {
		return nil, err
	}
	// Leftover MCP configs of a crashed run hold a dead secret; drop them.
	_ = os.RemoveAll(filepath.Join(o.State, "run"))
	if o.Port < 0 || o.Port > 65535 {
		return nil, fmt.Errorf("cairn-desk: bad port %d", o.Port)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(o.Port)))
	if err != nil {
		return nil, fmt.Errorf("cairn-desk: listen: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	s := &Server{o: o, ln: ln, port: port, token: randHex(32), store: st,
		logger: log.New(o.Log, "", log.LstdFlags), codes: map[string]time.Time{},
		hosts: map[string]bool{"127.0.0.1:" + strconv.Itoa(port): true, "localhost:" + strconv.Itoa(port): true}}
	// Random on its own: knowing the cookie must not give the CSRF value.
	s.csrf = randHex(32)
	s.board, s.boardErr = newBoard(o.State)
	s.sess = &sessions{srv: s, m: map[string]*session{}}
	s.hist = &history{home: o.Home}
	s.ui = newUIState()
	var serr error
	if s.settings, serr = openSettings(o.State); serr != nil {
		s.logf("cairn-desk: settings: %v (using defaults until saved)", serr)
	}
	s.rejoin = make(chan struct{}, 1)
	s.inbox = inbox.New(inbox.Options{Env: HubEnv(o.State), Now: o.Now, Notify: s.settings.notify,
		Drafts: drafts.ForState(o.State), StateFile: filepath.Join(o.State, "hub", "inbox-state.json"),
		Toast: func(title, text string) {
			if err := o.Toast(title, text); err != nil {
				s.logf("cairn-desk: notification: %v", err)
			}
		}})
	return s, nil
}

func (s *Server) now() time.Time          { return s.o.Now() }
func (s *Server) logf(f string, a ...any) { s.logger.Printf(f, a...) }
func (s *Server) baseURL() string         { return "http://127.0.0.1:" + strconv.Itoa(s.port) }

// cookieName is per port: browsers share cookies across ports.
func (s *Server) cookieName() string { return "cairn_desk_" + strconv.Itoa(s.port) }

// Port is the port the server listens on.
func (s *Server) Port() int { return s.port }

// tokenEqual compares secrets in constant time (hashed first: not even the
// length leaks).
func tokenEqual(got, want string) bool {
	if got == "" || want == "" {
		return false
	}
	g, w := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(g[:], w[:]) == 1
}

func (s *Server) hostOK(r *http.Request) bool { return s.hosts[r.Host] }

func (s *Server) originOK(r *http.Request) bool {
	o := r.Header.Values("Origin")
	return len(o) == 1 && o[0] == "http://"+r.Host
}

// URL is the address to open in a browser by hand: it carries the token
// (printed to the terminal only).
func (s *Server) URL() string { return s.baseURL() + "/?t=" + s.token }

// LaunchURL is the address given to the browser launcher: a single-use
// code (valid 2 minutes), so the token never appears in a process list.
func (s *Server) LaunchURL() string {
	c := randHex(16)
	s.cmu.Lock()
	s.codes[c] = s.now().Add(2 * time.Minute)
	s.cmu.Unlock()
	return s.baseURL() + "/?c=" + c
}

func (s *Server) redeem(c string) bool {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	exp, ok := s.codes[c]
	delete(s.codes, c)
	return ok && s.now().Before(exp)
}

// Serve serves until ctx ends, then stops every agent process and removes
// the run's MCP configs.
func (s *Server) Serve(ctx context.Context) error {
	hs := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		ErrorLog: s.logger}
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(s.ln) }()
	// The hub follower lives as long as the desk (badge counts, toasts);
	// a join from the page restarts it at once instead of after its
	// not-joined backoff (up to a minute of missed notifications).
	ictx, stopInbox := context.WithCancel(ctx)
	var iwg sync.WaitGroup
	iwg.Go(func() {
		for {
			rctx, cancel := context.WithCancel(ictx)
			done := make(chan struct{})
			go func() { _ = s.inbox.Run(rctx); close(done) }()
			select {
			case <-ictx.Done():
			case <-s.rejoin:
			}
			cancel()
			<-done
			if ictx.Err() != nil {
				return
			}
		}
	})
	defer func() { stopInbox(); iwg.Wait() }()
	var err error
	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	// Ending the sessions also ends their event streams and waiting
	// approvals, so Shutdown has little left to wait for.
	s.sess.stopAll()
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = hs.Shutdown(sctx)
	_ = hs.Close()
	_ = os.RemoveAll(filepath.Join(s.o.State, "run"))
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

// securityHeaders go on every response.
const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; manifest-src 'self'; " +
	"form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

// Handler is the whole HTTP surface: headers → Host → (approve channel |
// token → write checks → routes).
func (s *Server) Handler() http.Handler {
	api := s.routes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		// DNS rebinding: a foreign name resolving to 127.0.0.1.
		if !s.hostOK(r) {
			http.Error(w, "wrong host", http.StatusMisdirectedRequest)
			return
		}
		if r.URL.Path == "/internal/approve" {
			s.internalApprove(w, r)
			return
		}
		if !s.authenticate(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.writeOK(r) {
			http.Error(w, "forbidden: this request did not come from the cairn-desk page", http.StatusForbidden)
			return
		}
		api.ServeHTTP(w, r)
	})
}

const maxBody = 1 << 20

// authenticate accepts the cookie; ?t=<token> or ?c=<launch code> sets it
// and redirects to the same path without the secret. Otherwise 401.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) bool {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err == nil && r.Method == http.MethodGet && (q.Has("t") || q.Has("c")) {
		ok := false
		if ts := q["t"]; len(ts) == 1 && tokenEqual(ts[0], s.token) {
			ok = true
		}
		if cs := q["c"]; len(cs) == 1 && s.redeem(cs[0]) {
			ok = true
		}
		if !ok {
			unauthorized(w)
			return false
		}
		http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: s.token, Path: "/", HttpOnly: true,
			SameSite: http.SameSiteStrictMode})
		w.Header().Set("Location", "/")
		w.WriteHeader(http.StatusSeeOther)
		return false
	}
	for _, c := range r.CookiesNamed(s.cookieName()) {
		if tokenEqual(c.Value, s.token) {
			return true
		}
	}
	unauthorized(w)
	return false
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = io.WriteString(w, "cairn-desk: open the address cairn-desk printed in its terminal.\n")
}

// writeOK: a write needs Origin equal to this server, Sec-Fetch-Site absent
// or same-origin, and then either a JSON body and the X-Cairn-Csrf header
// (a custom header a cross-site form cannot send; no CORS is ever
// answered), or, on the shared frontend's /ui/ routes, a urlencoded form
// whose csrf field is the token (as cairn web takes them).
func (s *Server) writeOK(r *http.Request) bool {
	if !s.originOK(r) {
		return false
	}
	if sf := r.Header.Values("Sec-Fetch-Site"); len(sf) > 1 || len(sf) == 1 && sf[0] != "same-origin" {
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/ui/") {
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
			return false
		}
		if err := r.ParseForm(); err != nil {
			return false
		}
		c := r.PostForm["csrf"]
		return len(c) == 1 && tokenEqual(c[0], s.csrf)
	}
	if r.ContentLength != 0 || r.Header.Get("Content-Type") != "" {
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			return false
		}
	}
	c := r.Header.Values("X-Cairn-Csrf")
	return len(c) == 1 && tokenEqual(c[0], s.csrf)
}
