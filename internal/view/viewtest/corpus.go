package viewtest

import (
	"encoding/json"
	"strings"
	"testing"
)

// HostileStrings is the content corpus of spec §12: markup, URL schemes,
// terminal control sequences (CSI, OSC 52, C1), a bidi override, NUL and
// invalid UTF-8. Every surface must show each of them as inert text or
// strip it.
func HostileStrings() []string {
	return []string{
		"<script>alert(1)</script>",
		`"><img src=x onerror=alert(1)>`,
		"' onmouseover='x",
		"javascript:alert(1)",
		"\x1b[31mred\x1b[0m",
		"\x1b]52;c;ZXZpbA==\x07",
		"\x1b[2J\x1b[H",
		"\xc2\x9b31m",
		"\u0085next",
		"abc\u202edef",
		"rtl\u2066iso\u2069",
		"nul\x00byte",
		"bad\xff\xfeutf8",
	}
}

// Hostile is the corpus joined by sep, after a plain prefix.
func Hostile(sep string) string { return "x" + strings.Join(HostileStrings(), sep) }

// secretParts build the planted token at run time, so no scanner flags
// this file and no source line holds it whole.
var secretParts = []string{"gh", "p_", "CairnCorpus", "Secret", "0123456789"}

// Secret is the token the fixtures plant: a GitHub token format that
// index.Redact knows.
func Secret() string { return strings.Join(secretParts, "") }

// ArgSecret is a password held as a literal argv element after
// "--password" (in a command's output, say): every surface shows the flag
// and masks the value.
const ArgSecret = "hunter2pass9"

// Leaks are the texts no surface may show: a part of Secret no redacted
// text keeps (so a value cut short by the layout still counts), and
// ArgSecret.
func Leaks() []string { return []string{secretParts[2] + secretParts[3], ArgSecret} }

// jsonTextKeys are the members whose strings may hold \n and \t: diffs,
// file contents, prompts and bodies (and a hub handoff's spec, contract, resolutions,
// evidence notes and "yes, if" conditions).
var jsonTextKeys = map[string]bool{"diff": true, "content": true, "body": true, "text": true, "prompt": true,
	"spec": true, "contract": true, "resolution": true, "note": true, "conditions": true}

// UnsafeRune is a rune no surface may show: a C0 or C1 control, DEL or a
// bidi control.
func UnsafeRune(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c:
		return true
	}
	return false
}

// CheckJSON fails unless body is one valid JSON value without a leak,
// whose strings hold no unsafe rune but \n and \t in text members.
func CheckJSON(t testing.TB, what string, body []byte) {
	t.Helper()
	if !json.Valid(body) {
		t.Errorf("%s: not valid JSON:\n%s", what, body)
		return
	}
	for _, leak := range Leaks() {
		if strings.Contains(string(body), leak) {
			t.Errorf("%s: %q in the JSON", what, leak)
		}
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Errorf("%s: %v", what, err)
		return
	}
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				walk(k, e)
			}
		case []any:
			for _, e := range x {
				walk(key, e)
			}
		case string:
			for _, r := range x {
				if (r == '\n' || r == '\t') && jsonTextKeys[key] {
					continue
				}
				if UnsafeRune(r) {
					t.Errorf("%s: %q holds %U: %q", what, key, r, x)
					return
				}
			}
		}
	}
	walk("", v)
}
