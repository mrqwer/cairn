package knowledge

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/internal/fsx"
)

// Anchor ties a note to a file or directory, optionally to lines or a symbol,
// with a baseline (commit + object, or sha256 outside git).
type Anchor struct {
	Project, Path string
	Start, End    int
	Symbol        string
	Commit        string
	Object        string
	SHA256        string
}

// ErrAnchor is returned for text that is not a valid anchor.
var ErrAnchor = errors.New("invalid anchor")

func anchorErr(s, why string) error { return fmt.Errorf("%w %q: %s", ErrAnchor, s, why) }

func isHexN(s string, ns ...int) bool {
	ok := false
	for _, n := range ns {
		if len(s) == n {
			ok = true
		}
	}
	if !ok {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func validProject(p string) bool {
	if p == "" || !isKeyStart(p[0]) {
		return false
	}
	for i := 1; i < len(p); i++ {
		if !isKeyChar(p[i]) {
			return false
		}
	}
	return true
}

func parseLineNo(s string) (int, bool) {
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 1
}

// ParseAnchor parses the anchor grammar of the knowledge spec (7.1).
func ParseAnchor(s string) (Anchor, error) {
	var a Anchor
	if s == "" {
		return a, anchorErr(s, "empty")
	}
	toks := strings.Split(s, " ")
	for _, t := range toks {
		if t == "" {
			return a, anchorErr(s, "empty field or extra space")
		}
	}
	target := toks[0]
	if i := strings.IndexByte(target, '#'); i >= 0 {
		rng := target[i+1:]
		target = target[:i]
		if !strings.HasPrefix(rng, "L") {
			return a, anchorErr(s, "'#' must start a line range #L<start>[-<end>]")
		}
		rng = rng[1:]
		st, en, dash := strings.Cut(rng, "-")
		var ok bool
		if a.Start, ok = parseLineNo(st); !ok {
			return a, anchorErr(s, "bad line range")
		}
		if dash {
			if a.End, ok = parseLineNo(en); !ok || a.End < a.Start {
				return a, anchorErr(s, "bad line range")
			}
		}
	}
	if target == "" {
		return a, anchorErr(s, "empty target")
	}
	for i := 0; i < len(target); i++ {
		if target[i] == '#' {
			return a, anchorErr(s, "'#' in target")
		}
	}
	var rel string
	switch {
	case strings.HasPrefix(target, "/"):
		rel = target[1:]
		a.Path = target
	case strings.HasPrefix(target, "~/"):
		rel = target[2:]
		a.Path = target
	default:
		path := target
		if i := strings.IndexByte(target, ':'); i > 0 && validProject(target[:i]) {
			a.Project = target[:i]
			path = target[i+1:]
		}
		rel = path
		a.Path = path
	}
	if err := fsx.CleanRel(rel); err != nil {
		return Anchor{}, anchorErr(s, "unsafe target")
	}
	seen := map[string]bool{}
	for _, f := range toks[1:] {
		k, v, ok := strings.Cut(f, "=")
		if !ok || v == "" || seen[k] {
			return Anchor{}, anchorErr(s, "bad field "+strconv.Quote(f))
		}
		seen[k] = true
		switch k {
		case "sym":
			for i := 0; i < len(v); i++ {
				if v[i] < 0x20 || v[i] == 0x7f {
					return Anchor{}, anchorErr(s, "control character in sym")
				}
			}
			a.Symbol = v
		case "at":
			if !isHexN(v, 40, 64) {
				return Anchor{}, anchorErr(s, "at must be 40 or 64 hex digits")
			}
			a.Commit = v
		case "obj":
			if !isHexN(v, 40, 64) {
				return Anchor{}, anchorErr(s, "obj must be 40 or 64 hex digits")
			}
			a.Object = v
		case "sha256":
			if !isHexN(v, 64) {
				return Anchor{}, anchorErr(s, "sha256 must be 64 hex digits")
			}
			a.SHA256 = v
		default:
			return Anchor{}, anchorErr(s, "unknown field "+strconv.Quote(k))
		}
	}
	return a, nil
}

// Target is "project:path" or the bare path.
func (a Anchor) Target() string {
	if a.Project != "" {
		return a.Project + ":" + a.Path
	}
	return a.Path
}

// String is the canonical anchor text; ParseAnchor(a.String()) == a.
func (a Anchor) String() string {
	var b strings.Builder
	b.WriteString(a.Target())
	if a.Start > 0 {
		b.WriteString("#L" + strconv.Itoa(a.Start))
		if a.End > 0 {
			b.WriteString("-" + strconv.Itoa(a.End))
		}
	}
	for _, f := range [][2]string{{"sym", a.Symbol}, {"at", a.Commit}, {"obj", a.Object}, {"sha256", a.SHA256}} {
		if f[1] != "" {
			b.WriteString(" " + f[0] + "=" + f[1])
		}
	}
	return b.String()
}
