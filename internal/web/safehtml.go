package web

import (
	"html/template"
	"strings"
)

// This is the one file of internal/web allowed to turn a string into
// template.HTML (or any other trusted template type), and only for the
// cairn mark, which is embedded in the binary: no data ever passes here
// (lint_test.go enforces both).

// markSVG is the embedded cairn mark, inlined in the nav so it takes the
// accent colour (fill="currentColor").
var markSVG = template.HTML(strings.TrimSpace(string(mustStatic("cairn.svg"))))

// mustStatic is embedded static file name.
func mustStatic(name string) []byte {
	b, err := staticFS.ReadFile("static/" + name)
	if err != nil {
		panic(err)
	}
	return b
}
