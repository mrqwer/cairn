package web

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const tsOrigin = "https://box.tail1.ts.net"

func TestOriginAdmitsHostAndWrites(t *testing.T) {
	l := start(t, Options{Origin: tsOrigin}, nil)
	host := "box.tail1.ts.net"
	resp, body := l.do(t, http.MethodGet, "/api/v1/status", host, l.cookie(), nil)
	if resp.StatusCode == http.StatusMisdirectedRequest {
		t.Fatalf("origin host refused: %d %s", resp.StatusCode, body)
	}
	post := func(origin string) int {
		hdr := merge(l.cookie(), map[string]string{"Origin": origin, "Sec-Fetch-Site": "same-origin",
			"Content-Type": "application/x-www-form-urlencoded"})
		form := strings.NewReader(url.Values{"csrf": {CSRF(l.s.token)}}.Encode())
		var r io.Reader = form
		resp, _ := l.do(t, http.MethodPost, "/workspaces", host, hdr, r)
		return resp.StatusCode
	}
	// Passes the checks (and finds no POST route here).
	if got := post(tsOrigin); got != http.StatusMethodNotAllowed {
		t.Errorf("https origin: %d", got)
	}
	if got := post("http://" + host); got != http.StatusForbidden {
		t.Errorf("http origin: %d", got)
	}
	if got := post("https://evil.example"); got != http.StatusForbidden {
		t.Errorf("foreign origin: %d", got)
	}
}

func TestOriginEmptyUnchanged(t *testing.T) {
	l := start(t, Options{}, nil)
	resp, _ := l.do(t, http.MethodGet, "/api/v1/status", "box.tail1.ts.net", l.cookie(), nil)
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("%d, want 421", resp.StatusCode)
	}
}

func TestOriginCookieSecure(t *testing.T) {
	for _, c := range []struct {
		origin string
		host   string
		secure bool
	}{
		{tsOrigin, "box.tail1.ts.net", true},
		// A loopback login on a server with an origin is plain http: a
		// Secure cookie would be dropped (Safari) and the login lost.
		{tsOrigin, "", false},
		{"", "", false},
	} {
		l := start(t, Options{Origin: c.origin}, nil)
		resp, _ := l.do(t, http.MethodGet, "/?t="+l.s.token, c.host, nil, nil)
		cs := resp.Cookies()
		if len(cs) != 1 {
			t.Fatalf("origin %q: cookies %v", c.origin, cs)
		}
		if !cs[0].HttpOnly || cs[0].SameSite != http.SameSiteStrictMode || cs[0].Secure != c.secure {
			t.Errorf("origin %q: %+v", c.origin, cs[0])
		}
	}
}

// TestPairCookieSecureOnlyThroughOrigin: a pairing code spent on
// loopback gets a plain cookie, through the origin a Secure one.
func TestPairCookieSecureOnlyThroughOrigin(t *testing.T) {
	l := start(t, Options{Origin: tsOrigin}, nil)
	_ = WritePair(l.s.d.Dirs, "123456", time.Now())
	resp, _ := postPair(t, l, "123456", nil)
	if cs := resp.Cookies(); len(cs) != 1 || cs[0].Secure {
		t.Errorf("loopback pair: %d %v", resp.StatusCode, cs)
	}
	_ = WritePair(l.s.d.Dirs, "654321", time.Now())
	resp, _ = l.do(t, http.MethodPost, "/pair", "box.tail1.ts.net", map[string]string{"Origin": tsOrigin, "Sec-Fetch-Site": "same-origin",
		"Content-Type": "application/x-www-form-urlencoded"}, strings.NewReader(url.Values{"code": {"654321"}}.Encode()))
	if cs := resp.Cookies(); len(cs) != 1 || !cs[0].Secure {
		t.Errorf("origin pair: %d %v", resp.StatusCode, cs)
	}
}
