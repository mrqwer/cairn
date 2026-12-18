package web

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/view/viewtest"
)

// slowPost opens a connection that sends a POST declaring 60 KB of body
// and then one byte, and returns it (the rest never comes).
func slowPost(t *testing.T, l *live, hdr string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", l.addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	req := "POST /workspaces HTTP/1.1\r\nHost: " + l.addr + "\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 60000\r\n" + hdr + "\r\nc"
	if _, err := io.WriteString(c, req); err != nil {
		t.Fatal(err)
	}
	return c
}

// answeredAndClosed reads c's response and then expects EOF, all within d.
func answeredAndClosed(t *testing.T, c net.Conn, d time.Duration) int {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(d))
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("no answer within %v: %v", d, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if !resp.Close {
		t.Errorf("%d without Connection: close", resp.StatusCode)
	}
	if _, err := br.ReadByte(); err != io.EOF {
		t.Fatalf("connection not closed after %d: %v", resp.StatusCode, err)
	}
	return resp.StatusCode
}

func TestEarlyRefusalsCloseWithoutDrainingTheBody(t *testing.T) {
	l := start(t, Options{}, nil)
	// No token, a bad Host, a foreign Origin: answered at once, the slow
	// body is never waited for.
	for _, hdr := range []string{
		"",
		"Authorization: Bearer " + l.s.token + "\r\n",
		"Authorization: Bearer " + l.s.token + "\r\nOrigin: http://evil.example\r\n",
	} {
		c := slowPost(t, l, hdr)
		code := answeredAndClosed(t, c, 2*time.Second)
		if code != http.StatusUnauthorized && code != http.StatusForbidden {
			t.Errorf("%q: %d", hdr, code)
		}
	}
	c, err := net.Dial("tcp", l.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_, _ = io.WriteString(c, "POST / HTTP/1.1\r\nHost: evil.example\r\nContent-Length: 60000\r\n\r\nc")
	if code := answeredAndClosed(t, c, 2*time.Second); code != http.StatusMisdirectedRequest {
		t.Fatalf("bad host: %d", code)
	}
}

func TestSlowBodyTimesOutAndFreesSlots(t *testing.T) {
	l := startWith(t, Options{}, nil, func(s *Server) { s.bodyTimeout = 300 * time.Millisecond })
	hdr := "Authorization: Bearer " + l.s.token + "\r\nOrigin: http://" + l.addr + "\r\n"
	// One stalled body is answered (408) and closed within the deadline.
	t0 := time.Now()
	if code := answeredAndClosed(t, slowPost(t, l, hdr), 3*time.Second); code != http.StatusRequestTimeout {
		t.Fatalf("stalled body: %d", code)
	}
	if time.Since(t0) > 2*time.Second {
		t.Fatalf("took %v", time.Since(t0))
	}
	// 32 stalled bodies hold every slot only until the deadline.
	conns := make([]net.Conn, maxInFlight)
	for i := range conns {
		conns[i] = slowPost(t, l, hdr)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(l.s.slots) < maxInFlight && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(l.s.slots) != maxInFlight {
		t.Fatalf("only %d slots taken", len(l.s.slots))
	}
	var wg sync.WaitGroup
	for _, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
			resp, err := http.ReadResponse(bufio.NewReader(c), nil)
			if err != nil || resp.StatusCode != http.StatusRequestTimeout {
				t.Errorf("stalled: %v %v", resp, err)
			}
		}()
	}
	wg.Wait()
	ok := false
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		resp, _ := l.do(t, http.MethodGet, "/api/v1/status", "", l.bearer(), nil)
		if resp.StatusCode == http.StatusOK {
			ok = true
			break
		}
	}
	if !ok {
		t.Fatal("slots never came back")
	}
	// A body that arrives in time is read whole, and the deadline is
	// cleared after it (a long handler is not cut).
	resp, _ := l.do(t, http.MethodPost, "/workspaces", "", merge(l.cookie(), map[string]string{"Origin": "http://" + l.addr,
		"Content-Type": "application/x-www-form-urlencoded"}), strings.NewReader("csrf="+CSRF(l.s.token)))
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("timely POST: %d", resp.StatusCode)
	}
}

// clock is a settable Now.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func startClock(t *testing.T) (*live, *clock) {
	t.Helper()
	ck := &clock{t: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)}
	errb := &syncBuf{}
	s, err := New(Options{}, Deps{Source: &viewtest.Fake{}, Dirs: testDirs(t), Now: ck.now, Stderr: errb})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	hs := s.HTTPServer()
	go func() { _ = hs.Serve(ln) }()
	t.Cleanup(func() { _ = hs.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	return &live{s: s, port: port, addr: "127.0.0.1:" + strconv.Itoa(port), stderr: errb}, ck
}

// codeOf is the code of a launch URL.
func codeOf(t *testing.T, u string) string {
	t.Helper()
	_, c, ok := strings.Cut(u, "/?c=")
	if !ok || c == "" {
		t.Fatalf("launch URL %q", u)
	}
	return c
}

func TestLaunchCodeOnce(t *testing.T) {
	l, _ := startClock(t)
	u, err := l.s.LaunchURL()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "http://127.0.0.1:"+strconv.Itoa(l.port)+"/?c=") || strings.Contains(u, l.s.token) {
		t.Fatalf("launch URL %q", u)
	}
	code := codeOf(t, u)
	if code == l.s.token || len(code) != 43 {
		t.Fatalf("code %q", code)
	}
	// Wrong codes and a code with anything else are refused and do not
	// spend the real one; a bad Host never reaches it.
	for _, q := range []string{"c=x", "c=" + code + "x", "c=" + code + "&c=" + code, "c=" + code + "&t=" + l.s.token, "c=" + code + "&x=1", "c="} {
		resp, body := l.do(t, http.MethodGet, "/?"+q, "", nil, nil)
		if resp.StatusCode != http.StatusUnauthorized || body != unauthorizedPage || resp.Header.Get("Set-Cookie") != "" {
			t.Errorf("?%s: %d", q, resp.StatusCode)
		}
	}
	if resp, _ := l.do(t, http.MethodGet, "/?c="+code, "evil.example:"+strconv.Itoa(l.port), nil, nil); resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("bad host: %d", resp.StatusCode)
	}
	// The first use sets the cookie and goes to / without the code.
	resp, _ := l.do(t, http.MethodGet, "/workspaces?c="+code, "", nil, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("redeem: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	ck := resp.Cookies()
	if len(ck) != 1 || ck[0].Name != l.s.cookieName() || ck[0].Value != l.s.token || !ck[0].HttpOnly || ck[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie %v", resp.Header.Values("Set-Cookie"))
	}
	checkHeaders(t, "redeem", resp.Header)
	// A used code is refused.
	if resp, _ := l.do(t, http.MethodGet, "/?c="+code, "", nil, nil); resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("second use: %d", resp.StatusCode)
	}
	// Each launch URL has its own code.
	u2, _ := l.s.LaunchURL()
	if codeOf(t, u2) == code {
		t.Fatal("code reused")
	}
}

func TestLaunchCodeExpires(t *testing.T) {
	l, ck := startClock(t)
	u, err := l.s.LaunchURL()
	if err != nil {
		t.Fatal(err)
	}
	ck.add(launchCodeTTL + time.Second)
	if resp, _ := l.do(t, http.MethodGet, "/?c="+codeOf(t, u), "", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired: %d", resp.StatusCode)
	}
	u, _ = l.s.LaunchURL()
	ck.add(launchCodeTTL - time.Second)
	if resp, _ := l.do(t, http.MethodGet, "/?c="+codeOf(t, u), "", nil, nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("in time: %d", resp.StatusCode)
	}
	l.s.mu.Lock()
	n := len(l.s.codes)
	l.s.mu.Unlock()
	if n != 0 {
		t.Fatalf("codes kept: %d", n)
	}
}
