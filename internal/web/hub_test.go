package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/hub/hubtest"
	"github.com/mrqwer/cairn/v4/internal/hub/inbox"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// startHub is a server with the hub inbox of member quinn (qa) of a real test hub mounted.
func startHub(t *testing.T, o Options) (*live, *hubtest.Hub) {
	t.Helper()
	h := hubtest.New(t)
	qa := h.Join("quinn", "qa")
	h.Join("bob", "backend")
	ib := inbox.New(inbox.Options{Env: qa.Env})
	return startWith(t, o, nil, func(s *Server) { s.d.Hub = ib }), h
}

func jsonBody(s string) io.Reader { return strings.NewReader(s) }

const newBug = `{"to":"backend","title":"Cart total","kind":"bug","spec":"# Context\nx\n"}`

// The inbox API sits behind the same Host and token checks as every route, and its writes
// behind Origin, Sec-Fetch-Site, a JSON body and the CSRF header.
func TestHubAPIChecks(t *testing.T) {
	l, h := startHub(t, Options{})
	own := "http://" + l.addr
	csrf := CSRF(l.s.token)

	resp, body := l.do(t, "GET", "/api/hub/status", "", l.cookie(), nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `"joined":true`) || !strings.Contains(body, `"member":"quinn"`) {
		t.Fatalf("status: %d %s", resp.StatusCode, body)
	}
	checkHeaders(t, "hub status", resp.Header)
	if resp, _ := l.do(t, "GET", "/api/hub/status", "", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no cookie: %d", resp.StatusCode)
	}
	if resp, _ := l.do(t, "GET", "/api/hub/status", "evil.example:"+strings.Split(l.addr, ":")[1], l.cookie(), nil); resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("bad host: %d", resp.StatusCode)
	}
	if resp, _ := l.do(t, "POST", "/api/hub/handoffs", "evil.example", merge(l.cookie(), map[string]string{"Origin": own, hubCSRFHeader: csrf, "Content-Type": "application/json"}), jsonBody(newBug)); resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("POST bad host: %d", resp.StatusCode)
	}

	good := map[string]string{"Origin": own, hubCSRFHeader: csrf, "Content-Type": "application/json"}
	bad := []struct {
		name string
		hdr  map[string]string
	}{
		{"no cookie", nil},
		{"no origin", map[string]string{hubCSRFHeader: csrf, "Content-Type": "application/json"}},
		{"foreign origin", map[string]string{"Origin": "http://evil.example", hubCSRFHeader: csrf, "Content-Type": "application/json"}},
		{"cross-site", map[string]string{"Origin": own, "Sec-Fetch-Site": "cross-site", hubCSRFHeader: csrf, "Content-Type": "application/json"}},
		{"no csrf", map[string]string{"Origin": own, "Content-Type": "application/json"}},
		{"wrong csrf", map[string]string{"Origin": own, hubCSRFHeader: CSRF("other"), "Content-Type": "application/json"}},
		{"token as csrf", map[string]string{"Origin": own, hubCSRFHeader: l.s.token, "Content-Type": "application/json"}},
		{"form body", map[string]string{"Origin": own, hubCSRFHeader: csrf, "Content-Type": "application/x-www-form-urlencoded"}},
		{"text body", map[string]string{"Origin": own, hubCSRFHeader: csrf, "Content-Type": "text/plain"}},
		{"no content type", map[string]string{"Origin": own, hubCSRFHeader: csrf}},
	}
	for _, c := range bad {
		for _, m := range []struct{ method, path, body string }{{"POST", "/api/hub/handoffs", newBug}, {"POST", "/api/hub/seen", "{}"}, {"DELETE", "/api/hub/drafts/d-000000000000", "{}"}} {
			hdr := c.hdr
			if c.name != "no cookie" {
				hdr = merge(l.cookie(), c.hdr)
			}
			resp, rb := l.do(t, m.method, m.path, "", hdr, jsonBody(m.body))
			want := http.StatusForbidden
			if c.name == "no cookie" {
				want = http.StatusUnauthorized
			}
			if resp.StatusCode != want {
				t.Errorf("%s %s %s: %d %s", c.name, m.method, m.path, resp.StatusCode, rb)
			}
		}
	}
	// Two CSRF headers: refused.
	req, _ := http.NewRequest("POST", own+"/api/hub/seen", nil)
	for k, v := range merge(l.cookie(), map[string]string{"Origin": own}) {
		req.Header.Set(k, v)
	}
	req.Header.Add(hubCSRFHeader, csrf)
	req.Header.Add(hubCSRFHeader, csrf)
	if resp, err := noFollow.Do(req); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("two csrf headers: %v %v", resp, err)
	}
	if ls, _ := h.Join("ann", "frontend").Person.List(context.Background(), "all"); len(ls) != 0 {
		t.Fatalf("a refused write reached the hub: %+v", ls)
	}

	// Everything right: the handoff reaches the hub; a body-less POST and a DELETE pass too.
	resp, body = l.do(t, "POST", "/api/hub/handoffs", "", merge(l.cookie(), good), jsonBody(newBug))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK || !strings.Contains(body, `"title":"Cart total"`) {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	if resp, body := l.do(t, "POST", "/api/hub/seen", "", merge(l.cookie(), map[string]string{"Origin": own, hubCSRFHeader: csrf}), nil); resp.StatusCode/100 != 2 {
		t.Fatalf("seen: %d %s", resp.StatusCode, body)
	}
	if resp, body := l.do(t, "DELETE", "/api/hub/drafts/d-000000000000", "", merge(l.cookie(), map[string]string{"Origin": own, hubCSRFHeader: csrf}), nil); resp.StatusCode != http.StatusNotFound || !strings.Contains(body, `"error"`) {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	// The hub's own cap (1 MiB) applies, not the forms' 64 KiB.
	big := `{"to":"backend","title":"big","kind":"spec","spec":"` + strings.Repeat("x", 100<<10) + `"}`
	if resp, body := l.do(t, "POST", "/api/hub/handoffs", "", merge(l.cookie(), good), jsonBody(big)); resp.StatusCode == http.StatusRequestEntityTooLarge {
		t.Fatalf("100 KiB spec: %d %s", resp.StatusCode, body)
	}
	huge := `{"spec":"` + strings.Repeat("x", 1<<20) + `"}`
	if resp, _ := l.do(t, "POST", "/api/hub/handoffs", "", merge(l.cookie(), good), jsonBody(huge)); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("over 1 MiB: %d", resp.StatusCode)
	}
}

// A read-only server refuses the inbox's writes too; reads still work.
func TestHubAPIReadOnly(t *testing.T) {
	l, _ := startHub(t, Options{ReadOnly: true})
	own := "http://" + l.addr
	resp, body := l.do(t, "POST", "/api/hub/handoffs", "", merge(l.cookie(), map[string]string{"Origin": own, hubCSRFHeader: CSRF(l.s.token), "Content-Type": "application/json"}), jsonBody(newBug))
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, view.WebReadOnly) {
		t.Fatalf("read-only write: %d %s", resp.StatusCode, body)
	}
	if resp, _ := l.do(t, "GET", "/api/hub/handoffs", "", l.cookie(), nil); resp.StatusCode != 200 {
		t.Fatalf("read-only read: %d", resp.StatusCode)
	}
}

// The shell loads the inbox's UI from this origin; without a hub the routes are absent.
func TestHubShellAndAssets(t *testing.T) {
	l, _ := startHub(t, Options{})
	_, shell := l.do(t, "GET", "/", "", l.cookie(), nil)
	for _, n := range []string{"hub/inbox.js", "hub/inbox.css"} {
		p := StaticPath(n)
		if p == "" || !strings.Contains(shell, `"`+p+`"`) {
			t.Fatalf("shell lacks %s (%q)", n, p)
		}
		resp, body := l.do(t, "GET", p, "", l.cookie(), nil)
		if resp.StatusCode != 200 || len(body) < 1000 || resp.Header.Get("Cache-Control") != staticCache {
			t.Fatalf("%s: %d %d %q", p, resp.StatusCode, len(body), resp.Header.Get("Cache-Control"))
		}
	}
	if !strings.Contains(string(staticByHash[strings.TrimPrefix(StaticPath("hub/inbox.js"), "/static/")].body), "cairnInbox") {
		t.Fatal("inbox.js is not the inbox UI")
	}
	plain := start(t, Options{}, nil)
	if resp, _ := plain.do(t, "GET", "/api/hub/status", "", plain.cookie(), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("no hub: %d", resp.StatusCode)
	}
	var st map[string]any
	_, body := l.do(t, "GET", "/api/hub/status", "", l.cookie(), nil)
	if err := json.Unmarshal([]byte(body), &st); err != nil || st["mode"] != "facts-auto" {
		t.Fatalf("status %s %v", body, err)
	}
}
