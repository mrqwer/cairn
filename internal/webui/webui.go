package webui

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/hub/inbox"
)

// Package webui is the frontend cairn web and cairn-desk both serve: the
// design system (cairn.css, cairn.js, the cairn mark), the app (app.css,
// app.js and its modules in js/) and the hub inbox's files, each under a
// content-hashed name.
//
// FS is the dashboard's design system: cairn.css, cairn.js and the
// cairn mark; and the app: app.css, app.js and its modules in js/.
// Everything served from it is in the binary; nothing comes from another
// origin.
//
//go:embed static
var FS embed.FS

// File is one embedded file under its content-hashed name.
type File struct {
	Body  []byte
	Ctype string
}

var (
	// ByHash maps a hashed name (cairn.0123456789.css) to its file.
	ByHash = map[string]File{}
	// staticPaths maps a plain name (cairn.css) to /static/<hashed name>.
	staticPaths = map[string]string{}
)

// staticTypes are the content types of the embedded extensions.
var staticTypes = map[string]string{
	".css": "text/css; charset=utf-8",
	".js":  "text/javascript; charset=utf-8",
	".svg": "image/svg+xml",
	".png": "image/png",
	// The installable app's manifest (served at /manifest.webmanifest).
	".webmanifest": "application/manifest+json",
}

func init() {
	files := map[string][]byte{}
	err := fs.WalkDir(FS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(FS, p)
		files[strings.TrimPrefix(p, "static/")] = b
		return err
	})
	if err != nil {
		panic(err)
	}
	// The hub inbox's UI (shared with cairn-desk), served as hub/inbox.js
	// and hub/inbox.css: a classic script, not one of the app's modules.
	err = fs.WalkDir(inbox.Static(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(inbox.Static(), p)
		files["hub/"+p] = b
		return err
	})
	if err != nil {
		panic(err)
	}
	// The app's ES modules import each other by name, cycles included: one
	// hash over all of them names every module, so a change to any one
	// renames its importers too and no cached module imports a stale one.
	mods := sha256.New()
	names := slices.Sorted(maps.Keys(files))
	for _, n := range names {
		if isModule(n) {
			mods.Write([]byte(n + "\x00"))
			mods.Write(files[n])
			mods.Write([]byte{0})
		}
	}
	modSum := hex.EncodeToString(mods.Sum(nil))[:10]
	for _, n := range names {
		sum := sha256.Sum256(files[n])
		h := hex.EncodeToString(sum[:])[:10]
		if isModule(n) {
			h = modSum
		}
		ext := path.Ext(n)
		staticPaths[n] = "/static/" + strings.TrimSuffix(n, ext) + "." + h + ext
	}
	for _, n := range names {
		b := files[n]
		if isModule(n) {
			// A bad import panics here, in package init: every binary and
			// every test of this package then fails at once, so it never
			// ships.
			var err error
			if b, err = LinkModule(n, b); err != nil {
				panic(err)
			}
		}
		if n == "manifest.webmanifest" {
			// The icons are named plainly in the file; the manifest points
			// at their served (content-hashed) paths.
			for _, ic := range []string{"icon-192.png", "icon-512.png"} {
				b = bytes.ReplaceAll(b, []byte(`"`+ic+`"`), []byte(`"`+staticPaths[ic]+`"`))
			}
		}
		ByHash[strings.TrimPrefix(staticPaths[n], "/static/")] = File{Body: b, Ctype: staticTypes[path.Ext(n)]}
	}
}

// isModule reports whether embedded file name is one of the app's ES
// modules: app.js and js/*.js.
func isModule(name string) bool { return name == "app.js" || strings.HasPrefix(name, "js/") }

// importRE is a module's relative import, in single or double quotes:
// from './x.js' or from "./js/x.js".
var importRE = regexp.MustCompile(`\b((?:from|import) ?)(?:'(\./[\w./-]+\.js)'|"(\./[\w./-]+\.js)")`)

// RelativeRE is any relative specifier left after linking: one the linker
// cannot rewrite ('../x.js', './x.mjs', a template string).
var RelativeRE = regexp.MustCompile("\\b(?:from|import) ?['\"`]\\.")

// LinkModule points the relative imports of module name at the served
// (content-hashed) paths. An import of a file that is not embedded, or a
// relative import of another form, is an error.
func LinkModule(name string, b []byte) ([]byte, error) {
	var err error
	out := importRE.ReplaceAllFunc(b, func(m []byte) []byte {
		sub := importRE.FindSubmatch(m)
		spec, q := sub[2], "'"
		if spec == nil {
			spec, q = sub[3], `"`
		}
		target := path.Join(path.Dir(name), string(spec))
		p, ok := staticPaths[target]
		if !ok && err == nil {
			err = fmt.Errorf("static: %s imports %s, which is not embedded", name, target)
		}
		return []byte(string(sub[1]) + q + p + q)
	})
	if err != nil {
		return nil, err
	}
	if loc := RelativeRE.FindIndex(out); loc != nil {
		end := min(len(out), loc[1]+40)
		return nil, fmt.Errorf("static: %s: cannot link the import %q: write it as from './name.js'", name, strings.SplitN(string(out[loc[0]:end]), "\n", 2)[0])
	}
	return out, nil
}

// Path is the served path of embedded file name:
// /static/<base>.<first 10 hex of its sha256><ext>. It is "" for a name
// that is not embedded.
func Path(name string) string { return staticPaths[name] }
