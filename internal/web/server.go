// Package web serves cairn web: the dashboard over the same read models as
// the terminal UI, on a loopback port, behind a per-launch token (spec §8.3).
package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/run"
	"github.com/mrqwer/cairn/internal/xdg"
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
}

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

	mu    sync.Mutex
	codes map[string]time.Time // unused launch codes → expiry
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
	var b [32]byte
	if _, err := io.ReadFull(d.Rand, b[:]); err != nil {
		return nil, fmt.Errorf("cairn web cannot make its token: %w", err)
	}
	s := &Server{o: o, d: d, bind: bind, remote: remote, token: base64.RawURLEncoding.EncodeToString(b[:]),
		slots: make(chan struct{}, maxInFlight), bodyTimeout: bodyTimeout, codes: map[string]time.Time{}}
	s.csrf = CSRF(s.token)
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
}

// URL is the address printed to the terminal, with the token:
// http://127.0.0.1:<port>/?t=<token>.
func (s *Server) URL() string { return baseURL(s.bind, s.port) + "/?t=" + s.token }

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

// Serve serves ln until ctx ends, then shuts down within 5 s.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	hs := s.HTTPServer()
	done := make(chan error, 1)
	go func() { done <- hs.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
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

// routes are the pages and the API.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.root)
	mux.HandleFunc("GET /api/v1/status", s.apiStatus)
	mux.HandleFunc("GET /{screen}", s.page)
	return mux
}

// root sends the browser to the start screen.
func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/"+string(view.StartScreen(r.Context(), s.d.Source)), http.StatusSeeOther)
}

// pageTmpl is the minimal page of a screen; the full pages replace it.
var pageTmpl = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>{{.Title}} · cairn</title></head>
<body><nav>{{range .Nav}}<a href="/{{.ID}}">{{.Title}}</a> {{end}}</nav><h1>{{.Title}}</h1></body></html>
`))

type navItem struct{ ID, Title string }

// page is a screen's page.
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	id, ok := screenOf(r.PathValue("screen"))
	if !ok {
		notFound(w)
		return
	}
	nav := make([]navItem, len(view.Screens))
	for i, sc := range view.Screens {
		nav[i] = navItem{string(sc), sc.Title()}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.Execute(w, struct {
		Title string
		Nav   []navItem
	}{id.Title(), nav})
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

// apiStatus is status --json.
func (s *Server) apiStatus(w http.ResponseWriter, r *http.Request) {
	wd, err := s.d.Source.Workspace(r.Context())
	if err != nil {
		jsonError(w, http.StatusInternalServerError, view.Safe(err.Error()), view.FixWorkspace)
		return
	}
	if wd.SnapErr != nil {
		jsonError(w, http.StatusInternalServerError, "cannot read tmux: "+view.Safe(wd.SnapErr.Error()), view.FixWorkspace)
		return
	}
	ws := wd.WS
	if ws == nil {
		ws = &view.Workspace{}
	}
	// The workspace status does not depend on the agents store (as in the
	// CLI, whose read error goes to stderr).
	ast, _ := s.d.Source.Agents(r.Context())
	if ast.Counts == nil {
		ast = view.AgentsStatus{Counts: map[string]int{}, Waiting: []view.WaitingConv{}, Risky: []view.RiskyConv{}}
	}
	writeJSON(w, http.StatusOK, view.StatusJSON{Projects: view.StatusRows(ws, wd.Snap, wd.Ops), LoadErrors: view.LoadErrorsJSON(ws), Agents: ast})
}

// writeJSON writes v as the CLI's --json does (two-space indent).
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// jsonError is {"error": ..., "fix": ...} with code.
func jsonError(w http.ResponseWriter, code int, msg, fix string) {
	writeJSON(w, code, struct {
		Error string `json:"error"`
		Fix   string `json:"fix"`
	}{msg, fix})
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
