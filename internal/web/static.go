package web

import (
	"net/http"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/webui"
)

// The embedded frontend lives in internal/webui (cairn-desk serves it
// too); these are its names here.
var (
	staticFS     = webui.FS
	staticByHash = webui.ByHash
	linkModule   = webui.LinkModule
	relativeRE   = webui.RelativeRE
)

// StaticPath is the served path of embedded file name:
// /static/<base>.<first 10 hex of its sha256><ext>. It is "" for a name
// that is not embedded.
func StaticPath(name string) string { return webui.Path(name) }

// staticJSPattern is the route of the app's modules; staticHubPattern of
// the hub inbox's files.
const (
	staticJSPattern  = "GET /static/js/{name}"
	staticHubPattern = "GET /static/hub/{name}"
)

// staticCache is Cache-Control of a content-hashed file: its name changes
// with its bytes, so it never needs to be asked for again.
const staticCache = "public, max-age=31536000, immutable"

// static serves a content-hashed embedded file; any other name is 404.
// The app's modules are under /static/js/.
func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	switch r.Pattern {
	case staticJSPattern:
		name = "js/" + name
	case staticHubPattern:
		name = "hub/" + name
	}
	f, ok := staticByHash[name]
	if !ok {
		notFound(w)
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.Ctype)
	h.Set("Cache-Control", staticCache)
	_, _ = w.Write(f.Body)
}

// pwaPublic reports whether GET p is a file the browser fetches to install
// the app, at times without the cookie: the worker, the manifest and the
// icons. None holds a secret; the Host check still applies.
func pwaPublic(p string) bool {
	return p == "/sw.js" || p == "/manifest.webmanifest" || strings.HasPrefix(p, "/static/icon-")
}

// pwaFile serves an installable-app file at its plain path: /sw.js (the
// worker, with the whole origin as its scope) and /manifest.webmanifest.
// Both are revalidated every time, so an update reaches the phone.
func (s *Server) pwaFile(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		f := staticByHash[strings.TrimPrefix(webui.Path(name), "/static/")]
		h := w.Header()
		h.Set("Content-Type", f.Ctype)
		h.Set("Cache-Control", "no-cache")
		if name == "sw.js" {
			h.Set("Service-Worker-Allowed", "/")
		}
		_, _ = w.Write(f.Body)
	}
}
