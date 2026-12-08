// Package tomledit edits one table run or one key of a TOML document
// surgically (spec 8.2): every byte outside the edited span (BOM, CRLF or
// LF, comments, key order, unknown keys of newer tool releases,
// formatting) is kept as it was, and every edit checks the invariant of
// invariant.go before it is returned. go-toml/v2 is used only to parse
// (its unstable parser for where each statement lies, its decoder for the
// values of each section, joined in linear time by decode.go); a user's
// document is never re-encoded.
//
// Paths are dotted TOML keys ("mcp_servers.sample", "model"), quoted
// segments allowed (`mcp_servers."my.server"`); Path builds one from
// plain segments.
//
// A table is edited as its run: the "[path]" header line through every
// following statement and "[path.*]" sub-table, up to the next header
// not below path. The comment block directly above that next header, and
// any comment set apart from the run by a blank line, are not part of the
// run (they belong to what follows). A key is one key/value statement of
// the root (or of one table's own section), with its multi-line array or
// string; SetKey rewrites only the value bytes, so its key spelling and
// trailing comment stay. SetTable keeps the run's header line as written
// and replaces what follows it up to the end of the run's last statement,
// comments between its statements included.
//
// Limits (each refused, nothing written):
//   - A document that is not valid TOML, not UTF-8, or has a lone \r
//     outside a string is ErrMalformed (only one leading BOM is allowed).
//   - A table defined inline (`mcp_servers = { sample = … }`), by dotted
//     keys outside its run (`mcp_servers.sample.command = …`), through or
//     as an array of tables, with sub-tables outside its run, or only by
//     sub-tables, and a key that is a table or set by dotted keys, are
//     *NotSurgical with the line: "cannot edit surgically (line N)".
//   - A body for SetTable holds key/value lines only (no headers, not ending
//     in a comment line, which would read as the next header's); a value
//     for SetKey is one TOML value with nothing after it, and its key is
//     one segment (a dotted setting such as tui.notifications is a key of
//     the [tui] table: SetKey(doc, "tui", "notifications", v)).
//
// Notes for callers:
//   - Check accepts one contiguous change per call: several entries in one
//     file are checked edit by edit (before → after of each step).
//   - SetTable and SetKey return (doc, ErrUnchanged) when the value there
//     already equals the new one by ValueHash (jsonedit's canonical JSON
//     hash, so 1.0 == 1): a no-op, not a failure; the user's spelling
//     stays.
//   - A new table is appended at the end after one blank line; a new key
//     goes after the last key of its section (the root: before the first
//     header and the comment block above it). Persist Edit.Sep with the
//     entry: DeleteTableEdit/DeleteKeyEdit with that Sep undo the insert
//     byte for byte (while the run or key is still where it was put).
//   - Written lines take the document's line ending (the first line
//     ending found, else LF); a body or value whose multi-line strings
//     would change under that conversion is written with its own line
//     endings. A table run removed whole takes its trailing blank lines.
package tomledit

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/mrqwer/cairn/internal/confighub/jsonedit"
)

var (
	// ErrMalformed matches every *MalformedError: the document is not
	// valid TOML in UTF-8, so nothing is written.
	ErrMalformed = errors.New("malformed TOML")
	// ErrNotSurgical matches every *NotSurgical.
	ErrNotSurgical = errors.New("cannot edit surgically")
	// ErrNotFound: the table or key to remove is not there.
	ErrNotFound = errors.New("not found")
	// ErrUnchanged is returned with the input when an edit changes nothing.
	ErrUnchanged = errors.New("unchanged")
	// ErrPath: the path is not a dotted TOML key an editor accepts.
	ErrPath = errors.New("invalid TOML path")
	// ErrValue: the body or value to write is not what the editor takes.
	ErrValue = errors.New("invalid TOML value")
	// ErrInvariant: an edit would change bytes or values it does not own.
	ErrInvariant = errors.New("edit changes what it does not own")
)

// MalformedError names the 1-based line where the document stopped being
// valid TOML. Its text never quotes the document.
type MalformedError struct {
	Line   int
	Reason string
}

func (e *MalformedError) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Reason) }

// Is makes errors.Is(err, ErrMalformed) true.
func (e *MalformedError) Is(target error) bool { return target == ErrMalformed }

// NotSurgical: the table or key is declared in a form the editor does not
// cut (inline, dotted keys, array of tables, split run); Why says which.
type NotSurgical struct {
	Line int
	Why  string
}

func (e *NotSurgical) Error() string { return fmt.Sprintf("cannot edit surgically (line %d)", e.Line) }

// Is makes errors.Is(err, ErrNotSurgical) true.
func (e *NotSurgical) Is(target error) bool { return target == ErrNotSurgical }

// Edit is the result of an edit: Out is the new document, and Out differs
// from the input only in Out[Start:NewEnd], which replaced
// input[Start:OldEnd]. Created is true when the table or key was inserted;
// Sep is the separator inserted in front of it (a line ending, or two),
// to pass to DeleteTableEdit/DeleteKeyEdit for an exact undo.
type Edit struct {
	Out                   []byte
	Start, OldEnd, NewEnd int
	Created               bool
	Sep                   string
}

var bom = []byte("\xef\xbb\xbf")

// Statement kinds.
const (
	kTable = 't' // [table]
	kArray = 'a' // [[array of tables]]
	kKey   = 'k' // key = value
)

// stmt is one top-level statement. [start, end) are whole lines: from the
// start of its first line to after the line ending of its last line (or
// the end of the document).
type stmt struct {
	kind       byte
	start, end int
	key        []string // header path, or the full path of a key/value
	local      int      // key/value: segments of its own (dotted) key
	hdr        int      // key/value: index of its header, -1 for the root
	valStart   int      // key/value: the value bytes
	valEnd     int
	line       int
}

// doc is a parsed document; offsets are into b (BOM included).
type doc struct {
	b     []byte
	bom   int
	eol   string
	stmts []stmt
	val   map[string]any
}

func lineAt(b []byte, at int) int {
	if at > len(b) {
		at = len(b)
	}
	return bytes.Count(b[:at], []byte("\n")) + 1
}

// parse validates b (UTF-8, go-toml's parser, decode) and lists its
// statements with go-toml's own parser, so strings, arrays and comments
// are read exactly as the decoder reads them.
func parse(b []byte) (*doc, error) {
	if !utf8.Valid(b) {
		at := 0
		for at < len(b) {
			r, w := utf8.DecodeRune(b[at:])
			if r == utf8.RuneError && w <= 1 {
				break
			}
			at += w
		}
		return nil, &MalformedError{Line: lineAt(b, at), Reason: "not UTF-8 text"}
	}
	d := &doc{b: b, eol: "\n"}
	if bytes.HasPrefix(b, bom) {
		d.bom = len(bom)
	}
	if i := bytes.IndexByte(b, '\n'); i > 0 && b[i-1] == '\r' {
		d.eol = "\r\n"
	}
	body := b[d.bom:]
	var p unstable.Parser
	p.Reset(body)
	hdr := -1
	var table []string
	line, counted := 1, 0
	for p.NextExpression() {
		n := p.Expression()
		var s stmt
		segs, first, last := keyParts(n)
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			s = stmt{kind: kTable, key: segs, hdr: -1}
			if n.Kind == unstable.ArrayTable {
				s.kind = kArray
			}
			s.start, s.end = d.lineStart(d.bom+first), d.lineEnd(d.bom+last)
			table = segs
			hdr = len(d.stmts)
		case unstable.KeyValue:
			s = stmt{kind: kKey, key: append(slices.Clip(table), segs...), local: len(segs), hdr: hdr}
			s.valEnd = d.bom + int(n.Raw.Offset+n.Raw.Length)
			v := d.bom + last
			for v < s.valEnd && (b[v] == ' ' || b[v] == '\t' || b[v] == '=') {
				v++
			}
			s.valStart = v
			s.start, s.end = d.lineStart(d.bom+int(n.Raw.Offset)), d.lineEnd(s.valEnd)
		default:
			continue
		}
		line += bytes.Count(b[counted:s.start], []byte("\n"))
		counted = s.start
		s.line = line
		d.stmts = append(d.stmts, s)
	}
	if err := p.Error(); err != nil {
		if l := errLine(body, err); l > 0 {
			line = l
		}
		return nil, &MalformedError{Line: line, Reason: "not valid TOML"}
	}
	if err := d.decode(); err != nil {
		return nil, err
	}
	return d, nil
}

// keyParts is the decoded key of a header or key/value with the offset of
// its first byte and the end of its last part.
func keyParts(n *unstable.Node) (segs []string, first, last int) {
	first = -1
	it := n.Key()
	for it.Next() {
		k := it.Node()
		if first < 0 {
			first = int(k.Raw.Offset)
		}
		last = int(k.Raw.Offset + k.Raw.Length)
		segs = append(segs, string(k.Data))
	}
	return segs, first, last
}

func (d *doc) lineStart(at int) int {
	i := bytes.LastIndexByte(d.b[d.bom:at], '\n')
	return d.bom + i + 1
}

func (d *doc) lineEnd(at int) int {
	i := bytes.IndexByte(d.b[at:], '\n')
	if i < 0 {
		return len(d.b)
	}
	return at + i + 1
}

// rel is how key a relates to path p.
type rel int

const (
	relNone  rel = iota
	relEqual     // a == p
	relBelow     // p is a proper prefix of a
	relAbove     // a is a proper prefix of p
)

func relation(a, p []string) rel {
	n := min(len(a), len(p))
	for i := range n {
		if a[i] != p[i] {
			return relNone
		}
	}
	switch {
	case len(a) == len(p):
		return relEqual
	case len(a) > len(p):
		return relBelow
	}
	return relAbove
}

func refuse(s stmt, why string) error { return &NotSurgical{Line: s.line, Why: why} }

// run is where a table's run lies: statements [first, after), bytes
// [start, end) with the tail; contentEnd is the end of its last statement.
type run struct {
	first, after      int
	start, contentEnd int
	end               int
}

// table locates the run of p. found is false (and err nil) when nothing in
// the document declares p or anything below it.
func (d *doc) table(p []string) (r run, found bool, err error) {
	h := -1
	for i, s := range d.stmts {
		re := relation(s.key, p)
		switch {
		case s.kind == kArray && (re == relEqual || re == relAbove):
			return r, false, refuse(s, "an array of tables")
		case s.kind == kKey && (re == relEqual || re == relAbove):
			return r, false, refuse(s, "defined inline or as a value")
		case s.kind == kTable && re == relEqual && h < 0:
			h = i
		}
	}
	if h < 0 {
		for _, s := range d.stmts {
			if relation(s.key, p) == relBelow {
				return r, false, refuse(s, "defined by dotted keys or sub-tables, without a header of its own")
			}
		}
		return r, false, nil
	}
	after := h + 1
	for after < len(d.stmts) {
		s := d.stmts[after]
		if s.kind != kKey && relation(s.key, p) != relBelow {
			break
		}
		after++
	}
	for i, s := range d.stmts {
		if (i < h || i >= after) && relation(s.key, p) == relBelow {
			if s.kind == kKey {
				return r, false, refuse(s, "defined by dotted keys outside its table")
			}
			return r, false, refuse(s, "split into separate runs")
		}
	}
	r = run{first: h, after: after, start: d.stmts[h].start, contentEnd: d.stmts[after-1].end}
	next := len(d.b)
	if after < len(d.stmts) {
		next = d.stmts[after].start
	}
	r.end = d.tailEnd(r.contentEnd, next, after < len(d.stmts))
	return r, true, nil
}

// tailEnd is where a run's tail (blank and comment lines in [from, to))
// stops: at the first comment set apart by a blank line, or at the
// comment block directly above the next header.
func (d *doc) tailEnd(from, to int, header bool) int {
	type ln struct {
		start int
		blank bool
	}
	var lines []ln
	for at := from; at < to; {
		e := bytes.IndexByte(d.b[at:to], '\n')
		next := to
		if e >= 0 {
			next = at + e + 1
		}
		lines = append(lines, ln{at, len(bytes.Trim(d.b[at:next], " \t\r\n")) == 0})
		at = next
	}
	end := to
	sawBlank := false
	for _, l := range lines {
		if l.blank {
			sawBlank = true
			continue
		}
		if sawBlank {
			end = l.start
			break
		}
	}
	if header {
		k := len(lines)
		for k > 0 && !lines[k-1].blank {
			k--
		}
		if k < len(lines) && lines[k].start < end {
			end = lines[k].start
		}
	}
	return end
}

// commentBlockAbove is the start of the comment lines directly above the
// statement at index i (its own start when there are none).
func (d *doc) commentBlockAbove(i int) int {
	from := d.bom
	if i > 0 {
		from = d.stmts[i-1].end
	}
	at := d.stmts[i].start
	for at > from {
		ls := d.lineStart(at - 1)
		if ls < from || len(bytes.Trim(d.b[ls:at], " \t\r\n")) == 0 {
			break
		}
		at = ls
	}
	return at
}

// keySpot locates key k (one segment) of the section of table t (nil: the
// root). idx is its statement (-1 when missing); at is where a new one
// goes.
func (d *doc) keySpot(t []string, k string) (idx, at int, err error) {
	full := append(slices.Clip(t), k)
	hdr := -1
	if len(t) > 0 {
		r, found, err := d.table(t)
		if err != nil {
			return -1, 0, err
		}
		if !found {
			return -1, 0, ErrNotFound
		}
		hdr = r.first
	}
	idx = -1
	last := -1
	for i, s := range d.stmts {
		re := relation(s.key, full)
		switch {
		case s.kind != kKey && (re == relEqual || re == relBelow || re == relAbove && s.kind == kArray):
			return -1, 0, refuse(s, "a table, not a key")
		case s.kind == kKey && re == relEqual:
			if s.hdr != hdr || s.local != 1 {
				return -1, 0, refuse(s, "defined by dotted keys")
			}
			idx = i
		case s.kind == kKey && re == relBelow:
			return -1, 0, refuse(s, "a table defined by dotted keys")
		case s.kind == kKey && re == relAbove:
			return -1, 0, refuse(s, "defined inline")
		}
		if s.kind == kKey && s.hdr == hdr {
			last = i
		}
	}
	switch {
	case last >= 0:
		at = d.stmts[last].end
	case hdr >= 0:
		at = d.stmts[hdr].end
	default:
		at = len(d.b)
		for i, s := range d.stmts {
			if s.kind != kKey {
				at = d.commentBlockAbove(i)
				break
			}
		}
	}
	return idx, at, nil
}

// parsePath reads a dotted key with go-toml's parser (as a header line).
func parsePath(path string) ([]string, error) {
	if path == "" || strings.ContainsAny(path, "\r\n") || !utf8.ValidString(path) {
		return nil, ErrPath
	}
	src := []byte("[" + path + "]\n")
	var p unstable.Parser
	p.Reset(src)
	if !p.NextExpression() {
		return nil, ErrPath
	}
	n := p.Expression()
	if n.Kind != unstable.Table {
		return nil, ErrPath
	}
	segs, _, last := keyParts(n)
	rest := bytes.TrimLeft(src[last:], " \t")
	if len(segs) == 0 || string(rest) != "]\n" || p.NextExpression() || p.Error() != nil {
		return nil, ErrPath
	}
	return segs, nil
}

func isBare(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// quoteKey spells one key segment: bare when it can be, else a basic
// string with TOML escapes.
func quoteKey(s string) string {
	if isBare(s) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Path joins plain segments into a dotted TOML path, quoting each segment
// that is not a bare key.
func Path(segs ...string) string {
	q := make([]string, len(segs))
	for i, s := range segs {
		q[i] = quoteKey(s)
	}
	return strings.Join(q, ".")
}

// lookup is the value at segs of a decoded document.
func lookup(m map[string]any, segs []string) (any, bool) {
	var cur any = m
	for _, s := range segs {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = mm[s]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// ValueHash is the shared entry hash (jsonedit.ValueHash: sha256 of the
// canonical JSON of a decoded value, "" when it cannot be encoded, such
// as nan or inf). Dates and times hash as their RFC 3339 text.
func ValueHash(v any) string { return jsonedit.ValueHash(v) }

// Hash is ValueHash of the table or key at path; ok is false when the
// document holds nothing there.
func Hash(doc []byte, path string) (hash string, ok bool, err error) {
	segs, err := parsePath(path)
	if err != nil {
		return "", false, err
	}
	d, err := parse(doc)
	if err != nil {
		return "", false, err
	}
	v, ok := lookup(d.val, segs)
	if !ok {
		return "", false, nil
	}
	return ValueHash(v), true, nil
}

// sameValue: equal by the shared hash, or exactly (nan, inf).
func sameValue(a, b any) bool {
	if ha := ValueHash(a); ha != "" && ha == ValueHash(b) {
		return true
	}
	return equalValue(a, b)
}

// GetTable returns the run of the table at path: its header line through
// its sub-tables, up to the next header not below it, without the
// comments that belong to what follows.
func GetTable(doc []byte, path string) (span []byte, ok bool, err error) {
	segs, err := parsePath(path)
	if err != nil {
		return nil, false, err
	}
	d, err := parse(doc)
	if err != nil {
		return nil, false, err
	}
	r, found, err := d.table(segs)
	if err != nil || !found {
		return nil, false, err
	}
	return d.b[r.start:r.end], true, nil
}

// lines converts text to the document's line ending (LF and CRLF alike)
// and ends it with one.
func (d *doc) lines(text []byte) []byte {
	s := strings.ReplaceAll(string(text), "\r\n", "\n")
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return []byte(strings.ReplaceAll(s, "\n", d.eol))
}

// asGiven ends text with a line ending (the document's) without touching
// the rest.
func (d *doc) asGiven(text []byte) []byte {
	if len(text) > 0 && text[len(text)-1] != '\n' {
		return append(append([]byte(nil), text...), d.eol...)
	}
	return text
}

// endsLine reports whether the document ends with a line ending (or is
// empty past its BOM).
func (d *doc) endsLine() bool { return len(d.b) == d.bom || d.b[len(d.b)-1] == '\n' }

func splice(b []byte, start, end int, repl []byte) Edit {
	out := make([]byte, 0, len(b)-(end-start)+len(repl))
	out = append(append(append(out, b[:start]...), repl...), b[end:]...)
	return Edit{Out: out, Start: start, OldEnd: end, NewEnd: start + len(repl)}
}

// finish checks an edit against the invariant and, when want is not nil,
// that the owned value now equals want; it returns the edit or why not.
func finish(d *doc, e Edit, owned []string, want any, del bool) (Edit, error) {
	if bytes.Equal(e.Out, d.b) {
		return Edit{Out: d.b}, ErrUnchanged
	}
	a, err := parse(e.Out)
	if err != nil {
		return Edit{}, fmt.Errorf("%w: result does not parse: %w", ErrInvariant, err)
	}
	if err := check(d, a, [][]string{owned}, &e); err != nil {
		return Edit{}, err
	}
	got, ok := lookup(a.val, owned)
	switch {
	case del && ok:
		return Edit{}, fmt.Errorf("%w: the removed value is still there", ErrInvariant)
	case !del && (!ok || !equalValue(got, want)):
		return Edit{}, fmt.Errorf("%w: the written value reads back differently", ErrInvariant)
	}
	return e, nil
}

// readBody validates a table body: key/value lines only (not ending in a
// comment line), valid on its own.
func readBody(body []byte) (map[string]any, error) {
	if !utf8.Valid(body) || bytes.HasPrefix(body, bom) {
		return nil, fmt.Errorf("%w: body is not UTF-8 TOML", ErrValue)
	}
	var m map[string]any
	if err := toml.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("%w: body is not valid TOML", ErrValue)
	}
	var p unstable.Parser
	p.KeepComments = true
	p.Reset(body)
	lastComment := false
	for p.NextExpression() {
		k := p.Expression().Kind
		if k == unstable.Table || k == unstable.ArrayTable {
			return nil, fmt.Errorf("%w: body holds a table header", ErrValue)
		}
		lastComment = k == unstable.Comment
	}
	if lastComment {
		// It would read as the comment of whatever header follows.
		return nil, fmt.Errorf("%w: body ends with a comment line", ErrValue)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// SetTableEdit replaces the run of the table at path with its header line
// (kept as written) and body, or appends "[path]" and body at the end of
// the document after one blank line. body is key/value lines (nested
// tables inline, as RenderTable writes them).
func SetTableEdit(doc []byte, path string, body []byte) (Edit, error) {
	segs, err := parsePath(path)
	if err != nil {
		return Edit{}, err
	}
	d, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	want, err := readBody(body)
	if err != nil {
		return Edit{}, err
	}
	r, found, err := d.table(segs)
	if err != nil {
		return Edit{}, err
	}
	if found {
		if cur, _ := lookup(d.val, segs); sameValue(cur, want) {
			return Edit{Out: d.b}, ErrUnchanged
		}
	}
	var last error
	for _, text := range [][]byte{d.lines(body), d.asGiven(body)} {
		var e Edit
		if found {
			start := d.stmts[r.first].end
			repl := text
			if start == len(d.b) && !d.endsLine() {
				repl = append([]byte(d.eol), text...)
			}
			e = splice(d.b, start, r.contentEnd, repl)
		} else {
			sep := d.appendSep()
			repl := append([]byte(sep+"["+Path(segs...)+"]"+d.eol), text...)
			e = splice(d.b, len(d.b), len(d.b), repl)
			e.Created, e.Sep = true, sep
		}
		if e, last = finish(d, e, segs, want, false); last == nil || errors.Is(last, ErrUnchanged) {
			return e, last
		}
	}
	return Edit{}, last
}

// appendSep is what goes before a table appended at the end: nothing in
// an empty document or after a blank line, else what makes one blank line.
func (d *doc) appendSep() string {
	switch body := d.b[d.bom:]; {
	case len(body) == 0, bytes.HasSuffix(body, []byte("\n\n")), bytes.HasSuffix(body, []byte("\n\r\n")):
		return ""
	case body[len(body)-1] == '\n':
		return d.eol
	}
	return d.eol + d.eol
}

// SetTable is SetTableEdit returning the new document only.
func SetTable(doc []byte, path string, body []byte) ([]byte, error) {
	return out(SetTableEdit(doc, path, body))
}

// DeleteTableEdit removes the run of the table at path with its trailing
// blank lines. When the run ends the document and sep (an Edit.Sep the
// insert recorded) is right before it, sep goes too.
func DeleteTableEdit(doc []byte, path, sep string) (Edit, error) {
	segs, err := parsePath(path)
	if err != nil {
		return Edit{}, err
	}
	d, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	r, found, err := d.table(segs)
	if err != nil {
		return Edit{}, err
	}
	if !found {
		return Edit{}, ErrNotFound
	}
	start := r.start
	if r.end == len(d.b) && sep != "" && start-len(sep) >= d.bom && string(d.b[start-len(sep):start]) == sep {
		start -= len(sep)
	}
	return finish(d, splice(d.b, start, r.end, nil), segs, nil, true)
}

// DeleteTable is DeleteTableEdit without a recorded separator.
func DeleteTable(doc []byte, path string) ([]byte, error) {
	return out(DeleteTableEdit(doc, path, ""))
}

// readValue validates one TOML value on its own (nothing after it).
func readValue(value []byte) (any, error) {
	if !utf8.Valid(value) {
		return nil, fmt.Errorf("%w: not UTF-8", ErrValue)
	}
	src := append([]byte("k = "), value...)
	var m map[string]any
	if err := toml.Unmarshal(src, &m); err != nil {
		return nil, fmt.Errorf("%w: not one TOML value", ErrValue)
	}
	var p unstable.Parser
	p.Reset(src)
	if !p.NextExpression() {
		return nil, fmt.Errorf("%w: not one TOML value", ErrValue)
	}
	n := p.Expression()
	if n.Kind != unstable.KeyValue || int(n.Raw.Offset+n.Raw.Length) != len(bytes.TrimRight(src, " \t\r\n")) || p.NextExpression() {
		return nil, fmt.Errorf("%w: not one TOML value", ErrValue)
	}
	return m["k"], nil
}

// keyPaths reads a table path ("" for the root) and a one-segment key.
func keyPaths(table, key string) (t []string, k string, err error) {
	if table != "" {
		if t, err = parsePath(table); err != nil {
			return nil, "", err
		}
	}
	ks, err := parsePath(key)
	if err != nil {
		return nil, "", err
	}
	if len(ks) != 1 {
		return nil, "", fmt.Errorf("%w: a key is one segment", ErrPath)
	}
	return t, ks[0], nil
}

// SetKeyEdit sets key (one segment) in the section of table ("" for the
// root, where new keys go before the first header): the value bytes are
// replaced in place, or a "key = value" line is inserted after the
// section's last key. value is one TOML value.
func SetKeyEdit(doc []byte, table, key string, value []byte) (Edit, error) {
	t, k, err := keyPaths(table, key)
	if err != nil {
		return Edit{}, err
	}
	d, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	want, err := readValue(value)
	if err != nil {
		return Edit{}, err
	}
	idx, at, err := d.keySpot(t, k)
	if err != nil {
		return Edit{}, err
	}
	full := append(slices.Clip(t), k)
	if idx >= 0 {
		if cur, _ := lookup(d.val, full); sameValue(cur, want) {
			return Edit{Out: d.b}, ErrUnchanged
		}
	}
	trimmed := bytes.TrimRight(value, " \t\r\n")
	var last error
	for _, text := range [][]byte{bytes.TrimSuffix(d.lines(trimmed), []byte(d.eol)), trimmed} {
		var e Edit
		if idx >= 0 {
			s := d.stmts[idx]
			e = splice(d.b, s.valStart, s.valEnd, text)
		} else {
			sep := ""
			if at == len(d.b) && !d.endsLine() {
				sep = d.eol
			}
			line := append([]byte(sep+quoteKey(k)+" = "), text...)
			e = splice(d.b, at, at, append(line, d.eol...))
			e.Created, e.Sep = true, sep
		}
		if e, last = finish(d, e, full, want, false); last == nil || errors.Is(last, ErrUnchanged) {
			return e, last
		}
	}
	return Edit{}, last
}

// SetKey is SetKeyEdit returning the new document only.
func SetKey(doc []byte, table, key string, value []byte) ([]byte, error) {
	return out(SetKeyEdit(doc, table, key, value))
}

// SetTopKeyEdit is SetKeyEdit at the root.
func SetTopKeyEdit(doc []byte, key string, value []byte) (Edit, error) {
	return SetKeyEdit(doc, "", key, value)
}

// SetTopKey sets a top-level key (see SetKeyEdit).
func SetTopKey(doc []byte, key string, valueTOML []byte) ([]byte, error) {
	return out(SetKeyEdit(doc, "", key, valueTOML))
}

// DeleteKeyEdit removes the lines of key in the section of table ("" for
// the root), with a multi-line value. When they end the document and sep
// (an Edit.Sep the insert recorded) is right before them, sep goes too.
func DeleteKeyEdit(doc []byte, table, key, sep string) (Edit, error) {
	t, k, err := keyPaths(table, key)
	if err != nil {
		return Edit{}, err
	}
	d, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	idx, _, err := d.keySpot(t, k)
	if err != nil {
		return Edit{}, err
	}
	if idx < 0 {
		return Edit{}, ErrNotFound
	}
	s := d.stmts[idx]
	start := s.start
	if s.end == len(d.b) && sep != "" && start-len(sep) >= d.bom && string(d.b[start-len(sep):start]) == sep {
		start -= len(sep)
	}
	return finish(d, splice(d.b, start, s.end, nil), append(slices.Clip(t), k), nil, true)
}

// DeleteKey is DeleteKeyEdit without a recorded separator.
func DeleteKey(doc []byte, table, key string) ([]byte, error) {
	return out(DeleteKeyEdit(doc, table, key, ""))
}

// DeleteTopKeyEdit is DeleteKeyEdit at the root.
func DeleteTopKeyEdit(doc []byte, key, sep string) (Edit, error) {
	return DeleteKeyEdit(doc, "", key, sep)
}

// DeleteTopKey removes a top-level key line (see DeleteKeyEdit).
func DeleteTopKey(doc []byte, key string) ([]byte, error) {
	return out(DeleteKeyEdit(doc, "", key, ""))
}

func out(e Edit, err error) ([]byte, error) {
	if err != nil && !errors.Is(err, ErrUnchanged) {
		return nil, err
	}
	return e.Out, err
}

// RenderTable writes the body of one table (no header) with go-toml's
// encoder, nested tables inline: the keys of order first (those present,
// each once), then the others sorted. The body must read back as v
// (ValueHash), else ErrValue (nil values, unsigned integers above int64).
// path names the table in errors.
func RenderTable(path string, v map[string]any, order []string) ([]byte, error) {
	seen := map[string]bool{}
	var keys []string
	for _, k := range order {
		if _, ok := v[k]; ok && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	var rest []string
	for k := range v {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	keys = append(keys, rest...)
	var buf bytes.Buffer
	for _, k := range keys {
		var one bytes.Buffer
		enc := toml.NewEncoder(&one)
		enc.SetTablesInline(true)
		if err := encode(enc, map[string]any{k: v[k]}); err != nil {
			return nil, fmt.Errorf("%w: table %s, key %s: cannot encode", ErrValue, path, quoteKey(k))
		}
		buf.Write(one.Bytes())
	}
	back, err := readBody(buf.Bytes())
	if err != nil || ValueHash(back) == "" || ValueHash(back) != ValueHash(v) {
		return nil, fmt.Errorf("%w: table %s does not read back as written", ErrValue, path)
	}
	return buf.Bytes(), nil
}

// encode runs the encoder, turning its panics (values it cannot handle)
// into errors.
func encode(enc *toml.Encoder, v any) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("encode: %v", r)
		}
	}()
	return enc.Encode(v)
}
