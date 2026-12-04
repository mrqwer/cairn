package knowledge

import (
	"errors"
	"strings"
	"testing"
)

const (
	h40 = "9f8e7d6c5b4a3f2e1d0c9b8a7f6e5d4c3b2a1f0e"
	o40 = "1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b"
	h64 = "9f8e7d6c5b4a3f2e1d0c9b8a7f6e5d4c3b2a1f0e9f8e7d6c5b4a3f2e1d0c9b8a"
)

func TestParseAnchorTable(t *testing.T) {
	ok := []struct {
		in     string
		want   Anchor
		target string
	}{
		{"internal/db/pool.go", Anchor{Path: "internal/db/pool.go"}, "internal/db/pool.go"},
		{"api:Makefile", Anchor{Project: "api", Path: "Makefile"}, "api:Makefile"},
		{"internal/db/pool.go#L12-40 sym=NewPool at=" + h40 + " obj=" + o40,
			Anchor{Path: "internal/db/pool.go", Start: 12, End: 40, Symbol: "NewPool", Commit: h40, Object: o40}, "internal/db/pool.go"},
		{"api:Makefile at=" + h40 + " obj=" + o40, Anchor{Project: "api", Path: "Makefile", Commit: h40, Object: o40}, "api:Makefile"},
		{"api:internal/db/pool.go#L7", Anchor{Project: "api", Path: "internal/db/pool.go", Start: 7}, "api:internal/db/pool.go"},
		{"/etc/hosts sha256=" + h64, Anchor{Path: "/etc/hosts", SHA256: h64}, "/etc/hosts"},
		{"~/notes/x.md at=" + h64 + " obj=" + h64, Anchor{Path: "~/notes/x.md", Commit: h64, Object: h64}, "~/notes/x.md"},
	}
	for _, tc := range ok {
		got, err := ParseAnchor(tc.in)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%q = %+v, want %+v", tc.in, got, tc.want)
		}
		if got.Target() != tc.target {
			t.Errorf("%q Target = %q, want %q", tc.in, got.Target(), tc.target)
		}
		if got.String() != tc.in {
			t.Errorf("String = %q, want %q", got.String(), tc.in)
		}
	}
	bad := map[string]string{
		"empty":            "",
		"space in path":    "my file.go",
		"hash in path":     "a#b.go",
		"hash not range":   "a.go#x",
		"dotdot":           "a/../b.go",
		"dotdot leading":   "../b.go",
		"dotdot abs":       "/a/../b",
		"dotdot project":   "api:../x",
		"control char":     "a\x01b.go",
		"newline":          "a.go\nb",
		"hex too short":    "a.go at=abc",
		"hex 41":           "a.go at=" + h40 + "0",
		"obj bad char":     "a.go obj=" + strings.Repeat("g", 40),
		"sha256 40":        "a.go sha256=" + h40,
		"unknown field":    "a.go foo=bar",
		"duplicate field":  "a.go sym=A sym=B",
		"empty value":      "a.go sym=",
		"double space":     "a.go  sym=A",
		"trailing space":   "a.go ",
		"range zero":       "a.go#L0",
		"range reversed":   "a.go#L9-3",
		"range junk":       "a.go#L1-",
		"range huge":       "a.go#L99999999999",
		"empty segment":    "a//b.go",
		"project abs":      "api:/etc/passwd",
		"empty target":     "#L1",
		"sym control char": "a.go sym=a\x07",
	}
	for name, in := range bad {
		if _, err := ParseAnchor(in); err == nil {
			t.Errorf("%s: %q accepted", name, in)
		} else if !errors.Is(err, ErrAnchor) {
			t.Errorf("%s: error %v is not ErrAnchor", name, err)
		}
	}
}

func FuzzAnchorRoundTrip(f *testing.F) {
	for _, s := range []string{"a.go", "api:Makefile#L1-2 sym=X at=" + h40 + " obj=" + o40, "~/x sha256=" + h64, "/a/b#L3", "a:b:c", "x#L05"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		a, err := ParseAnchor(s)
		if err != nil {
			return
		}
		b, err := ParseAnchor(a.String())
		if err != nil {
			t.Fatalf("canonical form %q of %q rejected: %v", a.String(), s, err)
		}
		if a != b {
			t.Fatalf("round trip %q: %+v != %+v", s, a, b)
		}
	})
}
