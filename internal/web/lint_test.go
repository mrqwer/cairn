package web

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// trustedTypes are the html/template types that skip escaping.
var trustedTypes = map[string]bool{"HTML": true, "JS": true, "URL": true, "HTMLAttr": true, "CSS": true, "JSStr": true, "Srcset": true}

// safeFile is the one file allowed to hold trusted template values: the
// embedded cairn mark (markSVG), which other files may only pass along.
const (
	safeFile = "safehtml.go"
	safeVar  = "markSVG"
)

// isTrusted reports whether t (through aliases and pointers) is one of
// html/template's trusted types.
func isTrusted(t types.Type) bool {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return false
	}
	return n.Obj().Pkg().Path() == "html/template" && trustedTypes[n.Obj().Name()]
}

// exportData is a lookup of the compiled export data of the package's
// imports, from go list (the build cache): type-checking from source
// would take seconds per check.
var exportData = sync.OnceValues(func() (map[string]string, error) {
	out, err := exec.Command("go", "list", "-export", "-deps", "-f", "{{.ImportPath}}\t{{.Export}}", ".").Output()
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if path, file, ok := strings.Cut(l, "\t"); ok && file != "" {
			m[path] = file
		}
	}
	return m, nil
})

func exportLookup(t *testing.T) func(string) (io.ReadCloser, error) {
	t.Helper()
	m, err := exportData()
	if err != nil {
		t.Fatalf("go list -export: %v", err)
	}
	return func(path string) (io.ReadCloser, error) {
		f, ok := m[path]
		if !ok {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(f)
	}
}

// trustedValues type-checks the package's non-test files plus extra
// (file name → source) and lists every conversion to, and every value of,
// a trusted template type outside safehtml.go; there, only markSVG. The
// one value allowed elsewhere is a use of markSVG itself.
func trustedValues(t *testing.T, extra map[string]string) []string {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	add := func(name string, src any) {
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	for _, name := range names {
		if !strings.HasSuffix(name, "_test.go") {
			add(name, nil)
		}
	}
	for name, src := range extra {
		add(name, src)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: importer.ForCompiler(fset, "gc", exportLookup(t))}
	if _, err := conf.Check("github.com/mrqwer/cairn/v3/internal/web", fset, files, info); err != nil {
		t.Fatal(err)
	}
	var mark types.Object
	for id, obj := range info.Defs {
		if id.Name == safeVar && obj != nil && filepath.Base(fset.Position(id.Pos()).Filename) == safeFile {
			mark = obj
		}
	}
	if mark == nil {
		t.Fatalf("%s does not define %s", safeFile, safeVar)
	}
	var bad []string
	for expr, tv := range info.Types {
		if tv.IsType() || !isTrusted(tv.Type) {
			continue
		}
		pos := fset.Position(expr.Pos())
		if id, ok := ast.Unparen(expr).(*ast.Ident); ok && info.Uses[id] == mark {
			continue // markSVG passed along
		}
		if filepath.Base(pos.Filename) == safeFile {
			continue // the mark's own definition
		}
		bad = append(bad, fmt.Sprintf("%s: %s value %s", pos, tv.Type, types.ExprString(expr)))
	}
	// In safehtml.go itself only markSVG's initialiser may be trusted.
	for id, obj := range info.Defs {
		if obj == nil || obj == mark || filepath.Base(fset.Position(id.Pos()).Filename) != safeFile {
			continue
		}
		if v, ok := obj.(*types.Var); ok && isTrusted(v.Type()) {
			bad = append(bad, fmt.Sprintf("%s: %s is trusted", fset.Position(id.Pos()), id.Name))
		}
	}
	return bad
}

// TestNoTemplateHTMLOutsideSafeFile: data never becomes template.HTML (or
// JS, URL, HTMLAttr, CSS, JSStr, Srcset), whatever the spelling: the
// package is type-checked, so an alias, a pointer or a value passed
// around is a trusted value too. text/template is not imported at all.
func TestNoTemplateHTMLOutsideSafeFile(t *testing.T) {
	if bad := trustedValues(t, nil); len(bad) > 0 {
		t.Errorf("trusted template values outside %s:\n%s", safeFile, strings.Join(bad, "\n"))
	}
	names, _ := filepath.Glob("*.go")
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"text/template"`) {
			t.Errorf("%s imports text/template", name)
		}
	}
}

// TestTrustedLintCatchesMutations: the review's bypass (an alias in one
// file, a conversion in another) and the plain spellings all fail.
func TestTrustedLintCatchesMutations(t *testing.T) {
	for name, src := range map[string]map[string]string{
		"alias": {
			"mut_alias.go": "package web\nimport \"html/template\"\ntype rawHTML = template.HTML\n",
			"mut_use.go":   "package web\nfunc rawOf(s string) any { return rawHTML(s) }\n",
		},
		"conversion": {"mut.go": "package web\nimport \"html/template\"\nfunc rawOf(s string) any { return template.HTML(s) }\n"},
		"named":      {"mut.go": "package web\nimport h \"html/template\"\nfunc rawOf(s string) any { return h.URL(s) }\n"},
		"var":        {"mut.go": "package web\nimport \"html/template\"\nvar raw template.JS\nfunc rawOf() any { return raw }\n"},
		"field":      {"mut.go": "package web\nimport \"html/template\"\ntype raw struct{ v *template.Srcset }\nfunc rawOf(r raw) any { return r.v }\n"},
	} {
		if bad := trustedValues(t, src); len(bad) == 0 {
			t.Errorf("%s: the mutation passes the lint", name)
		}
	}
}

// TestTemplatesOnlyInterpolateData: the templates write data through
// {{.Field}} actions only (escaped by context), never through a function
// that could mark it safe, and hold no inline script, style or handler.
func TestTemplatesOnlyInterpolateData(t *testing.T) {
	ents, err := templateFS.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		b, err := templateFS.ReadFile("templates/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, bad := range []string{"safeHTML", "| html", "|html", "noescape", "style=", "<style", " on", "javascript:", "<script>"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains %q", e.Name(), bad)
			}
		}
	}
}
