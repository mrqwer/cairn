package web

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// tokenRE is one colour token in cairn.css: --name:#rrggbb.
var tokenRE = regexp.MustCompile(`--([a-z0-9-]+):\s*#([0-9a-fA-F]{6})\b`)

// themeTokens are the colour tokens of the light (:root) and dark
// ([data-theme="dark"]) blocks of cairn.css; the dark block of
// prefers-color-scheme must hold the same values.
func themeTokens(t *testing.T) (light, dark map[string]string) {
	t.Helper()
	css := string(mustStatic("cairn.css"))
	block := func(start string) map[string]string {
		i := strings.Index(css, start)
		if i < 0 {
			t.Fatalf("cairn.css has no %s block", start)
		}
		body := css[i:]
		body = body[:strings.Index(body, "}")]
		m := map[string]string{}
		for _, kv := range tokenRE.FindAllStringSubmatch(body, -1) {
			m[kv[1]] = strings.ToLower(kv[2])
		}
		return m
	}
	light = block(":root{")
	dark = block(`:root[data-theme="dark"]{`)
	auto := block(`:root:not([data-theme="light"]){`)
	for k, v := range dark {
		if auto[k] != v {
			t.Errorf("--%s: dark %s, prefers-color-scheme dark %s", k, v, auto[k])
		}
	}
	return light, dark
}

// luminance is the WCAG relative luminance of hex colour c.
func luminance(c string) float64 {
	lin := func(s string) float64 {
		n, _ := strconv.ParseUint(s, 16, 8)
		v := float64(n) / 255
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c[0:2]) + 0.7152*lin(c[2:4]) + 0.0722*lin(c[4:6])
}

// contrast is the WCAG contrast ratio of a and b.
func contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// TestContrast: text and every status colour read at 4.5:1 or more where
// the pages put them (spec §12): --fg and --muted on the surfaces and on
// every -soft background; each status colour on the surfaces and on its own
// -soft background (its pill). Light and dark.
func TestContrast(t *testing.T) {
	light, dark := themeTokens(t)
	soft := map[string]string{"ok": "ok-soft", "warn": "warn-soft", "crit": "crit-soft", "accent": "accent-soft"}
	for name, theme := range map[string]map[string]string{"light": light, "dark": dark} {
		pairs := map[[2]string]bool{}
		for _, fg := range []string{"fg", "muted"} {
			for _, bg := range []string{"surface", "surface2", "ok-soft", "warn-soft", "crit-soft", "accent-soft"} {
				pairs[[2]string{fg, bg}] = true
			}
		}
		// --faint is text too (table heads, tags, pane status, hints):
		// on the page, the surfaces and the current nav item.
		for _, bg := range []string{"bg", "surface", "surface2", "accent-soft"} {
			pairs[[2]string{"faint", bg}] = true
		}
		for fg, own := range soft {
			pairs[[2]string{fg, "surface"}] = true
			pairs[[2]string{fg, "surface2"}] = true
			pairs[[2]string{fg, own}] = true
		}
		for p := range pairs {
			fg, bg := theme[p[0]], theme[p[1]]
			if fg == "" || bg == "" {
				t.Errorf("%s: --%s or --%s missing", name, p[0], p[1])
				continue
			}
			if r := contrast(fg, bg); r < 4.5 {
				t.Errorf("%s: --%s on --%s is %.2f:1, want at least 4.5:1", name, p[0], p[1], r)
			}
		}
	}
}

func TestContrastFormula(t *testing.T) {
	if r := contrast("000000", "ffffff"); math.Abs(r-21) > 0.01 {
		t.Fatalf("black on white %.2f", r)
	}
	if r := contrast("777777", "ffffff"); r > 4.5 || r < 4.4 {
		t.Fatalf("#777 on white %.2f", r)
	}
}

// declRE is one CSS rule: its selector and its declarations.
var declRE = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)

// TestNoStatusTextOnAnotherSoft guards the pairs TestContrast leaves out
// (spec §7 keeps the prototype's values): no rule puts a status colour's
// text on another status's -soft background.
func TestNoStatusTextOnAnotherSoft(t *testing.T) {
	colourRE := regexp.MustCompile(`(?:^|;)\s*color:\s*var\(--(ok|warn|crit|accent)\)`)
	bgRE := regexp.MustCompile(`background(?:-color)?:\s*var\(--(ok|warn|crit|accent)-soft\)`)
	check := func(css string) []string {
		var bad []string
		for _, m := range declRE.FindAllStringSubmatch(css, -1) {
			c, b := colourRE.FindStringSubmatch(m[2]), bgRE.FindStringSubmatch(m[2])
			if c != nil && b != nil && c[1] != b[1] {
				bad = append(bad, strings.TrimSpace(m[1]))
			}
		}
		return bad
	}
	if bad := check(string(mustStatic("cairn.css"))); len(bad) > 0 {
		t.Errorf("status text on another status's background: %v", bad)
	}
	if bad := check(".x{color:var(--ok);background:var(--crit-soft)}"); len(bad) != 1 {
		t.Errorf("the guard misses a crossed pair")
	}
}
