package web

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// TestManifestServed: the manifest is the installable app's, its icons are
// served, and the shell links all of it.
func TestManifestServed(t *testing.T) {
	l := start(t, Options{}, nil)
	resp, body := l.do(t, http.MethodGet, "/manifest.webmanifest", "", l.cookie(), nil)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/manifest+json") {
		t.Fatalf("manifest: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var m struct {
		Name, ShortName, StartURL, Display, BackgroundColor, ThemeColor string
		Icons                                                           []struct{ Src, Sizes, Type string }
	}
	dec := strings.NewReplacer("short_name", "ShortName", "start_url", "StartURL", "background_color", "BackgroundColor", "theme_color", "ThemeColor").Replace(body)
	if err := json.Unmarshal([]byte(dec), &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != "cairn" || m.ShortName != "cairn" || m.StartURL != "/" || m.Display != "standalone" ||
		m.BackgroundColor != "#0f0f0f" || m.ThemeColor != "#0f0f0f" || len(m.Icons) != 2 {
		t.Fatalf("manifest %+v", m)
	}
	for i, size := range []string{"192x192", "512x512"} {
		ic := m.Icons[i]
		if ic.Sizes != size || ic.Type != "image/png" {
			t.Errorf("icon %+v", ic)
		}
		r, b := l.do(t, http.MethodGet, ic.Src, "", l.cookie(), nil)
		if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" || !strings.HasPrefix(b, "\x89PNG") || len(b) > 20<<10 {
			t.Errorf("icon %s: %d %q (%d bytes)", ic.Src, r.StatusCode, r.Header.Get("Content-Type"), len(b))
		}
	}
	// Browsers fetch the manifest, its icons and the worker without the
	// cookie at times; none holds a secret, the Host check still holds.
	for _, p := range []string{"/manifest.webmanifest", "/sw.js", m.Icons[0].Src} {
		if r, _ := l.do(t, http.MethodGet, p, "", nil, nil); r.StatusCode != 200 {
			t.Errorf("%s without a cookie: %d", p, r.StatusCode)
		}
		if r, _ := l.do(t, http.MethodGet, p, "evil.example", nil, nil); r.StatusCode != http.StatusMisdirectedRequest {
			t.Errorf("%s with a foreign Host: %d", p, r.StatusCode)
		}
	}
	if r, _ := l.do(t, http.MethodGet, "/api/v1/status", "", nil, nil); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("api without a cookie: %d", r.StatusCode)
	}
	_, shell := l.do(t, http.MethodGet, "/", "", l.cookie(), nil)
	for _, want := range []string{`<link rel="manifest" href="/manifest.webmanifest">`, `<meta name="theme-color" content="#0f0f0f">`,
		`rel="apple-touch-icon"`, `name="apple-mobile-web-app-capable" content="yes"`, `viewport-fit=cover`} {
		if !strings.Contains(shell, want) {
			t.Errorf("shell lacks %s", want)
		}
	}
}

// TestServiceWorkerNetworkOnly: the worker caches nothing and answers only
// a failed navigation; /sw.js has the whole origin as its scope.
func TestServiceWorkerNetworkOnly(t *testing.T) {
	l := start(t, Options{}, nil)
	resp, src := l.do(t, http.MethodGet, "/sw.js", "", l.cookie(), nil)
	if resp.StatusCode != 200 || resp.Header.Get("Service-Worker-Allowed") != "/" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") {
		t.Fatalf("sw.js: %d %v", resp.StatusCode, resp.Header)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Errorf("Cache-Control %q: the worker must be revalidated", cc)
	}
	for _, bad := range []string{"caches.put", "cache.put", "cache.add", "caches.open", "innerHTML"} {
		if strings.Contains(src, bad) {
			t.Errorf("sw.js uses %s", bad)
		}
	}
	if !strings.Contains(src, "request.mode === 'navigate'") || !strings.Contains(src, "The laptop is not reachable. cairn needs it on and on Tailscale.") {
		t.Errorf("sw.js: no navigate guard or offline page")
	}
	// respondWith is only reached under the navigate guard.
	if n := strings.Count(src, "respondWith("); n != 1 {
		t.Errorf("respondWith %d times", n)
	}
	if !regexp.MustCompile(`(?s)request\.mode === 'navigate'.*respondWith\(.*catch`).MatchString(src) {
		t.Errorf("sw.js does not answer only a failed navigation")
	}
	if !strings.Contains(appJS(t), "serviceWorker.register('/sw.js')") {
		t.Errorf("the app never registers the worker")
	}
}

// TestLastScreenRemembered: the route is kept on change and opened on a
// bare start, unless it no longer exists.
func TestLastScreenRemembered(t *testing.T) {
	js := appJS(t)
	for _, want := range []string{"cairn.last", "restoreLast"} {
		if !strings.Contains(js, want) {
			t.Errorf("app has no %s", want)
		}
	}
	css := string(mustStatic("app.css"))
	if !strings.Contains(css, "env(safe-area-inset-bottom") || !strings.Contains(css, "env(safe-area-inset-top") {
		t.Errorf("app.css has no safe-area insets")
	}
}
