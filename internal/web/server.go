// Package web serves cairn web: the dashboard over the same read models as
// the terminal UI, on a loopback port, behind a per-launch token (spec §8.3).
package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/run"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// Options are the flags of cairn web.
type Options struct {
	// Port is the port to listen on; 0 picks a free one.
	Port int
	// Listen is the address to bind ("" is 127.0.0.1). An address other
	// than 127.0.0.1 or ::1 needs InsecureRemote.
	Listen string
	// InsecureRemote allows a non-loopback Listen; it forces ReadOnly.
	InsecureRemote bool
	// ReadOnly refuses every write.
	ReadOnly bool
	// Theme is ui.web.theme: "dark" (the default) or "auto" (light when
	// the browser prefers it).
	Theme string
	// Origin is ui.web.origin: the one https origin (tailscale serve) that
	// may reach this server besides loopback; its host is admitted and its
	// writes accepted. Empty: loopback only. Assumed validated.
	Origin string
	// Token, when set, is the token instead of a new one (the service
	// keeps one across restarts, so an open page stays signed in).
	Token string
}

// Deps are what the server reads from and runs with.
type Deps struct {
	Source  view.Source
	Dirs    xdg.Dirs
	Rand    io.Reader // the token's randomness; nil is crypto/rand
	Now     func() time.Time
	Watcher *view.Watcher
	Runner  *run.Runner
	Stderr  io.Writer
	// Tools are the agent tools a new task can start (the adapters'
	// names): the choices of task.new's tool.
	Tools []string
	// RefreshUsage asks for a refresh of the usage cache without waiting
	// (force: even a cache just written; nil: none, the page shows the
	// cache as it is).
	RefreshUsage func(force bool)
	// Import adopts the transcripts not recorded yet (the auto-import,
	// spec v3 §9.2), calling progress after each batch; MaybeImport runs
	// it in the background at most every ImportEvery (nil: never).
	Import func(ctx context.Context, progress func(view.ImportProgress)) error
	// Hub is the team hub inbox's JSON API (internal/hub/inbox), served at
	// /api/hub/ behind every check of the other routes (writes carry the
	// CSRF token in the X-Cairn-Csrf header); nil: no hub routes.
	Hub http.Handler
}

// hubPrefix is where Deps.Hub is mounted; hubCSRFHeader carries its
// writes' CSRF token.
const (
	hubPrefix     = "/api/hub"
	hubCSRFHeader = "X-Cairn-Csrf"
)

// ImportEvery is how often page loads may run Deps.Import.
var ImportEvery = 30 * time.Second

// ErrRemoteNeedsFlag refuses a non-loopback address without
// --insecure-remote.
var ErrRemoteNeedsFlag = errors.New("non-loopback address needs --insecure-remote")

// remoteErr is ErrRemoteNeedsFlag with the sentence the user reads.
type remoteErr struct{ addr string }

func (e remoteErr) Error() string { return fmt.Sprintf(view.WebRemoteRefused, e.addr) }
func (e remoteErr) Unwrap() error { return ErrRemoteNeedsFlag }

// Server is one cairn web launch.
type Server struct {
	o      Options
	d      Deps
	bind   string // the IP to bind, canonical
	remote bool   // bind is not loopback
	token  string
	csrf   string
	errLog *log.Logger

	port        int
	hosts       map[string]bool // allowed Host values
	slots       chan struct{}   // the concurrency cap
	bodyTimeout time.Duration   // how long a request body may take to arrive

	pairMu   sync.Mutex // serializes reads and rewrites of the pair file
	pairVoid string     // hash of a code voided whose file could not be removed

	mu    sync.Mutex
	codes map[string]time.Time // unused launch codes → expiry
	// What the Now line keeps from screens loaded through this server:
	// the last doctor run's verdict.
	doctor *view.DoctorVerdict
	// importing is the background import's progress (nil: none runs);
	// importAt when MaybeImport last started one, importRuns while it runs.
	importing  *view.ImportProgress
	importAt   time.Time
	importRuns bool
	// importDone is closed when the running import ends (Serve waits for it).
	importDone chan struct{}
	// The last doctor run's results (plain /doctor shows them, spec
	// §5.6) and each screen's last good data (a failed refresh keeps it,
	// §5.7).
	doctorRun *doctorRun
	kept      map[view.ScreenID]keptScreen

	events   *broker       // the shared poller and its SSE clients
	sseWrite time.Duration // how long one write to an event stream may block

	fetching chan struct{} // the one on-demand load (doctor, usage, host) in flight
	loadWait time.Duration // how long a page waits before it is sent loading

	// previews are the previews shown and not run yet (key → expiry,
	// under mu): a confirmation needs one (actions.go).
	previews map[string]time.Time
	// jobCtx is the context jobs run in: not a request's (a job outlives
	// the POST that started it); stopJobs ends it when the server stops,
	// which interrupts a running job as Cancel does.
	jobCtx   context.Context
	stopJobs context.CancelFunc
}

// New checks o and makes the launch token from d.Rand. A non-loopback
// address without InsecureRemote is refused (ErrRemoteNeedsFlag); with
// it, a warning goes to d.Stderr and the server is read-only.
func New(o Options, d Deps) (*Server, error) {
	if o.Port < 0 || o.Port > 65535 {
		return nil, fmt.Errorf("--port %d: want 0 (any free port) to 65535", o.Port)
	}
	if d.Stderr == nil {
		d.Stderr = io.Discard
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Rand == nil {
		d.Rand = rand.Reader
	}
	bind, remote, err := parseListen(o.Listen)
	if err != nil {
		return nil, err
	}
	if remote && !o.InsecureRemote {
		return nil, remoteErr{ui.SafeLine(o.Listen)}
	}
	token := o.Token
	if token == "" {
		var b [32]byte
		if _, err := io.ReadFull(d.Rand, b[:]); err != nil {
			return nil, fmt.Errorf("cairn web cannot make its token: %w", err)
		}
		token = base64.RawURLEncoding.EncodeToString(b[:])
	} else if len(token) < 32 {
		return nil, errors.New("cairn web: a kept token must be at least 32 characters")
	}
	s := &Server{o: o, d: d, bind: bind, remote: remote, token: token,
		slots: make(chan struct{}, maxInFlight), bodyTimeout: bodyTimeout, codes: map[string]time.Time{},
		fetching: make(chan struct{}, 1), loadWait: loadingAfter, previews: map[string]time.Time{}}
	s.jobCtx, s.stopJobs = context.WithCancel(context.Background())
	s.csrf = CSRF(s.token)
	s.events, s.sseWrite = newBroker(d.Watcher, d.Now, realTick), sseWriteTimeout
	s.errLog = log.New(&scrubWriter{w: d.Stderr, secrets: []string{s.token, s.csrf}}, "cairn web: ", 0)
	if remote {
		s.o.ReadOnly = true
		_, _ = fmt.Fprintf(d.Stderr, view.WebRemoteWarning+"\n", bind)
	}
	return s, nil
}

// parseListen is the IP to bind for addr ("" is 127.0.0.1) and whether it
// is beyond loopback. Only IP literals are accepted: a name could resolve
// elsewhere later, and the Host check needs the exact text.
func parseListen(addr string) (bind string, remote bool, err error) {
	switch addr {
	case "", "127.0.0.1":
		return "127.0.0.1", false, nil
	case "::1", "[::1]":
		return "::1", false, nil
	}
	a := addr
	if strings.HasPrefix(a, "[") && strings.HasSuffix(a, "]") {
		a = a[1 : len(a)-1]
	}
	ip := net.ParseIP(a)
	if ip == nil || strings.ContainsAny(a, "%") {
		return "", false, fmt.Errorf("--listen %q: want an IP address without a port (the port is --port)", ui.SafeLine(addr))
	}
	return ip.String(), true, nil
}

// ReadOnly reports whether every write is refused.
func (s *Server) ReadOnly() bool { return s.o.ReadOnly }

// MaybeImport starts Deps.Import in the background unless it runs or
// ran less than ImportEvery ago: the server calls it at start and on each
// home state load, so conversations started by hand appear while it runs.
func (s *Server) MaybeImport() {
	if s.d.Import == nil {
		return
	}
	now := s.d.Now()
	s.mu.Lock()
	if s.importRuns || !s.importAt.IsZero() && now.Sub(s.importAt) < ImportEvery {
		s.mu.Unlock()
		return
	}
	s.importRuns, s.importAt = true, now
	done := make(chan struct{})
	s.importDone = done
	s.mu.Unlock()
	go func() {
		defer func() {
			_ = recover() // a failed import shows nothing; cairn agent import says why
			s.mu.Lock()
			s.importing, s.importRuns = nil, false
			s.mu.Unlock()
			close(done)
		}()
		_ = s.d.Import(s.jobCtx, func(p view.ImportProgress) { s.SetImport(&p) })
	}()
}

// waitImport waits, at most shutdownTimeout, for a background import that
// stopJobs cancelled: it writes agent records, which must not change after
// Serve returned.
func (s *Server) waitImport() {
	s.mu.Lock()
	done := s.importDone
	s.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(shutdownTimeout):
	}
}

// SetImport sets the background import's progress the Now line shows
// (nil: it ended).
func (s *Server) SetImport(p *view.ImportProgress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.importing = p
}

// Token is the launch token.
func (s *Server) Token() string { return s.token }

// Port is the bound port (0 before Listen).
func (s *Server) Port() int { return s.port }

// Bind is the address the server binds ("127.0.0.1", "::1" or the
// --insecure-remote address).
func (s *Server) Bind() string { return s.bind }

// Listen binds the address and port and fixes the Host set.
func (s *Server) Listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(s.bind, strconv.Itoa(s.o.Port)))
	if err != nil {
		return nil, err
	}
	s.bound(ln.Addr().(*net.TCPAddr).Port)
	return ln, nil
}

// bound records the port: the allowed Host values are the three loopback
// names with it, and the remote address when there is one.
func (s *Server) bound(port int) {
	s.port = port
	p := strconv.Itoa(port)
	s.hosts = map[string]bool{"127.0.0.1:" + p: true, "localhost:" + p: true, "[::1]:" + p: true}
	if s.remote {
		s.hosts[net.JoinHostPort(s.bind, p)] = true
	}
	if u, err := url.Parse(s.o.Origin); err == nil && s.o.Origin != "" {
		s.hosts[u.Host] = true
	}
}

// URL is the address printed to the terminal, with the token:
// http://127.0.0.1:<port>/?t=<token>.
func (s *Server) URL() string { return baseURL(s.bind, s.port) + "/?t=" + s.token }

// Addr is the server's address without the token.
func (s *Server) Addr() string { return baseURL(s.bind, s.port) }

// LaunchURL is the address handed to the browser launcher:
// http://127.0.0.1:<port>/?c=<code>, with a new single-use code that
// expires launchCodeTTL from now. A launcher's argv is readable by every
// local user (/proc/<pid>/cmdline, and a browser it starts keeps it for
// its whole session), so it never carries the token.
func (s *Server) LaunchURL() (string, error) {
	var b [32]byte
	if _, err := io.ReadFull(s.d.Rand, b[:]); err != nil {
		return "", fmt.Errorf("cairn web cannot make a launch code: %w", err)
	}
	code := base64.RawURLEncoding.EncodeToString(b[:])
	s.mu.Lock()
	s.codes[code] = s.d.Now().Add(launchCodeTTL)
	s.mu.Unlock()
	return baseURL(s.bind, s.port) + "/?c=" + code, nil
}

// redeem spends a launch code: true once for an unexpired code. Expired
// codes are dropped; each is compared in constant time.
func (s *Server) redeem(got string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.d.Now()
	ok := false
	for code, exp := range s.codes {
		if now.After(exp) {
			delete(s.codes, code)
			continue
		}
		if tokenEqual(got, code) {
			delete(s.codes, code)
			ok = true
		}
	}
	return ok
}

// baseURL is http://<host>:<port> of a server bound to bind (an
// unspecified or empty bind is reached on 127.0.0.1).
func baseURL(bind string, port int) string {
	host := bind
	if ip := net.ParseIP(bind); bind == "" || ip == nil || ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port))
}

// CanonicalListen is the address cairn web binds for a --listen value
// (127.0.0.1 for ""), as the runtime file records it.
func CanonicalListen(addr string) (string, error) {
	bind, _, err := parseListen(addr)
	return bind, err
}

// HTTPServer is the http.Server for Handler with the limits of spec §8.3;
// net/http's own log goes to stderr with the token masked.
func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          s.errLog,
	}
}

// Serve serves ln until ctx ends, then shuts down within 5 s: the event
// streams, which never go idle, are closed first and the poller stopped.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	hs := s.HTTPServer()
	done := make(chan error, 1)
	go func() { done <- hs.Serve(ln) }()
	defer s.events.Close()
	defer s.waitImport()
	defer s.stopJobs()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	s.events.Close()
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	err := hs.Shutdown(sctx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = hs.Close()
	}
	if serr := <-done; !errors.Is(serr, http.ErrServerClosed) && err == nil {
		err = serr
	}
	return err
}

// Handler is every route behind the middleware, outer to inner: headers
// (every response) → concurrency cap → body cap → Host check → token →
// write checks → routes.
func (s *Server) Handler() http.Handler { return s.chain(s.routes()) }

// chain wraps inner in the middleware of Handler.
func (s *Server) chain(inner http.Handler) http.Handler {
	return withHeaders(s.capConcurrency(s.capBody(s.checkHost(s.checkToken(s.checkWrite(inner))))))
}

// routes are the pages, the API and the actions; the only writes are
// POST /actions/{id} and POST /jobs/{n}/cancel.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	s.appRoutes(mux)
	mux.HandleFunc("GET /api/v1/{name...}", s.api)
	if s.d.Hub != nil {
		hub := http.StripPrefix(hubPrefix, s.d.Hub)
		for _, m := range []string{"GET", "POST", "DELETE"} {
			mux.Handle(m+" "+hubPrefix+"/", hub)
		}
	}
	mux.HandleFunc("GET /events", s.serveEvents)
	mux.HandleFunc("GET /static/{name}", s.static)
	mux.HandleFunc(staticJSPattern, s.static)
	mux.HandleFunc(staticHubPattern, s.static)
	mux.HandleFunc("GET /sw.js", s.pwaFile("sw.js"))
	mux.HandleFunc("GET /manifest.webmanifest", s.pwaFile("manifest.webmanifest"))
	mux.HandleFunc("GET /actions/{id}", s.actionPage)
	mux.HandleFunc("POST /actions/{id}", s.actionRun)
	mux.HandleFunc("GET /jobs/{n}", s.jobPage)
	mux.HandleFunc("POST /jobs/{n}/cancel", s.jobCancel)
	mux.HandleFunc("GET /{screen}", s.page)
	mux.HandleFunc("GET /{screen}/{id...}", s.page)
	return mux
}

// screenOf is the screen whose id is exactly name.
func screenOf(name string) (view.ScreenID, bool) {
	for _, id := range view.Screens {
		if string(id) == name {
			return id, true
		}
	}
	return "", false
}

// notFound answers an unknown page.
func notFound(w http.ResponseWriter) {
	http.Error(w, view.WebNotFound, http.StatusNotFound)
}

// scrubWriter masks the secrets in what net/http logs.
type scrubWriter struct {
	w       io.Writer
	secrets []string
}

func (s *scrubWriter) Write(p []byte) (int, error) {
	out := string(p)
	for _, sec := range s.secrets {
		if len(sec) > 0 {
			out = strings.ReplaceAll(out, sec, "<redacted>")
		}
	}
	if _, err := io.WriteString(s.w, out); err != nil {
		return 0, err
	}
	return len(p), nil
}
