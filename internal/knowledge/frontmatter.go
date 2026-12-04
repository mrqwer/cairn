// Package knowledge reads and models the user's Markdown notes: a tolerant
// frontmatter reader, the anchor grammar and the note summary model.
package knowledge

import (
	"bytes"
	"strings"
)

const (
	maxFrontmatterBytes = 16 << 10
	maxFrontmatterLines = 400
)

// Value is a parsed frontmatter value: a scalar or a list of scalars.
type Value struct {
	Scalar string
	List   []string
	IsList bool
}

// Key is one top-level frontmatter key. First and Last are inclusive line
// indexes into Frontmatter.Lines. An Opaque key holds a construct cairn does
// not read (nested map, block scalar, anchor); it is kept but ignored.
type Key struct {
	Name        string
	Value       Value
	Opaque      bool
	First, Last int
}

// Frontmatter is the leading "---" block of a note. Lines are the lines
// strictly between the two "---" lines, without line endings. BodyOffset is
// the byte offset in the parsed data where the body starts (after the
// optional BOM when there is no block).
type Frontmatter struct {
	Present, BOM, CRLF bool
	Lines              []string
	Keys               []Key
	BodyOffset         int
}

var bomBytes = []byte{0xEF, 0xBB, 0xBF}

// ParseFrontmatter reads the frontmatter of data. It never fails: a file
// without a well-formed block simply has Present == false.
func ParseFrontmatter(data []byte) Frontmatter {
	var f Frontmatter
	rest := data
	if bytes.HasPrefix(rest, bomBytes) {
		f.BOM = true
		rest = rest[len(bomBytes):]
	}
	f.BodyOffset = len(data) - len(rest)
	off := f.BodyOffset

	first, n, crlf := nextLine(rest)
	if n == 0 || first != "---" {
		return f
	}
	lines := []string{}
	pos := n
	count := 1
	for pos < len(rest) {
		if pos > maxFrontmatterBytes || count >= maxFrontmatterLines {
			return Frontmatter{BOM: f.BOM, BodyOffset: f.BodyOffset}
		}
		l, n, _ := nextLine(rest[pos:])
		pos += n
		count++
		if pos > maxFrontmatterBytes {
			return Frontmatter{BOM: f.BOM, BodyOffset: f.BodyOffset}
		}
		if l == "---" {
			f.Present = true
			f.CRLF = crlf
			f.Lines = lines
			f.BodyOffset = off + pos
			f.Keys = parseKeys(lines)
			return f
		}
		lines = append(lines, l)
	}
	return Frontmatter{BOM: f.BOM, BodyOffset: f.BodyOffset}
}

// nextLine returns the first line of b without its terminator, the number of
// bytes consumed and whether the terminator was CRLF.
func nextLine(b []byte) (string, int, bool) {
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return strings.TrimSuffix(string(b), "\r"), len(b), false
	}
	l := b[:i]
	crlf := len(l) > 0 && l[len(l)-1] == '\r'
	if crlf {
		l = l[:len(l)-1]
	}
	return string(l), i + 1, crlf
}

// Get returns the value of the first key called name, unless that key is
// opaque.
func (f Frontmatter) Get(name string) (Value, bool) {
	for _, k := range f.Keys {
		if k.Name == name {
			if k.Opaque {
				return Value{}, false
			}
			return k.Value, true
		}
	}
	return Value{}, false
}

func isKeyStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

func isKeyChar(c byte) bool { return isKeyStart(c) || c == '-' || c == '.' }

// splitKeyLine recognises a top-level "key: rest" line.
func splitKeyLine(l string) (name, rest string, ok bool) {
	if l == "" || !isKeyStart(l[0]) {
		return "", "", false
	}
	i := 1
	for i < len(l) && isKeyChar(l[i]) {
		i++
	}
	j := i
	for j < len(l) && l[j] == ' ' {
		j++
	}
	if j >= len(l) || l[j] != ':' {
		return "", "", false
	}
	j++
	if j < len(l) && l[j] != ' ' && l[j] != '\t' {
		return "", "", false
	}
	return l[:i], strings.TrimSpace(l[j:]), true
}

func parseKeys(lines []string) []Key {
	var keys []Key
	for i := 0; i < len(lines); i++ {
		name, rest, ok := splitKeyLine(lines[i])
		if !ok {
			// stray line before any key, or a continuation handled below
			continue
		}
		k := Key{Name: name, First: i, Last: i}
		j := i + 1
		for j < len(lines) {
			if _, _, isKey := splitKeyLine(lines[j]); isKey {
				break
			}
			j++
		}
		// trailing blank lines and comments belong to nobody
		last := j - 1
		for last > i && isBlankOrComment(lines[last]) {
			last--
		}
		k.Last = last
		cont := lines[i+1 : last+1]
		k.Value, k.Opaque = parseValue(rest, cont)
		keys = append(keys, k)
		i = j - 1
	}
	return keys
}

func isBlankOrComment(l string) bool {
	t := strings.TrimSpace(l)
	return t == "" || strings.HasPrefix(t, "#")
}

func parseValue(rest string, cont []string) (Value, bool) {
	rest = stripComment(rest)
	if rest == "" {
		var items []string
		any := false
		for _, l := range cont {
			if isBlankOrComment(l) {
				continue
			}
			any = true
			t := strings.TrimSpace(l)
			if !strings.HasPrefix(t, "- ") && t != "-" {
				return Value{}, true
			}
			item := stripComment(strings.TrimSpace(strings.TrimPrefix(t, "-")))
			if item == "" || item[0] == '|' || item[0] == '>' || item[0] == '&' || item[0] == '*' || item[0] == '{' || item[0] == '[' {
				return Value{}, true
			}
			if _, _, isMap := splitKeyLine(item); isMap {
				return Value{}, true
			}
			items = append(items, unquote(item))
		}
		if !any {
			return Value{}, false
		}
		return Value{List: items, IsList: true}, false
	}
	for _, l := range cont {
		if !isBlankOrComment(l) {
			return Value{}, true // multi-line plain scalar or similar
		}
	}
	switch rest[0] {
	case '|', '>', '&', '*', '!', '{', '%', '@', '`':
		return Value{}, true
	case '[':
		if !strings.HasSuffix(rest, "]") {
			return Value{}, true
		}
		items, ok := splitInline(rest[1 : len(rest)-1])
		if !ok {
			return Value{}, true
		}
		return Value{List: items, IsList: true}, false
	}
	return Value{Scalar: unquote(rest)}, false
}

// stripComment removes a trailing " # comment" from an unquoted value.
func stripComment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || s[0] == '"' || s[0] == '\'' {
		return s
	}
	if s[0] == '#' {
		return ""
	}
	if i := strings.Index(s, " #"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

func unquote(s string) string {
	if len(s) >= 2 {
		switch {
		case s[0] == '\'' && s[len(s)-1] == '\'':
			return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
		case s[0] == '"' && s[len(s)-1] == '"':
			in := s[1 : len(s)-1]
			var b strings.Builder
			for i := 0; i < len(in); i++ {
				if in[i] == '\\' && i+1 < len(in) {
					i++
					switch in[i] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					default:
						b.WriteByte(in[i])
					}
					continue
				}
				b.WriteByte(in[i])
			}
			return b.String()
		}
	}
	return s
}

// splitInline splits "a, 'b, c', d" on commas outside quotes.
func splitInline(s string) ([]string, bool) {
	var items []string
	var cur strings.Builder
	var q byte
	flush := func() {
		t := strings.TrimSpace(cur.String())
		cur.Reset()
		if t != "" {
			items = append(items, unquote(t))
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case q != 0:
			cur.WriteByte(c)
			if c == '\\' && q == '"' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
			} else if c == q {
				q = 0
			}
		case c == '"' || c == '\'':
			q = c
			cur.WriteByte(c)
		case c == '[' || c == ']' || c == '{' || c == '}':
			return nil, false
		case c == ',':
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	if q != 0 {
		return nil, false
	}
	flush()
	return items, true
}
