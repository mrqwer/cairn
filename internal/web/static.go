package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// staticFS is the dashboard's design system: cairn.css, cairn.js and the
// cairn mark. Everything served from it is in the binary; nothing comes
// from another origin.
//
//go:embed static
var staticFS embed.FS

// staticFile is one embedded file under its content-hashed name.
type staticFile struct {
	body  []byte
	ctype string
}

var (
	// staticByHash maps a hashed name (cairn.0123456789.css) to its file.
	staticByHash = map[string]staticFile{}
	// staticPaths maps a plain name (cairn.css) to /static/<hashed name>.
	staticPaths = map[string]string{}
)

// staticTypes are the content types of the embedded extensions.
var staticTypes = map[string]string{
	".css": "text/css; charset=utf-8",
	".js":  "text/javascript; charset=utf-8",
	".svg": "image/svg+xml",
}

func init() {
	ents, err := fs.ReadDir(staticFS, "static")
	if err != nil {
		panic(err)
	}
	for _, e := range ents {
		b, err := fs.ReadFile(staticFS, "static/"+e.Name())
		if err != nil {
			panic(err)
		}
		ext := path.Ext(e.Name())
		sum := sha256.Sum256(b)
		hashed := strings.TrimSuffix(e.Name(), ext) + "." + hex.EncodeToString(sum[:])[:10] + ext
		staticByHash[hashed] = staticFile{body: b, ctype: staticTypes[ext]}
		staticPaths[e.Name()] = "/static/" + hashed
	}
}

// StaticPath is the served path of embedded file name:
// /static/<base>.<first 10 hex of its sha256><ext>. It is "" for a name
// that is not embedded.
func StaticPath(name string) string { return staticPaths[name] }

// staticCache is Cache-Control of a content-hashed file: its name changes
// with its bytes, so it never needs to be asked for again.
const staticCache = "public, max-age=31536000, immutable"

// static serves a content-hashed embedded file; any other name is 404.
func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	f, ok := staticByHash[r.PathValue("name")]
	if !ok {
		notFound(w)
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.ctype)
	h.Set("Cache-Control", staticCache)
	_, _ = w.Write(f.body)
}
