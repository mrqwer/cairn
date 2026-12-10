package web

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// trustedTypes are the html/template types that skip escaping.
var trustedTypes = map[string]bool{"HTML": true, "JS": true, "URL": true, "HTMLAttr": true, "CSS": true, "JSStr": true, "Srcset": true}

// safeFile is the one file allowed to make a trusted template value, and
// the one argument it may make it from: the embedded cairn mark.
const (
	safeFile = "safehtml.go"
	safeArg  = `strings.TrimSpace(string(mustStatic("cairn.svg")))`
)

// TestNoTemplateHTMLOutsideSafeFile: data never becomes template.HTML (or
// JS, URL, HTMLAttr, CSS, JSStr, Srcset). Every non-test file of the
// package is parsed; a conversion to one of those types is allowed only in
// safehtml.go, and there only of the embedded SVG. text/template, which
// escapes nothing, is not imported at all.
func TestNoTemplateHTMLOutsideSafeFile(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	safeConversions := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := ""
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			switch path {
			case "text/template":
				t.Errorf("%s imports text/template", name)
			case "html/template":
				tmpl = "template"
				if imp.Name != nil {
					tmpl = imp.Name.Name
				}
				if tmpl == "." || tmpl == "_" {
					t.Errorf("%s imports html/template as %s", name, tmpl)
				}
			}
		}
		if tmpl == "" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
			if !ok {
				return true
			}
			x, ok := sel.X.(*ast.Ident)
			if !ok || x.Name != tmpl || !trustedTypes[sel.Sel.Name] {
				return true
			}
			pos := fset.Position(call.Pos())
			if name != safeFile {
				t.Errorf("%s: conversion to template.%s outside %s", pos, sel.Sel.Name, safeFile)
				return true
			}
			var arg strings.Builder
			if len(call.Args) == 1 {
				_ = printer.Fprint(&arg, fset, call.Args[0])
			}
			if sel.Sel.Name != "HTML" || arg.String() != safeArg {
				t.Errorf("%s: template.%s(%s): only the embedded mark may be trusted", pos, sel.Sel.Name, arg.String())
			}
			safeConversions++
			return true
		})
	}
	if safeConversions != 1 {
		t.Errorf("%s makes %d trusted values, want exactly the mark", safeFile, safeConversions)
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
