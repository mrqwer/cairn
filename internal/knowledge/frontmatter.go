// Package knowledge reads and models the user's Markdown notes: a tolerant
// frontmatter reader, the anchor grammar and the note summary model.
package knowledge

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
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
					case 'r':
						b.WriteByte('\r')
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

// KV is one frontmatter key cairn writes.
type KV struct {
	Name  string
	Value Value
}

// ErrFrontmatterTooLarge means a write would push the frontmatter past the
// reader's limits (16 KiB, 400 lines), so it could not be read back.
var ErrFrontmatterTooLarge = errors.New("frontmatter too large")

func validKeyName(n string) bool {
	if n == "" || !isKeyStart(n[0]) {
		return false
	}
	for i := 1; i < len(n); i++ {
		if !isKeyChar(n[i]) {
			return false
		}
	}
	return true
}

// SetKeys is a surgical frontmatter write: it replaces only the lines of the
// keys in set (written at their first occurrence, which is the one the reader
// takes, a block list's item lines included; later duplicates of a set key
// are dropped), appends the missing ones in set order before the closing
// "---", and removes every occurrence of the keys in del. Every other byte
// (BOM, line endings, foreign keys, comments, order, body) is kept. Data
// without a frontmatter block gets a new block at the start, after the BOM
// (none when set is empty: data is returned as is); a block that is closed
// but beyond the reader's limits is ErrFrontmatterTooLarge, an unclosed one
// counts as none. New lines end in CRLF when the first line does. Values a
// YAML reader would take for null, a boolean or a number are quoted. The
// result is read back and must yield exactly the set values.
func SetKeys(data []byte, set []KV, del []string) ([]byte, error) {
	setm := map[string]bool{}
	for _, k := range set {
		if !validKeyName(k.Name) {
			return nil, fmt.Errorf("invalid frontmatter key %q", k.Name)
		}
		if setm[k.Name] {
			return nil, fmt.Errorf("frontmatter key %q set twice", k.Name)
		}
		setm[k.Name] = true
	}
	delm := map[string]bool{}
	for _, d := range del {
		if !validKeyName(d) {
			return nil, fmt.Errorf("invalid frontmatter key %q", d)
		}
		if setm[d] {
			return nil, fmt.Errorf("frontmatter key %q both set and deleted", d)
		}
		delm[d] = true
	}
	fm := ParseFrontmatter(data)
	start := 0
	if fm.BOM {
		start = len(bomBytes)
	}
	var out bytes.Buffer
	out.Grow(len(data) + 256)
	out.Write(data[:start])
	if !fm.Present {
		if len(set) == 0 {
			return data, nil // nothing to set, nothing to delete
		}
		if closedBeyondLimits(data[start:]) {
			return nil, ErrFrontmatterTooLarge
		}
		_, _, crlf := nextLine(data[start:])
		eol := eolOf(crlf)
		out.WriteString("---" + eol)
		for _, k := range set {
			out.WriteString(renderKey(k, eol))
		}
		out.WriteString("---" + eol)
		out.Write(data[start:])
	} else {
		eol := eolOf(fm.CRLF)
		segs := splitRaw(data[start:fm.BodyOffset])
		if len(segs) != len(fm.Lines)+2 {
			return nil, errors.New("frontmatter: internal line count mismatch")
		}
		replace := map[int]string{}
		drop := map[int]bool{}
		done := map[string]bool{}
		// The reader takes the first occurrence of a key; cairn's own keys
		// (those set) are written there and their later duplicates dropped.
		for _, k := range fm.Keys {
			hit := delm[k.Name] || setm[k.Name]
			if setm[k.Name] && !done[k.Name] {
				done[k.Name] = true
				hit = true
				for _, kv := range set {
					if kv.Name == k.Name {
						replace[k.First] = renderKey(kv, eol)
					}
				}
			}
			if hit {
				for i := k.First; i <= k.Last; i++ {
					drop[i] = true
				}
			}
		}
		out.Write(segs[0])
		for i := range fm.Lines {
			if r, ok := replace[i]; ok {
				out.WriteString(r)
			}
			if !drop[i] {
				out.Write(segs[i+1])
			}
		}
		for _, k := range set {
			if !done[k.Name] {
				out.WriteString(renderKey(k, eol))
			}
		}
		out.Write(segs[len(segs)-1])
		out.Write(data[fm.BodyOffset:])
	}
	b := out.Bytes()
	got := ParseFrontmatter(b)
	if !got.Present {
		return nil, ErrFrontmatterTooLarge
	}
	for _, k := range set {
		if v, ok := got.Get(k.Name); !ok || !equalValue(v, k.Value) {
			return nil, fmt.Errorf("frontmatter key %q cannot be written", k.Name)
		}
	}
	for _, d := range del {
		if _, ok := got.Get(d); ok {
			return nil, fmt.Errorf("frontmatter key %q cannot be removed", d)
		}
	}
	return b, nil
}

// closedBeyondLimits reports whether b opens a frontmatter block whose
// closing "---" lies past the reader's limits: such a block is the user's
// frontmatter even though cairn cannot read it, so nothing is prepended.
func closedBeyondLimits(b []byte) bool {
	first, n, _ := nextLine(b)
	if n == 0 || first != "---" {
		return false
	}
	for pos := n; pos < len(b); {
		l, m, _ := nextLine(b[pos:])
		pos += m
		if l == "---" {
			return true
		}
	}
	return false
}

func eolOf(crlf bool) string {
	if crlf {
		return "\r\n"
	}
	return "\n"
}

// splitRaw splits b into lines that keep their terminators.
func splitRaw(b []byte) [][]byte {
	var out [][]byte
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			out = append(out, b)
			break
		}
		out = append(out, b[:i+1])
		b = b[i+1:]
	}
	return out
}

func equalValue(a, b Value) bool {
	if a.IsList != b.IsList {
		return false
	}
	if !a.IsList {
		return a.Scalar == b.Scalar
	}
	if len(a.List) != len(b.List) {
		return false
	}
	for i := range a.List {
		if a.List[i] != b.List[i] {
			return false
		}
	}
	return true
}

// renderKey writes one key: a scalar on its line, a list inline when every
// item is simple (anchors always as a block list, one per line).
func renderKey(k KV, eol string) string {
	v := k.Value
	if !v.IsList {
		if k.Name == "cairn" && v.Scalar == "1" {
			return "cairn: 1" + eol // the marker is written as the spec shows it
		}
		return k.Name + ": " + scalarText(v.Scalar) + eol
	}
	if len(v.List) == 0 {
		return k.Name + ": []" + eol
	}
	inline := k.Name != "anchors"
	for _, it := range v.List {
		if !inlineOK(it) {
			inline = false
		}
	}
	if inline {
		return k.Name + ": [" + strings.Join(v.List, ", ") + "]" + eol
	}
	var b strings.Builder
	b.WriteString(k.Name + ":" + eol)
	for _, it := range v.List {
		b.WriteString("  - " + scalarText(it) + eol)
	}
	return b.String()
}

// plainOK reports whether s reads back as itself when written unquoted, as
// a scalar value or a block list item.
func plainOK(s string) bool {
	if s == "" || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s)
	if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("/._~", r) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return !strings.Contains(s, " #") && !strings.Contains(s, ": ") && !strings.HasSuffix(s, ":")
}

func inlineOK(s string) bool {
	return plainOK(s) && !yamlSpecial(s) && !strings.ContainsAny(s, ",[]{}\"'")
}

// yamlSpecial reports whether a YAML reader (Obsidian) would read s as
// something other than a string: null, a boolean or a number.
func yamlSpecial(s string) bool {
	switch strings.ToLower(s) {
	case "null", "~", "yes", "no", "y", "n", "true", "false", "on", "off":
		return true
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return true
	}
	if _, err := strconv.ParseInt(strings.ReplaceAll(s, "_", ""), 0, 64); err == nil {
		return true
	}
	return false
}

func scalarText(s string) string {
	if plainOK(s) && !yamlSpecial(s) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\n':
			b.WriteString("\\n")
		case '\r':
			b.WriteString("\\r")
		case '\t':
			b.WriteString("\\t")
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
