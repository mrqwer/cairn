package web

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// appPalette is the owner's palette (spec ux-v2 §2.8) as app.css's
// literal tokens, dark and light: the only colour literals app.css may
// hold. Every other colour is a var() of these or a color-mix of them.
var appPalette = map[string]map[string]string{
	"dark": {
		"bg": "#0f0f0f", "panel": "#161616", "panel2": "#1b1b1b", "raise": "#212121", "over": "#1e1e1e", "term": "#0b0b0b",
		"line": "#353535", "sel": "#303030", "shade": "#000000",
		"fg": "#c5c7cb", "strong": "#e0e0e0", "muted": "#9aa1aa",
		"accent": "#7fa7bd", "ok": "#8fc98a", "warn": "#f6c177", "crit": "#eb6f92",
	},
	"light": {
		"bg": "#f4f5f7", "panel": "#ffffff", "panel2": "#f6f7f9", "raise": "#eef0f3", "over": "#ffffff", "term": "#f7f8fa",
		"line": "#d3d7dd", "sel": "#e2e8ee", "shade": "#14181c",
		"fg": "#2a2f36", "strong": "#111418", "muted": "#5a626d",
		"accent": "#2f6a88", "ok": "#2c7536", "warn": "#835500", "crit": "#b0234c",
	},
}

var (
	hexRE     = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`)
	hexDeclRE = regexp.MustCompile(`--([a-z0-9-]+):\s*(#[0-9a-fA-F]{3,8})\b`)
	colorFnRE = regexp.MustCompile(`\b(rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(`)
	namedRE   = regexp.MustCompile(`[:\s,(](white|black|red|green|blue|gray|grey|silver|orange|purple|pink|yellow|navy|teal|maroon|olive|lime|aqua|fuchsia)\s*[;,)}!]`)
	varUseRE  = regexp.MustCompile(`var\(--([a-zA-Z0-9-]+)\s*(,)?`)
	propDefRE = regexp.MustCompile(`(?:^|[{;\s])--([a-zA-Z0-9-]+)\s*:`)
	jsPropRE  = regexp.MustCompile(`setProperty\('--([a-z0-9-]+)'`)
	commentRE = regexp.MustCompile(`(?s)/\*.*?\*/`)
)

// TestAppCSSPalette: app.css holds no colour literal but the palette's
// tokens (the hex once, in its token's declaration, in the dark or the
// light block), no rgb()/hsl()/named colour, and uses no var() it does not
// define (or app.js does not set).
func TestAppCSSPalette(t *testing.T) {
	css := string(mustStatic("app.css"))
	for _, bad := range paletteOffenders(css, string(mustStatic("app.js"))) {
		t.Error(bad)
	}
	for _, theme := range appPalette {
		for name := range theme {
			if !strings.Contains(css, "var(--"+name+")") {
				t.Errorf("palette token --%s is never used", name)
			}
		}
	}
}

// TestAppCSSPaletteGuard: the guard sees what it must refuse.
func TestAppCSSPaletteGuard(t *testing.T) {
	for _, bad := range []string{".x{color:#c4a7e7}", ":root{--info:#c4a7e7}", ".x{background:rgba(0,0,0,.5)}", ".x{color:white}",
		".x{border:1px solid purple;}", ".x{color:var(--nope)}"} {
		if len(paletteOffenders(bad, "")) == 0 {
			t.Errorf("the guard misses %s", bad)
		}
	}
	if bad := paletteOffenders(":root{--accent:#7fa7bd;--d:1px}.x{white-space:nowrap;color:var(--accent);width:var(--dock,2px);height:var(--d)}", ""); len(bad) > 0 {
		t.Errorf("the guard refuses good CSS: %v", bad)
	}
}

// paletteOffenders lists what in css breaks the palette rule.
func paletteOffenders(css, js string) []string {
	css = commentRE.ReplaceAllString(css, "")
	allowed := map[string]bool{}
	for _, theme := range appPalette {
		for name, v := range theme {
			allowed[name+"="+v] = true
		}
	}
	var bad []string
	decl := map[int]bool{}
	for _, m := range hexDeclRE.FindAllStringSubmatchIndex(css, -1) {
		name, v := css[m[2]:m[3]], strings.ToLower(css[m[4]:m[5]])
		if !allowed[name+"="+v] {
			bad = append(bad, fmt.Sprintf("--%s:%s is not a palette token", name, v))
		}
		decl[m[4]] = true
	}
	for _, m := range hexRE.FindAllStringIndex(css, -1) {
		if !decl[m[0]] {
			bad = append(bad, fmt.Sprintf("colour literal %s outside the palette tokens: …%s…", css[m[0]:m[1]], around(css, m[0])))
		}
	}
	for _, m := range colorFnRE.FindAllStringIndex(css, -1) {
		bad = append(bad, fmt.Sprintf("colour function %s: …%s…", css[m[0]:m[1]], around(css, m[0])))
	}
	for _, m := range namedRE.FindAllStringSubmatchIndex(css, -1) {
		bad = append(bad, fmt.Sprintf("named colour %s: …%s…", css[m[2]:m[3]], around(css, m[2])))
	}
	defined := map[string]bool{}
	for _, m := range propDefRE.FindAllStringSubmatch(css, -1) {
		defined[m[1]] = true
	}
	for _, m := range jsPropRE.FindAllStringSubmatch(js, -1) {
		defined[m[1]] = true
	}
	for _, m := range varUseRE.FindAllStringSubmatch(css, -1) {
		if !defined[m[1]] && m[2] == "" {
			bad = append(bad, fmt.Sprintf("var(--%s) is used but never defined", m[1]))
		}
	}
	return bad
}

func around(s string, i int) string {
	a, b := max(0, i-40), min(len(s), i+30)
	return strings.Join(strings.Fields(s[a:b]), " ")
}

// appTokens are app.css's custom properties of a theme, unresolved: the
// :root block, then (light) the prefers-color-scheme block over it.
func appTokens(t *testing.T, theme string) map[string]string {
	t.Helper()
	css := commentRE.ReplaceAllString(string(mustStatic("app.css")), "")
	block := func(start string) string {
		i := strings.Index(css, start)
		if i < 0 {
			t.Fatalf("app.css has no %s block", start)
		}
		b := css[i+len(start):]
		return b[:strings.Index(b, "}")]
	}
	m := map[string]string{}
	add := func(body string) {
		for _, d := range strings.Split(body, ";") {
			k, v, ok := strings.Cut(d, ":")
			k = strings.TrimSpace(k)
			if ok && strings.HasPrefix(k, "--") {
				m[k[2:]] = strings.TrimSpace(v)
			}
		}
	}
	add(block(":root{"))
	if theme == "light" {
		add(block(`:root[data-theme="auto"]{`))
	}
	return m
}

type rgba struct{ r, g, b, a float64 }

func (c rgba) hex() string {
	return fmt.Sprintf("%02x%02x%02x", int(math.Round(c.r)), int(math.Round(c.g)), int(math.Round(c.b)))
}

// resolveColour evaluates a token's value: a hex, var(), transparent or a
// color-mix(in srgb, …) of those.
func resolveColour(tok map[string]string, v string, depth int) (rgba, error) {
	v = strings.TrimSpace(v)
	if depth > 12 {
		return rgba{}, fmt.Errorf("too deep: %s", v)
	}
	switch {
	case v == "transparent":
		return rgba{}, nil
	case strings.HasPrefix(v, "#") && len(v) == 7:
		n, err := strconv.ParseUint(v[1:], 16, 32)
		if err != nil {
			return rgba{}, err
		}
		return rgba{float64(n >> 16), float64(n >> 8 & 255), float64(n & 255), 1}, nil
	case strings.HasPrefix(v, "var(--") && strings.HasSuffix(v, ")"):
		name := v[6 : len(v)-1]
		raw, ok := tok[name]
		if !ok {
			return rgba{}, fmt.Errorf("no --%s", name)
		}
		return resolveColour(tok, raw, depth+1)
	case strings.HasPrefix(v, "color-mix(in srgb,") && strings.HasSuffix(v, ")"):
		args := splitTop(v[len("color-mix(in srgb,") : len(v)-1])
		if len(args) != 2 {
			return rgba{}, fmt.Errorf("color-mix with %d colours: %s", len(args), v)
		}
		var cs [2]rgba
		var ps [2]float64
		for i, a := range args {
			col, pct := a, -1.0
			if j := strings.LastIndex(a, " "); j > 0 {
				p := strings.TrimSpace(a[j+1:])
				if strings.HasPrefix(p, "var(--") {
					p = tok[p[6:len(p)-1]]
				}
				if f, err := strconv.ParseFloat(strings.TrimSuffix(p, "%"), 64); err == nil && strings.HasSuffix(p, "%") {
					col, pct = a[:j], f/100
				}
			}
			c, err := resolveColour(tok, col, depth+1)
			if err != nil {
				return rgba{}, err
			}
			cs[i], ps[i] = c, pct
		}
		switch {
		case ps[0] < 0 && ps[1] < 0:
			ps[0], ps[1] = .5, .5
		case ps[1] < 0:
			ps[1] = 1 - ps[0]
		case ps[0] < 0:
			ps[0] = 1 - ps[1]
		}
		// Premultiplied, as CSS mixes.
		a := cs[0].a*ps[0] + cs[1].a*ps[1]
		if a == 0 {
			return rgba{}, nil
		}
		mix := func(x, y float64) float64 { return (x*cs[0].a*ps[0] + y*cs[1].a*ps[1]) / a }
		return rgba{mix(cs[0].r, cs[1].r), mix(cs[0].g, cs[1].g), mix(cs[0].b, cs[1].b), a}, nil
	}
	return rgba{}, fmt.Errorf("not a colour: %s", v)
}

// splitTop splits s at its top-level commas.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// TestAppContrast: in both themes, text (fg, muted, faint) reads at
// 4.5:1 on the surfaces, each state colour on the surfaces and on its own
// soft background (its pill), and the text on a filled button on it.
func TestAppContrast(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		tok := appTokens(t, theme)
		col := func(name string) string {
			c, err := resolveColour(tok, "var(--"+name+")", 0)
			if err != nil {
				t.Fatalf("%s: --%s: %v", theme, name, err)
			}
			if c.a < 1 {
				t.Fatalf("%s: --%s is translucent", theme, name)
			}
			return c.hex()
		}
		var pairs [][2]string
		for _, fg := range []string{"fg", "muted", "faint", "strong"} {
			for _, bg := range []string{"bg", "panel", "panel2", "raise", "over", "term", "hover"} {
				pairs = append(pairs, [2]string{fg, bg})
			}
		}
		for _, fg := range []string{"fg", "muted", "strong"} {
			for _, bg := range []string{"sel", "accent-soft", "ok-soft", "warn-soft", "crit-soft"} {
				pairs = append(pairs, [2]string{fg, bg})
			}
		}
		for _, st := range []string{"accent", "ok", "warn", "crit"} {
			for _, bg := range []string{"bg", "panel", "panel2", "term", st + "-soft"} {
				pairs = append(pairs, [2]string{st, bg})
			}
		}
		pairs = append(pairs, [2]string{"on-accent", "accent"}, [2]string{"on-accent", "accent-hi"}, [2]string{"on-crit", "crit"})
		var bad []string
		for _, p := range pairs {
			if r := contrast(col(p[0]), col(p[1])); r < 4.5 {
				bad = append(bad, fmt.Sprintf("--%s on --%s %.2f:1", p[0], p[1], r))
			}
		}
		sort.Strings(bad)
		for _, b := range bad {
			t.Errorf("%s: %s, want at least 4.5:1", theme, b)
		}
	}
}
