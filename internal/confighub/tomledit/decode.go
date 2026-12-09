package tomledit

import (
	"bytes"
	"errors"
	"strconv"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

type unstableErr = unstable.ParserError

// go-toml's decoder checks redefinitions with a list scan per key, which
// is quadratic in the number of tables (an 8 MiB Codex config of trust
// tables takes most of a minute). decode instead has go-toml decode each
// section (the root's key/value lines, or one header's) on its own, which
// validates every value, inline table and dotted key inside it, and joins
// the sections with TOML's table rules itself, in linear time:
//   - a header may pass through tables created by other headers or by
//     dotted keys, and into the last element of an array of tables, never
//     through an inline table, a value or a static array;
//   - [t] defines t once: t must be new or only created implicitly by an
//     earlier header's path, and its keys must not clash with what that
//     table already holds;
//   - [[t]] appends to an array of tables made by [[t]] only;
//   - tables made by dotted keys or written inline cannot be defined by a
//     header later (sub-tables of a dotted one can).
//
// The fuzz test compares the result with go-toml's whole-document decoder.

type tkind uint8

const (
	tImplicit tkind = iota + 1 // created by a header's path only
	tExplicit                  // defined by its own header
	tDotted                    // created by dotted keys
	tInline                    // an inline table (closed)
)

// aot is an array of tables while the document is joined.
type aot struct{ elems []map[string]any }

type builder struct {
	root  map[string]any
	kinds map[string]tkind // by pathID
}

// pathID extends id by one segment (length-prefixed, so any key is
// unambiguous); an array-of-tables element adds its index.
func pathID(id, seg string) string { return id + strconv.Itoa(len(seg)) + ":" + seg }

func elemID(id string, i int) string { return id + "#" + strconv.Itoa(i) + ";" }

// section is one run of key/value lines: the root's or one header's,
// with each statement's own (dotted) key parts.
type section struct {
	hdr        int // statement index of the header, -1 for the root
	start, end int // bytes of its key/value lines
	line       int // line of its first key/value
	locals     [][]string
}

// decodeSection is go-toml's decoder on one section's key/value lines.
func decodeSection(d *doc, s section) (map[string]any, error) {
	m := map[string]any{}
	if s.start >= s.end {
		return m, nil
	}
	if err := toml.Unmarshal(d.b[s.start:s.end], &m); err != nil {
		line := s.line
		var de *toml.DecodeError
		if errors.As(err, &de) {
			l, _ := de.Position()
			line += max(l-1, 0)
		}
		return nil, &MalformedError{Line: line, Reason: "not valid TOML"}
	}
	return m, nil
}

// mark records the tables a section's key/value lines create: the
// prefixes of dotted keys, and inline tables.
func (b *builder) mark(id string, s section, m map[string]any) {
	for _, local := range s.locals {
		cur := id
		for i, seg := range local {
			cur = pathID(cur, seg)
			if i < len(local)-1 {
				b.kinds[cur] = tDotted
				continue
			}
			if v, ok := lookup(m, local); ok {
				if _, isMap := v.(map[string]any); isMap {
					b.kinds[cur] = tInline
				}
			}
		}
	}
}

// walk goes to the table that holds the last segment of a header path,
// creating implicit tables on the way.
func (b *builder) walk(segs []string) (map[string]any, string, bool) {
	cur, id := b.root, ""
	for _, seg := range segs[:len(segs)-1] {
		id = pathID(id, seg)
		v, ok := cur[seg]
		if !ok {
			m := map[string]any{}
			cur[seg] = m
			b.kinds[id] = tImplicit
			cur = m
			continue
		}
		switch x := v.(type) {
		case map[string]any:
			if b.kinds[id] == tInline {
				return nil, "", false
			}
			cur = x
		case *aot:
			i := len(x.elems) - 1
			id = elemID(id, i)
			cur = x.elems[i]
		default:
			return nil, "", false
		}
	}
	return cur, id, true
}

// decode builds d.val from d.stmts.
func (d *doc) decode() error {
	b := &builder{kinds: map[string]tkind{}}
	var secs []section
	cur := section{hdr: -1}
	flush := func() { secs = append(secs, cur) }
	for i, s := range d.stmts {
		if s.kind == kKey {
			if len(cur.locals) == 0 {
				cur.start, cur.line = s.start, s.line
			}
			cur.end = s.end
			cur.locals = append(cur.locals, s.key[len(s.key)-s.local:])
			continue
		}
		flush()
		cur = section{hdr: i}
	}
	flush()
	for _, s := range secs {
		m, err := decodeSection(d, s)
		if err != nil {
			return err
		}
		if s.hdr < 0 {
			b.root = m
			b.mark("", s, m)
			continue
		}
		h := d.stmts[s.hdr]
		bad := &MalformedError{Line: h.line, Reason: "not valid TOML"}
		parent, pid, ok := b.walk(h.key)
		if !ok {
			return bad
		}
		last := h.key[len(h.key)-1]
		id := pathID(pid, last)
		v, exists := parent[last]
		switch {
		case h.kind == kArray && !exists:
			parent[last] = &aot{elems: []map[string]any{m}}
			b.mark(elemID(id, 0), s, m)
		case h.kind == kArray:
			a, isAot := v.(*aot)
			if !isAot {
				return bad
			}
			a.elems = append(a.elems, m)
			b.mark(elemID(id, len(a.elems)-1), s, m)
		case !exists:
			parent[last] = m
			b.kinds[id] = tExplicit
			b.mark(id, s, m)
		default:
			t, isMap := v.(map[string]any)
			if !isMap || b.kinds[id] != tImplicit {
				return bad
			}
			for k, x := range m {
				if _, dup := t[k]; dup {
					return bad
				}
				t[k] = x
			}
			b.kinds[id] = tExplicit
			b.mark(id, s, m)
		}
	}
	d.val = finishAot(b.root).(map[string]any)
	return nil
}

// finishAot turns every *aot into the []any go-toml returns.
func finishAot(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, w := range x {
			switch w.(type) {
			case map[string]any, *aot:
				x[k] = finishAot(w)
			}
		}
		return x
	case *aot:
		out := make([]any, len(x.elems))
		for i, e := range x.elems {
			out[i] = finishAot(e)
		}
		return out
	}
	return v
}

// errLine is the line of a go-toml parser error in body (0 when unknown).
func errLine(body []byte, err error) int {
	var pe *unstableErr
	if !errors.As(err, &pe) || len(pe.Highlight) == 0 {
		return 0
	}
	off := cap(body) - cap(pe.Highlight)
	if off < 0 || off > len(body) {
		return 0
	}
	return bytes.Count(body[:off], []byte("\n")) + 1
}
