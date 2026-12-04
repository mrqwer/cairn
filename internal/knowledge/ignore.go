package knowledge

import (
	"path"
	"strings"
)

// Match reports whether rel (slash separated, relative to the root) is
// ignored by any pattern. dir says rel is a directory. A subset of gitignore:
// `*`, `?`, `[...]` ([!...] negates) within a segment, `**` as a whole
// segment across segments, a leading `/` or any other `/` anchors at the
// root, a trailing `/` matches directories only, and a pattern without `/`
// matches any segment. An ignored directory ignores everything below it.
// Negation is not supported.
func Match(patterns []string, rel string, dir bool) bool {
	rel = strings.Trim(rel, "/")
	if rel == "" {
		return false
	}
	segs := strings.Split(rel, "/")
	for _, pat := range patterns {
		if matchOne(pat, segs, dir) {
			return true
		}
	}
	return false
}

func matchOne(pat string, segs []string, dir bool) bool {
	dirOnly := strings.HasSuffix(pat, "/")
	lead := strings.HasPrefix(pat, "/")
	pat = strings.Trim(pat, "/")
	if pat == "" {
		return false
	}
	anchored := lead || strings.Contains(pat, "/")
	ps := strings.Split(pat, "/")
	if !anchored {
		ps = append([]string{"**"}, ps...)
	}
	for k := 1; k <= len(segs); k++ {
		isDir := k < len(segs) || dir
		if dirOnly && !isDir {
			continue
		}
		if globSegs(ps, segs[:k]) {
			return true
		}
	}
	return false
}

// globSegs matches all of segs against ps; a "**" segment takes zero or more
// segments, but a trailing "**" needs at least one (a/** is what is inside a).
func globSegs(ps, segs []string) bool {
	if len(ps) == 0 {
		return len(segs) == 0
	}
	if ps[0] == "**" {
		if len(ps) == 1 {
			return len(segs) > 0
		}
		for i := 0; i <= len(segs); i++ {
			if globSegs(ps[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	return globSeg(ps[0], segs[0]) && globSegs(ps[1:], segs[1:])
}

func globSeg(p, s string) bool {
	// path.Match negates a class with ^; gitignore with !.
	var b strings.Builder
	inClass := false
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '\\' && i+1 < len(p):
			b.WriteByte(c)
			i++
			b.WriteByte(p[i])
			continue
		case c == '[' && !inClass:
			inClass = true
			b.WriteByte(c)
			if i+1 < len(p) && p[i+1] == '!' {
				b.WriteByte('^')
				i++
			}
			continue
		case c == ']' && inClass:
			inClass = false
		}
		b.WriteByte(c)
	}
	ok, err := path.Match(b.String(), s)
	return err == nil && ok
}
