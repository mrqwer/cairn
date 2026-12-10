package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestReferrerPolicyLetsFormsSendOrigin: under no-referrer a browser's
// form POST carries "Origin: null" and every action is refused. The
// header and the page's meta tag (which overrides it) are same-origin,
// so a same-origin form sends the server's own Origin.
func TestReferrerPolicyLetsFormsSendOrigin(t *testing.T) {
	l := start(t, Options{}, dataFake())
	for _, p := range []string{"/workspaces", "/nope"} {
		resp, body := l.get(t, p)
		if got := resp.Header.Get("Referrer-Policy"); got != "same-origin" {
			t.Errorf("%s: Referrer-Policy %q, want same-origin", p, got)
		}
		if strings.Contains(body, "no-referrer") || !strings.Contains(body, `<meta name="referrer" content="same-origin">`) {
			t.Errorf("%s: the meta referrer policy is not same-origin", p)
		}
	}
}

// TestOriginNullRefused: the headers headless Chromium sent under
// no-referrer (Origin: null with Sec-Fetch-Site: same-origin) still do
// not authorise a write, nor does Origin: null from another site. An
// opaque origin is never this server's.
func TestOriginNullRefused(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", planPreview)
	l := startActions(t, Options{}, dataFake(), f)
	form, _ := l.preview(t, "ws.up", "")
	form.Set("csrf", CSRF(l.s.token))
	for _, site := range []string{"same-origin", "cross-site", ""} {
		hdr := merge(l.cookie(), map[string]string{"Origin": "null", "Content-Type": formType})
		if site != "" {
			hdr["Sec-Fetch-Site"] = site
		}
		resp, _ := l.do(t, http.MethodPost, "/actions/ws.up", "", hdr, strings.NewReader(form.Encode()))
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("Origin: null, Sec-Fetch-Site %q: %d, want 403", site, resp.StatusCode)
		}
	}
	// What Chromium sends under same-origin: its own Origin. That runs.
	hdr := merge(l.cookie(), map[string]string{"Origin": "http://" + l.addr, "Sec-Fetch-Site": "same-origin", "Content-Type": formType})
	resp, body := l.do(t, http.MethodPost, "/actions/ws.up", "", hdr, strings.NewReader(url.Values(form).Encode()))
	l.waitJob(t, jobOf(t, resp, body))
	if runs := f.runs(); len(runs) != 1 {
		t.Fatalf("runs %q", runs)
	}
}
