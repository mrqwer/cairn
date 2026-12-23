package web

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/viewtest"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// wantHeaders are the headers every response carries (spec §8.3).
var wantHeaders = map[string]string{
	"Content-Security-Policy":      "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; manifest-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
	"X-Content-Type-Options":       "nosniff",
	"Referrer-Policy":              "same-origin",
	"Cross-Origin-Opener-Policy":   "same-origin",
	"Cross-Origin-Resource-Policy": "same-origin",
	"Cache-Control":                "no-store",
}

// syncBuf is a bytes.Buffer safe for the server's goroutines.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// testDirs are XDG dirs under a temp dir (nothing real is read).
func testDirs(t *testing.T) xdg.Dirs {
	t.Helper()
	d := t.TempDir()
	return xdg.Dirs{Home: d, Config: filepath.Join(d, "config", "cairn"), State: filepath.Join(d, "state", "cairn"),
		Data: filepath.Join(d, "data", "cairn"), Cache: filepath.Join(d, "cache", "cairn"), Runtime: filepath.Join(d, "run", "cairn")}
}

// live is a server on an ephemeral 127.0.0.1 port.
type live struct {
	s      *Server
	port   int
	addr   string // 127.0.0.1:<port>, what the client dials
	stderr *syncBuf
}

func newServer(t *testing.T, o Options, src view.Source) (*Server, *syncBuf) {
	t.Helper()
	if src == nil {
		src = &viewtest.Fake{}
	}
	errb := &syncBuf{}
	s, err := New(o, Deps{Source: src, Dirs: testDirs(t), Now: time.Now, Stderr: errb})
	if err != nil {
		t.Fatal(err)
	}
	// Pages wait for their data: a slow test machine (-race) must not
	// turn a page into its loading state; the loading tests shorten it.
	s.loadWait = time.Minute
	return s, errb
}

// start serves a new server on 127.0.0.1:0. At the end of the test the
// server's stderr must not hold the token.
func start(t *testing.T, o Options, src view.Source) *live {
	t.Helper()
	return startWith(t, o, src, nil)
}

// startWith is start with set applied to the server before it serves.
func startWith(t *testing.T, o Options, src view.Source, set func(*Server)) *live {
	t.Helper()
	s, errb := newServer(t, o, src)
	if set != nil {
		set(s)
	}
	ln, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	hs := s.HTTPServer()
	go func() { _ = hs.Serve(ln) }()
	t.Cleanup(func() {
		_ = hs.Close()
		// hs.Close does not wait for handlers: an event stream's poller or
		// bus reader may still write below the runtime dir. Close the
		// broker as Serve does; it waits for them.
		s.events.Close()
		// As Serve does on its way out, and then wait: a job's child or
		// the import still running would write into the test's
		// directories while they are removed.
		s.stopJobs()
		if s.d.Runner != nil {
			for end := time.Now().Add(5 * time.Second); s.d.Runner.Busy() != nil && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
		}
		s.waitImport()
		if strings.Contains(errb.String(), s.token) {
			t.Errorf("the token reached stderr:\n%s", errb.String())
		}
	})
	port := ln.Addr().(*net.TCPAddr).Port
	return &live{s: s, port: port, addr: "127.0.0.1:" + strconv.Itoa(port), stderr: errb}
}

// noFollow is a client that never follows redirects and keeps no cookies.
var noFollow = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout:       10 * time.Second,
}

// do sends method path to l with Host host ("" = l.addr) and the headers
// and body given, and returns the response with its body read.
func (l *live) do(t *testing.T, method, path, host string, hdr map[string]string, body io.Reader) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+l.addr+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := noFollow.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b)
}

// raw writes req as is on a new connection to l and reads one response:
// for what the Go client will not send (empty Host, uncleaned paths).
func (l *live) raw(t *testing.T, req string) (*http.Response, string) {
	t.Helper()
	c, err := net.DialTimeout("tcp", l.addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, req); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (l *live) bearer() map[string]string {
	return map[string]string{"Authorization": "Bearer " + l.s.token}
}

func (l *live) cookie() map[string]string {
	return map[string]string{"Cookie": "cairn_" + strconv.Itoa(l.port) + "=" + l.s.token}
}

func checkHeaders(t *testing.T, what string, h http.Header) {
	t.Helper()
	for k, v := range wantHeaders {
		if got := h.Values(k); len(got) != 1 || got[0] != v {
			t.Errorf("%s: %s = %q, want %q", what, k, got, v)
		}
	}
	if h.Get("Access-Control-Allow-Origin") != "" || h.Get("Access-Control-Allow-Credentials") != "" {
		t.Errorf("%s: CORS headers %v", what, h)
	}
}

func TestWrongHost421(t *testing.T) {
	l := start(t, Options{}, nil)
	p := strconv.Itoa(l.port)
	other := strconv.Itoa(l.port%60000 + 1)
	for _, host := range []string{
		"evil.example:" + p, "evil.com", "evil.com:" + p, "127.0.0.1.evil.com:" + p, "localhost.evil.com:" + p,
		"127.0.0.1:" + other, "localhost:" + other, "[::1]:" + other, "127.0.0.1", "localhost", "[::1]",
		"LOCALHOST:" + p, "127.0.0.1:" + p + ".", "127.0.0.2:" + p, "0.0.0.0:" + p, "[::ffff:127.0.0.1]:" + p,
		"127.1:" + p, "2130706433:" + p,
	} {
		// The right credentials do not help a rebound name.
		for _, hdr := range []map[string]string{nil, l.cookie(), l.bearer()} {
			resp, body := l.do(t, http.MethodGet, "/api/v1/status", host, hdr, nil)
			if resp.StatusCode != http.StatusMisdirectedRequest {
				t.Errorf("Host %q: %d %s", host, resp.StatusCode, body)
				continue
			}
			checkHeaders(t, "421 "+host, resp.Header)
			if strings.Contains(body, l.s.token) || resp.Header.Get("Set-Cookie") != "" {
				t.Errorf("Host %q: 421 leaks: %v %s", host, resp.Header, body)
			}
		}
		resp, _ := l.do(t, http.MethodGet, "/?t="+l.s.token, host, nil, nil)
		if resp.StatusCode != http.StatusMisdirectedRequest || resp.Header.Get("Set-Cookie") != "" {
			t.Errorf("Host %q with ?t=: %d %v", host, resp.StatusCode, resp.Header)
		}
	}
	// An empty Host (HTTP/1.1 with an empty header, HTTP/1.0 with none).
	for _, req := range []string{
		"GET /api/v1/status HTTP/1.1\r\nHost: \r\nAuthorization: Bearer " + l.s.token + "\r\nConnection: close\r\n\r\n",
		"GET /api/v1/status HTTP/1.0\r\nAuthorization: Bearer " + l.s.token + "\r\n\r\n",
		// An absolute request URI names another host.
		"GET http://evil.example:" + p + "/api/v1/status HTTP/1.1\r\nHost: 127.0.0.1:" + p + "\r\nAuthorization: Bearer " + l.s.token + "\r\nConnection: close\r\n\r\n",
	} {
		resp, _ := l.raw(t, req)
		if resp.StatusCode != http.StatusMisdirectedRequest {
			t.Errorf("%q: %d", req, resp.StatusCode)
		}
		checkHeaders(t, "421 raw", resp.Header)
	}
}

func TestLocalhostAndIPBothAccepted(t *testing.T) {
	l := start(t, Options{}, nil)
	p := strconv.Itoa(l.port)
	for _, host := range []string{"127.0.0.1:" + p, "localhost:" + p, "[::1]:" + p} {
		resp, body := l.do(t, http.MethodGet, "/api/v1/status", host, l.bearer(), nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("Host %q: %d %s", host, resp.StatusCode, body)
		}
		resp, _ = l.do(t, http.MethodGet, "/workspaces", host, l.cookie(), nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("Host %q with cookie: %d", host, resp.StatusCode)
		}
	}
}

func TestNoTokenIs401Everywhere(t *testing.T) {
	l := start(t, Options{}, nil)
	for _, path := range []string{"/", "/workspaces", "/tasks", "/api/v1/status", "/events", "/static/x", "/static/cairn.css", "/nope", "/api/v1/nope"} {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions} {
			resp, body := l.do(t, method, path, "", map[string]string{"Origin": "http://" + l.addr}, nil)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s %s: %d", method, path, resp.StatusCode)
				continue
			}
			checkHeaders(t, "401 "+path, resp.Header)
			if method != http.MethodHead && body != unauthorizedPage {
				t.Errorf("%s %s: body %q", method, path, body)
			}
			if resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("WWW-Authenticate") != "" && strings.Contains(resp.Header.Get("WWW-Authenticate"), l.s.token) {
				t.Errorf("%s %s: %v", method, path, resp.Header)
			}
		}
	}
	// The page says where the token is and offers the pairing-code form,
	// nothing else: no link, no script, no token.
	if !strings.Contains(unauthorizedPage, view.WebOpenURL) || strings.Contains(unauthorizedPage, "<script") ||
		strings.Contains(unauthorizedPage, "<a ") || strings.Contains(unauthorizedPage, l.s.token) {
		t.Fatalf("401 page: %s", unauthorizedPage)
	}
	// Credentials that are not the token.
	for _, hdr := range []map[string]string{
		{"Cookie": "cairn_" + strconv.Itoa(l.port) + "="},
		{"Cookie": "cairn_" + strconv.Itoa(l.port) + "=" + l.s.token[:len(l.s.token)-1]},
		{"Cookie": "cairn_" + strconv.Itoa(l.port) + "=" + l.s.token + "x"},
		{"Cookie": "cairn=" + l.s.token},
		{"Cookie": "cairn_" + strconv.Itoa(l.port) + "=" + strings.ToUpper(l.s.token)},
		{"Authorization": "Bearer"},
		{"Authorization": "Bearer "},
		{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte("x:"+l.s.token))},
		{"Authorization": l.s.token},
		{"X-Cairn-Token": l.s.token},
	} {
		resp, body := l.do(t, http.MethodGet, "/api/v1/status", "", hdr, nil)
		if resp.StatusCode != http.StatusUnauthorized || body != unauthorizedPage {
			t.Errorf("%v: %d %s", hdr, resp.StatusCode, body)
		}
	}
}

func TestTokenQuerySetsCookieAnd303(t *testing.T) {
	l := start(t, Options{}, nil)
	name := "cairn_" + strconv.Itoa(l.port)
	for _, c := range []struct{ path, want string }{
		{"/?t=" + l.s.token, "/"},
		{"/workspaces?t=" + l.s.token, "/workspaces"},
		{"/workspaces?x=1&t=" + l.s.token + "&y=%3Cb%3E", "/workspaces?x=1&y=%3Cb%3E"},
		{"/api/v1/status?t=" + l.s.token, "/api/v1/status"},
	} {
		resp, body := l.do(t, http.MethodGet, c.path, "", nil, nil)
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", c.path, resp.StatusCode, body)
		}
		checkHeaders(t, "303", resp.Header)
		loc := resp.Header.Get("Location")
		if loc != c.want || strings.Contains(loc, "t=") || strings.Contains(body, l.s.token) {
			t.Errorf("%s: Location %q body %q", c.path, loc, body)
		}
		cs := resp.Cookies()
		if len(cs) != 1 {
			t.Fatalf("cookies %v", resp.Header.Values("Set-Cookie"))
		}
		ck := cs[0]
		if ck.Name != name || ck.Value != l.s.token || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" ||
			ck.Domain != "" || ck.MaxAge != 0 || !ck.Expires.IsZero() {
			t.Errorf("cookie %+v (%q)", ck, resp.Header.Get("Set-Cookie"))
		}
	}
	// The redirect never leaves the origin: a path that a browser reads as
	// another host is answered with /.
	for _, p := range []string{"//evil.example/", "///evil.example/", "/\\evil.example/", "//evil.example/x?y=1"} {
		sep := "?"
		if strings.Contains(p, "?") {
			sep = "&"
		}
		resp, _ := l.raw(t, "GET "+p+sep+"t="+l.s.token+" HTTP/1.1\r\nHost: "+l.addr+"\r\nConnection: close\r\n\r\n")
		loc := resp.Header.Get("Location")
		if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") || strings.HasPrefix(loc, "/\\") {
			t.Errorf("%s: %d Location %q", p, resp.StatusCode, loc)
		}
		u, err := url.Parse(loc)
		if err != nil || u.Host != "" {
			t.Errorf("%s: Location %q leaves the origin", p, loc)
		}
	}
	// With the cookie the page opens; the token never appears in the page
	// (no Referer can carry it: the URL has none, and same-origin sends
	// none to another site).
	resp, body := l.do(t, http.MethodGet, "/workspaces", "", l.cookie(), nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(body, l.s.token) || resp.Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("%d %v %s", resp.StatusCode, resp.Header, body)
	}
}

func TestWrongTokenQuery401(t *testing.T) {
	l := start(t, Options{}, nil)
	for _, q := range []string{"t=", "t=wrong", "t=" + l.s.token + "x", "t=" + l.s.token[:10], "t=" + l.s.token + "&t=" + l.s.token,
		"t=" + l.s.token + "&t=wrong", "t=wrong&t=" + l.s.token, "t=%00" + l.s.token} {
		for _, hdr := range []map[string]string{nil, l.cookie(), l.bearer()} {
			resp, body := l.do(t, http.MethodGet, "/workspaces?"+q, "", hdr, nil)
			if resp.StatusCode != http.StatusUnauthorized || body != unauthorizedPage || resp.Header.Get("Set-Cookie") != "" {
				t.Errorf("?%s %v: %d %v %s", q, hdr, resp.StatusCode, resp.Header, body)
			}
		}
	}
}

func TestBearerAccepted(t *testing.T) {
	l := start(t, Options{}, nil)
	for _, v := range []string{"Bearer " + l.s.token, "bearer " + l.s.token, "BEARER " + l.s.token} {
		resp, body := l.do(t, http.MethodGet, "/api/v1/status", "", map[string]string{"Authorization": v}, nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%q: %d %v %s", v, resp.StatusCode, resp.Header, body)
		}
		if resp.Header.Get("Set-Cookie") != "" {
			t.Errorf("bearer set a cookie")
		}
	}
	// A wrong bearer is refused even beside the right cookie: an explicit
	// credential is never overridden.
	hdr := l.cookie()
	hdr["Authorization"] = "Bearer wrong"
	if resp, _ := l.do(t, http.MethodGet, "/api/v1/status", "", hdr, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong bearer + cookie: %d", resp.StatusCode)
	}
}

func TestCookieNamePerPort(t *testing.T) {
	a := start(t, Options{}, nil)
	b := start(t, Options{}, nil)
	if a.s.token == b.s.token {
		t.Fatal("two launches share a token")
	}
	// Browsers do not separate cookies by port: b receives a's cookie too.
	for _, ck := range []string{
		"cairn_" + strconv.Itoa(a.port) + "=" + a.s.token,
		"cairn_" + strconv.Itoa(b.port) + "=" + a.s.token,
	} {
		resp, _ := b.do(t, http.MethodGet, "/api/v1/status", "", map[string]string{"Cookie": ck}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("b accepted %q: %d", ck, resp.StatusCode)
		}
	}
	// Both cookies present: each server reads its own.
	both := "cairn_" + strconv.Itoa(a.port) + "=" + a.s.token + "; cairn_" + strconv.Itoa(b.port) + "=" + b.s.token
	for _, l := range []*live{a, b} {
		if resp, _ := l.do(t, http.MethodGet, "/api/v1/status", "", map[string]string{"Cookie": both}, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("port %d with both cookies: %d", l.port, resp.StatusCode)
		}
	}
	if a.s.cookieName() == b.s.cookieName() {
		t.Fatal("same cookie name")
	}
}

// blocker is an inner handler that holds each request until release.
type blocker struct {
	in      chan struct{}
	release chan struct{}
}

func (b *blocker) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	b.in <- struct{}{}
	<-b.release
	w.WriteHeader(http.StatusOK)
}

func TestHeadersOnEveryResponse(t *testing.T) {
	l := start(t, Options{}, nil)
	p := strconv.Itoa(l.port)
	origin := map[string]string{"Origin": "http://" + l.addr}
	cases := []struct {
		name   string
		method string
		path   string
		host   string
		hdr    map[string]string
		code   int
	}{
		{"page", http.MethodGet, "/workspaces", "", l.cookie(), 200},
		{"api", http.MethodGet, "/api/v1/status", "", l.bearer(), 200},
		{"root", http.MethodGet, "/", "", l.cookie(), 200},
		{"token", http.MethodGet, "/?t=" + l.s.token, "", nil, 303},
		{"no token", http.MethodGet, "/workspaces", "", nil, 401},
		{"unknown", http.MethodGet, "/nope", "", l.cookie(), 404},
		{"unknown api", http.MethodGet, "/api/v1/nope", "", l.bearer(), 404},
		{"host", http.MethodGet, "/", "evil.example:" + p, nil, 421},
		{"post no origin", http.MethodPost, "/workspaces", "", l.cookie(), 403},
		{"post bad origin", http.MethodPost, "/workspaces", "", merge(l.cookie(), map[string]string{"Origin": "http://evil.example"}), 403},
		{"method", http.MethodPut, "/workspaces", "", merge(l.cookie(), origin), 403},
	}
	for _, c := range cases {
		resp, _ := l.do(t, c.method, c.path, c.host, c.hdr, nil)
		if resp.StatusCode != c.code {
			t.Errorf("%s: %d, want %d", c.name, resp.StatusCode, c.code)
		}
		checkHeaders(t, c.name, resp.Header)
	}
	// 413 and 503 through the same chain. The client must read the 413,
	// not a reset of its unfinished upload: repeated, since the reset was
	// a race.
	for i := range 50 {
		resp, _ := l.do(t, http.MethodPost, "/workspaces", "", merge(l.cookie(), origin), bytes.NewReader(make([]byte, maxBody+1)))
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("413 (try %d): %d", i, resp.StatusCode)
		}
		checkHeaders(t, "413", resp.Header)
	}
	s, _ := newServer(t, Options{}, nil)
	s.bound(8000)
	b := &blocker{in: make(chan struct{}, maxInFlight), release: make(chan struct{})}
	h := s.chain(b)
	var wg sync.WaitGroup
	for range maxInFlight {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.ServeHTTP(httptest.NewRecorder(), authed(s, httptest.NewRequest(http.MethodGet, "/", nil)))
		}()
		<-b.in
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authed(s, httptest.NewRequest(http.MethodGet, "/", nil)))
	close(b.release)
	wg.Wait()
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("503: %d", rec.Code)
	}
	checkHeaders(t, "503", rec.Header())
}

func merge(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// authed gives r this server's Host and token.
func authed(s *Server, r *http.Request) *http.Request {
	r.Host = "127.0.0.1:" + strconv.Itoa(s.port)
	r.Header.Set("Authorization", "Bearer "+s.token)
	return r
}

func TestBodyAndHeaderLimits(t *testing.T) {
	s, _ := newServer(t, Options{}, nil)
	hs := s.HTTPServer()
	if hs.ReadHeaderTimeout != 5*time.Second || hs.IdleTimeout != 60*time.Second || hs.MaxHeaderBytes != 16<<10 {
		t.Fatalf("server limits %v %v %d", hs.ReadHeaderTimeout, hs.IdleTimeout, hs.MaxHeaderBytes)
	}
	if maxBody != 64<<10 || maxInFlight != 32 {
		t.Fatalf("limits %d %d", maxBody, maxInFlight)
	}
	// A declared length over the limit is refused before anything reads.
	s.bound(8000)
	var read []error
	var mu sync.Mutex
	h := s.chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.Copy(io.Discard, r.Body)
		mu.Lock()
		read = append(read, err)
		mu.Unlock()
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, view.WebTooLarge, http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authed(s, httptest.NewRequest(http.MethodGet, "/", bytes.NewReader(make([]byte, maxBody+1)))))
	if rec.Code != http.StatusRequestEntityTooLarge || len(read) != 0 {
		t.Fatalf("declared over limit: %d, inner read %v", rec.Code, read)
	}
	// The middleware reads that body to its end before the 413, so the
	// client's upload is not reset and it reads the answer; a body over
	// twice the cap is not read at all.
	for _, c := range []struct {
		size int
		left int
	}{{maxBody + 1, 0}, {2 * maxBody, 0}, {2*maxBody + 1, 2*maxBody + 1}} {
		body := bytes.NewReader(make([]byte, c.size))
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, authed(s, httptest.NewRequest(http.MethodPost, "/", body)))
		if rec.Code != http.StatusRequestEntityTooLarge || body.Len() != c.left || len(read) != 0 {
			t.Fatalf("drain %d: %d, %d bytes left, want %d", c.size, rec.Code, body.Len(), c.left)
		}
	}
	// A body without a declared length is cut at the limit.
	req := authed(s, httptest.NewRequest(http.MethodGet, "/", io.MultiReader(bytes.NewReader(make([]byte, maxBody)), strings.NewReader("x"))))
	req.ContentLength = -1
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || len(read) != 1 || read[0] == nil {
		t.Fatalf("chunked over limit: %d %v", rec.Code, read)
	}
	// Exactly the limit passes.
	req = authed(s, httptest.NewRequest(http.MethodGet, "/", bytes.NewReader(make([]byte, maxBody))))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || read[1] != nil {
		t.Fatalf("at the limit: %d %v", rec.Code, read)
	}
	// Headers over 16 KiB are refused by the server itself.
	l := start(t, Options{}, nil)
	resp, _ := l.raw(t, "GET /api/v1/status HTTP/1.1\r\nHost: "+l.addr+"\r\nAuthorization: Bearer "+l.s.token+
		"\r\nX-Big: "+strings.Repeat("a", 20<<10)+"\r\nConnection: close\r\n\r\n")
	if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("big header: %d", resp.StatusCode)
	}
	// A real chunked POST over the limit through the whole server.
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write(make([]byte, maxBody+10))
		_ = pw.Close()
	}()
	resp, _ = l.do(t, http.MethodPost, "/workspaces", "", merge(l.cookie(), map[string]string{"Origin": "http://" + l.addr,
		"Content-Type": "application/x-www-form-urlencoded"}), pr)
	if resp.StatusCode != http.StatusRequestEntityTooLarge && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("chunked POST over limit: %d", resp.StatusCode)
	}
}

func TestConcurrencyCap503(t *testing.T) {
	s, _ := newServer(t, Options{}, nil)
	s.bound(8000)
	b := &blocker{in: make(chan struct{}, maxInFlight), release: make(chan struct{})}
	h := s.chain(b)
	var wg sync.WaitGroup
	codes := make([]int, maxInFlight)
	for i := range maxInFlight {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, authed(s, httptest.NewRequest(http.MethodGet, "/", nil)))
			codes[i] = rec.Code
		}()
		<-b.in
	}
	// The 33rd is refused at once, even without a token or with a bad
	// Host (the cap is outside every other check).
	for _, r := range []*http.Request{authed(s, httptest.NewRequest(http.MethodGet, "/", nil)), httptest.NewRequest(http.MethodGet, "/", nil)} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), view.WebBusy) {
			t.Fatalf("over the cap: %d %s", rec.Code, rec.Body)
		}
	}
	close(b.release)
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusOK {
			t.Fatalf("request %d: %d", i, c)
		}
	}
	// Slots are given back.
	b2 := &blocker{in: make(chan struct{}, 1), release: make(chan struct{})}
	close(b2.release)
	h = s.chain(b2)
	for range 2 * maxInFlight {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, authed(s, httptest.NewRequest(http.MethodGet, "/", nil)))
		<-b2.in
		if rec.Code != http.StatusOK {
			t.Fatalf("after release: %d", rec.Code)
		}
	}
}

func TestPOSTNeedsOriginSameSiteCSRF(t *testing.T) {
	l := start(t, Options{}, nil)
	own := "http://" + l.addr
	csrf := CSRF(l.s.token)
	form := func(v url.Values) io.Reader { return strings.NewReader(v.Encode()) }
	ct := "application/x-www-form-urlencoded"
	cases := []struct {
		name string
		path string
		hdr  map[string]string
		body io.Reader
	}{
		{"no origin", "/workspaces", map[string]string{"Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"foreign origin", "/workspaces", map[string]string{"Origin": "http://evil.example", "Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"rebound origin", "/workspaces", map[string]string{"Origin": "http://127.0.0.1.evil.com:" + strconv.Itoa(l.port), "Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"null origin", "/workspaces", map[string]string{"Origin": "null", "Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"https origin", "/workspaces", map[string]string{"Origin": "https://" + l.addr, "Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"origin with path", "/workspaces", map[string]string{"Origin": own + "/", "Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"other port origin", "/workspaces", map[string]string{"Origin": "http://127.0.0.1:" + strconv.Itoa(l.port%60000+1), "Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"cross-site", "/workspaces", map[string]string{"Origin": own, "Sec-Fetch-Site": "cross-site", "Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"same-site", "/workspaces", map[string]string{"Origin": own, "Sec-Fetch-Site": "same-site", "Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"none", "/workspaces", map[string]string{"Origin": own, "Sec-Fetch-Site": "none", "Content-Type": ct}, form(url.Values{"csrf": {csrf}})},
		{"no csrf", "/workspaces", map[string]string{"Origin": own, "Content-Type": ct}, form(url.Values{"x": {"1"}})},
		{"wrong csrf", "/workspaces", map[string]string{"Origin": own, "Content-Type": ct}, form(url.Values{"csrf": {CSRF("other")}})},
		{"token as csrf", "/workspaces", map[string]string{"Origin": own, "Content-Type": ct}, form(url.Values{"csrf": {l.s.token}})},
		{"two csrf", "/workspaces", map[string]string{"Origin": own, "Content-Type": ct}, form(url.Values{"csrf": {csrf, "x"}})},
		{"csrf in query", "/workspaces?csrf=" + csrf, map[string]string{"Origin": own, "Content-Type": ct}, form(url.Values{"x": {"1"}})},
		{"csrf as json", "/workspaces", map[string]string{"Origin": own, "Content-Type": "application/json"}, strings.NewReader(`{"csrf":"` + csrf + `"}`)},
		{"csrf multipart", "/workspaces", map[string]string{"Origin": own, "Content-Type": "multipart/form-data; boundary=x"},
			strings.NewReader("--x\r\nContent-Disposition: form-data; name=\"csrf\"\r\n\r\n" + csrf + "\r\n--x--\r\n")},
	}
	for _, c := range cases {
		for _, cred := range []map[string]string{l.cookie(), l.bearer()} {
			var body []byte
			if c.body != nil {
				body, _ = io.ReadAll(c.body)
			}
			c.body = bytes.NewReader(body)
			resp, rb := l.do(t, http.MethodPost, c.path, "", merge(cred, c.hdr), c.body)
			if resp.StatusCode != http.StatusForbidden || !strings.Contains(rb, view.WebForbidden) {
				t.Errorf("%s: %d %s", c.name, resp.StatusCode, rb)
			}
			c.body = bytes.NewReader(body)
		}
	}
	// Everything right passes the checks (and finds no POST route here).
	for _, site := range []string{"", "same-origin"} {
		hdr := merge(l.cookie(), map[string]string{"Origin": own, "Content-Type": ct})
		if site != "" {
			hdr["Sec-Fetch-Site"] = site
		}
		resp, body := l.do(t, http.MethodPost, "/workspaces", "", hdr, form(url.Values{"csrf": {csrf}}))
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("Sec-Fetch-Site %q: %d %s", site, resp.StatusCode, body)
		}
	}
	// The CSRF value is HMAC-SHA256(token, "csrf") in hex, and is not the
	// token.
	if len(csrf) != 64 || csrf == l.s.token || CSRF(l.s.token) != csrf || CSRF("a") == CSRF("b") {
		t.Fatalf("csrf %q", csrf)
	}
	mac := hmac.New(sha256.New, []byte(l.s.token))
	mac.Write([]byte("csrf"))
	if csrf != hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("csrf %q is not HMAC-SHA256(token, \"csrf\")", csrf)
	}
}

func TestNonLoopbackRefusesWithoutFlag(t *testing.T) {
	for _, addr := range []string{"0.0.0.0", "::", "[::]", "192.0.2.1", "127.0.0.2", "10.0.0.1", "::ffff:127.0.0.1"} {
		s, err := New(Options{Listen: addr}, Deps{Source: &viewtest.Fake{}, Dirs: testDirs(t), Stderr: io.Discard})
		if s != nil || !errors.Is(err, ErrRemoteNeedsFlag) {
			t.Errorf("%q: %v", addr, err)
			continue
		}
		if want := fmt.Sprintf(view.WebRemoteRefused, addr); err.Error() != want {
			t.Errorf("%q: %q, want %q", addr, err, want)
		}
	}
	for _, addr := range []string{"", "127.0.0.1", "::1", "[::1]"} {
		var errb syncBuf
		s, err := New(Options{Listen: addr}, Deps{Source: &viewtest.Fake{}, Dirs: testDirs(t), Stderr: &errb})
		if err != nil || s.ReadOnly() || errb.String() != "" {
			t.Errorf("%q: %v %v %q", addr, err, s != nil && s.ReadOnly(), errb.String())
		}
	}
	// Malformed addresses are refused, flag or not.
	for _, addr := range []string{"127.0.0.1:80", "[::1]:80", "localhost", "example.com", "a b", "-x", "fe80::1%eth0", "evil.example/x", "1.2.3.4\n", "[::1"} {
		for _, flag := range []bool{false, true} {
			if _, err := New(Options{Listen: addr, InsecureRemote: flag}, Deps{Source: &viewtest.Fake{}, Dirs: testDirs(t), Stderr: io.Discard}); err == nil {
				t.Errorf("%q (flag %v) accepted", addr, flag)
			}
		}
	}
	// The default bind is loopback.
	l := start(t, Options{}, nil)
	if !strings.HasPrefix(l.addr, "127.0.0.1:") {
		t.Fatal(l.addr)
	}
	s6, _ := newServer(t, Options{Listen: "::1"}, nil)
	ln, err := s6.Listen()
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	defer func() { _ = ln.Close() }()
	if ip := ln.Addr().(*net.TCPAddr).IP; !ip.Equal(net.IPv6loopback) {
		t.Fatalf("::1 bound %v", ip)
	}
	if got := s6.URL(); !strings.HasPrefix(got, "http://[::1]:") {
		t.Fatalf("URL %q", got)
	}
}

func TestInsecureRemoteForcesReadOnlyAndWarns(t *testing.T) {
	var errb syncBuf
	// 192.0.2.1 (TEST-NET-1) is never bound here: the Host set and the
	// read-only answer are checked through the handler.
	s, err := New(Options{Listen: "192.0.2.1", InsecureRemote: true}, Deps{Source: &viewtest.Fake{}, Dirs: testDirs(t), Stderr: &errb})
	if err != nil {
		t.Fatal(err)
	}
	if !s.ReadOnly() || errb.String() != fmt.Sprintf(view.WebRemoteWarning, "192.0.2.1")+"\n" {
		t.Fatalf("read-only %v, stderr %q", s.ReadOnly(), errb.String())
	}
	s.bound(8123)
	h := s.Handler()
	get := func(host string) int {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+s.token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code
	}
	for host, want := range map[string]int{"192.0.2.1:8123": 200, "127.0.0.1:8123": 200, "localhost:8123": 200, "[::1]:8123": 200,
		"192.0.2.1:8124": 421, "192.0.2.1": 421, "evil.example:8123": 421} {
		if got := get(host); got != want {
			t.Errorf("%s: %d, want %d", host, got, want)
		}
	}
	// Every write is refused, with every check passed.
	r := httptest.NewRequest(http.MethodPost, "/workspaces", strings.NewReader("csrf="+CSRF(s.token)))
	r.Host = "192.0.2.1:8123"
	r.Header.Set("Authorization", "Bearer "+s.token)
	r.Header.Set("Origin", "http://192.0.2.1:8123")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), view.WebReadOnly) {
		t.Fatalf("POST on remote: %d %s", rec.Code, rec.Body)
	}
	// --read-only alone refuses writes as well; the plain server does not
	// at this layer.
	ro, _ := newServer(t, Options{ReadOnly: true}, nil)
	if !ro.ReadOnly() {
		t.Fatal("--read-only lost")
	}
	// An IPv6 remote address is joined with brackets.
	s6, err := New(Options{Listen: "2001:db8::1", InsecureRemote: true}, Deps{Source: &viewtest.Fake{}, Dirs: testDirs(t), Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	s6.bound(9000)
	if !s6.hosts["[2001:db8::1]:9000"] || s6.URL() != "http://[2001:db8::1]:9000/?t="+s6.token {
		t.Fatalf("hosts %v URL %q", s6.hosts, s6.URL())
	}
}

func TestURLAndTokenFromRand(t *testing.T) {
	seed := bytes.Repeat([]byte{0xfb}, 32)
	s, err := New(Options{}, Deps{Source: &viewtest.Fake{}, Dirs: testDirs(t), Rand: bytes.NewReader(seed), Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	want := base64.RawURLEncoding.EncodeToString(seed)
	if s.token != want || s.Token() != want {
		t.Fatalf("token %q, want %q", s.token, want)
	}
	s.bound(4321)
	if got := s.URL(); got != "http://127.0.0.1:4321/?t="+want {
		t.Fatalf("URL %q", got)
	}
	// A short random source is an error, never a weak token.
	if _, err := New(Options{}, Deps{Source: &viewtest.Fake{}, Dirs: testDirs(t), Rand: bytes.NewReader(seed[:31]), Stderr: io.Discard}); err == nil {
		t.Fatal("short Rand accepted")
	}
	// The default source is crypto/rand: two servers differ.
	a, _ := newServer(t, Options{}, nil)
	b, _ := newServer(t, Options{}, nil)
	if a.token == b.token || len(a.token) != 43 {
		t.Fatalf("tokens %q %q", a.token, b.token)
	}
}

func TestTokenNeverLogged(t *testing.T) {
	l := start(t, Options{}, nil)
	// What net/http logs goes through the scrubber.
	l.s.HTTPServer().ErrorLog.Printf("http: something about /?t=%s and %s", l.s.token, CSRF(l.s.token))
	l.s.errLog.Printf("x %s", l.s.token)
	if out := l.stderr.String(); strings.Contains(out, l.s.token) || strings.Contains(out, CSRF(l.s.token)) || !strings.Contains(out, "something") {
		t.Fatalf("stderr %q", out)
	}
	// Requests carrying the token in every place write nothing.
	l.do(t, http.MethodGet, "/workspaces?t="+l.s.token, "", nil, nil)
	l.do(t, http.MethodGet, "/workspaces?t=x"+l.s.token, "", nil, nil)
	l.do(t, http.MethodGet, "/nope", "evil.example", l.bearer(), nil)
	if strings.Contains(l.stderr.String(), l.s.token) {
		t.Fatalf("stderr %q", l.stderr.String())
	}
}

func TestTokenCompareIsConstantTime(t *testing.T) {
	if tokenEqual("", "") || tokenEqual("a", "") || tokenEqual("", "a") || tokenEqual("ab", "a") || !tokenEqual("ab", "ab") {
		t.Fatal("tokenEqual")
	}
	// No source file of the package compares a secret with == or != (or
	// strings/bytes helpers); tokenEqual itself uses crypto/subtle.
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	secret := func(e ast.Expr) bool {
		var b strings.Builder
		ast.Inspect(e, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				b.WriteString(strings.ToLower(id.Name) + " ")
			}
			return true
		})
		s := b.String()
		return strings.Contains(s, "token") || strings.Contains(s, "csrf") || strings.Contains(s, "secret") || strings.Contains(s, "cookie")
	}
	usesSubtle := false
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncDecl:
				if n.Name.Name == "tokenEqual" {
					ast.Inspect(n, func(m ast.Node) bool {
						if sel, ok := m.(*ast.SelectorExpr); ok && sel.Sel.Name == "ConstantTimeCompare" {
							usesSubtle = true
						}
						return true
					})
				}
			case *ast.BinaryExpr:
				if (n.Op == token.EQL || n.Op == token.NEQ) && (secret(n.X) || secret(n.Y)) && !isLenOrEmpty(n) {
					t.Errorf("%s: secret compared with %s", fset.Position(n.Pos()), n.Op)
				}
			case *ast.CallExpr:
				if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
					if x, ok := sel.X.(*ast.Ident); ok && (x.Name == "strings" || x.Name == "bytes") &&
						(sel.Sel.Name == "EqualFold" || sel.Sel.Name == "Equal" || sel.Sel.Name == "Compare" || sel.Sel.Name == "HasPrefix") {
						for _, a := range n.Args {
							if secret(a) {
								t.Errorf("%s: secret compared with %s.%s", fset.Position(n.Pos()), x.Name, sel.Sel.Name)
							}
						}
					}
				}
			}
			return true
		})
	}
	if !usesSubtle {
		t.Fatal("tokenEqual does not use subtle.ConstantTimeCompare")
	}
}

// isLenOrEmpty allows comparing a length or emptiness, which every
// request reveals anyway (the token has a fixed length).
func isLenOrEmpty(b *ast.BinaryExpr) bool {
	for _, e := range []ast.Expr{b.X, b.Y} {
		if l, ok := e.(*ast.BasicLit); ok && (l.Value == `""` || l.Value == "0") {
			return true
		}
		if c, ok := e.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "len" {
				return true
			}
		}
		if id, ok := e.(*ast.Ident); ok && id.Name == "nil" {
			return true
		}
	}
	return false
}

func TestStaticPathTraversal(t *testing.T) {
	l := start(t, Options{}, nil)
	secretFile := filepath.Join(l.s.d.Dirs.Runtime, "..", "secret.txt")
	if err := os.MkdirAll(filepath.Dir(secretFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretFile, []byte("root:x:0:0"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/static/../../../../etc/passwd", "/static/..%2f..%2f..%2fetc%2fpasswd", "/static/%2e%2e/%2e%2e/etc/passwd",
		"/static/....//....//etc/passwd", "/static/..\\..\\etc\\passwd", "/../../../etc/passwd", "/static/%00", "/static//etc/passwd",
		"/static/" + secretFile, "/" + secretFile} {
		resp, body := l.raw(t, "GET "+p+" HTTP/1.1\r\nHost: "+l.addr+"\r\nAuthorization: Bearer "+l.s.token+"\r\nConnection: close\r\n\r\n")
		if resp.StatusCode == http.StatusOK || strings.Contains(body, "root:") {
			t.Errorf("%s: %d %q", p, resp.StatusCode, body)
		}
		if loc := resp.Header.Get("Location"); loc != "" && (!strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//")) {
			t.Errorf("%s: Location %q", p, loc)
		}
		checkHeaders(t, p, resp.Header)
	}
}

// TestRootIsTheApp: / is the app's shell, with the CSRF token for its
// writes, the theme and no inline script or style.
func TestRootIsTheApp(t *testing.T) {
	for _, o := range []Options{{}, {Theme: "auto", ReadOnly: true}} {
		l := start(t, o, &viewtest.Fake{})
		resp, body := l.do(t, http.MethodGet, "/", "", l.cookie(), nil)
		theme := "dark"
		if o.Theme == "auto" {
			theme = "auto"
		}
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, `data-theme="`+theme+`"`) ||
			!strings.Contains(body, `<script type="module" src="`+StaticPath("app.js")+`"></script>`) ||
			strings.Contains(body, "<script>") || strings.Contains(body, "style=") ||
			!strings.Contains(body, `name="cairn-readonly" content="`+strconv.FormatBool(o.ReadOnly)+`"`) {
			t.Errorf("%+v: %d %s", o, resp.StatusCode, body)
		}
		checkHeaders(t, "/", resp.Header)
	}
}

func TestScreenPagesAndStatusAPI(t *testing.T) {
	l := start(t, Options{}, nil)
	for _, id := range view.Screens {
		resp, body := l.do(t, http.MethodGet, "/"+string(id), "", l.cookie(), nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" ||
			!strings.Contains(body, "<title>"+id.Title()+" · cairn</title>") || strings.Contains(body, "<script>") ||
			strings.Count(body, "<script") != 1 || !strings.Contains(body, `<script src="`+StaticPath("cairn.js")+`" defer></script>`) {
			t.Errorf("%s: %d %v %s", id, resp.StatusCode, resp.Header, body)
		}
	}
	for _, p := range []string{"/Workspaces", "/WORKSPACES", "/workspaces/", "/favicon.ico", "/%3Cscript%3E"} {
		resp, body := l.do(t, http.MethodGet, p, "", l.cookie(), nil)
		if resp.StatusCode != http.StatusNotFound || strings.Contains(body, "<script") {
			t.Errorf("%s: %d %s", p, resp.StatusCode, body)
		}
	}
	resp, body := l.do(t, http.MethodGet, "/api/v1/status", "", l.bearer(), nil)
	var st view.StatusJSON
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" || json.Unmarshal([]byte(body), &st) != nil ||
		st.Projects == nil || st.LoadErrors == nil {
		t.Fatalf("%d %v %s", resp.StatusCode, resp.Header, body)
	}
	// A load error is a JSON error with a fix, never a page.
	bad := &viewtest.Fake{WSErr: errors.New("broken <b>")}
	lb := start(t, Options{}, bad)
	resp, body = lb.do(t, http.MethodGet, "/api/v1/status", "", lb.bearer(), nil)
	var e struct{ Error, Fix string }
	if resp.StatusCode != http.StatusInternalServerError || resp.Header.Get("Content-Type") != "application/json" ||
		json.Unmarshal([]byte(body), &e) != nil || e.Error == "" || e.Fix != view.FixWorkspace {
		t.Fatalf("%d %v %s", resp.StatusCode, resp.Header, body)
	}
}
