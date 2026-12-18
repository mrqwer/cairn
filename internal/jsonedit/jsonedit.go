// Package jsonedit edits one member or array element of a JSON document
// surgically (spec 8.2): every byte outside the edited span (BOM, line
// endings, a lone \r, key order, unknown keys, formatting) is kept as it
// was, and every edit checks the invariant of invariant.go before it is
// returned. Paths are JSON pointers (RFC 6901: "/mcpServers/github",
// "/hooks/Notification"). Only strict JSON is edited: comments, trailing
// commas, duplicate keys at any depth, a root that is not an object and
// invalid UTF-8 are ErrMalformed; JSONC is not guessed at.
//
// Array elements cairn owns are found by ValueHash, never by index; of
// several elements with that hash the one whose bytes equal what cairn
// wrote (Edit.Wrote) is preferred, else the last. Numbers hash by exact
// value (1.0 == 1, but 12345678901234567890 != …891).
//
// Notes for callers:
//   - Check accepts one contiguous change per call: several entries in one
//     file are checked edit by edit (before → after of each step).
//   - Set, AppendElem and PruneEmpty return (doc, ErrUnchanged) for an
//     edit that changes nothing; that is a no-op, not a failure.
//   - Persist Edit.Created, the leaf pointer and Edit.Wrote with the entry:
//     Delete(Created) undoes an insert; after removing the leaf (Delete or
//     DeleteElem), PruneEmpty(Created, leaf) removes the objects the insert
//     created when nothing else was added to them.
//   - An insert into an empty root object writes its member on its own
//     line indented two spaces (spec 8.2: indent inferred, else two
//     spaces); an empty object inside a one-line document stays one line.
//   - Insert then delete restores the bytes exactly when the receiving
//     object or array already had members, or was a compact "{}"/"[]"
//     below the root of a one-line document, or "{" line break,
//     indentation "}" in a multi-line file. A compact "{}" root becomes
//     "{\n}" after insert then delete. An insert into
//     an empty container written another way ("[ ]", "{\n\n}") rewrites
//     the white space inside it; that white space is the owned gap (8.2),
//     and undo is the inverse per entry (8.3), not a byte restore. Set on
//     an empty file creates the root; removing its only member leaves
//     "{\n}\n", so a file cairn created is removed as a whole file.
package jsonedit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

var (
	// ErrMalformed matches every *MalformedError: the document is not
	// strict JSON with an object at the root, so nothing is written.
	ErrMalformed = errors.New("malformed JSON")
	// ErrNotFound: the member or element to remove is not there.
	ErrNotFound = errors.New("not found")
	// ErrUnchanged is returned with the input when an edit changes nothing.
	ErrUnchanged = errors.New("unchanged")
	// ErrType: the path runs through, or ends at, a value of another kind
	// (a member below a string, an element of an object).
	ErrType = errors.New("value of another kind on the path")
	// ErrPointer: the path is not a JSON pointer an editor accepts.
	ErrPointer = errors.New("invalid JSON pointer")
	// ErrValue: the value to write is not one JSON value in UTF-8.
	ErrValue = errors.New("invalid JSON value")
	// ErrInvariant: an edit would change bytes or values it does not own.
	ErrInvariant = errors.New("edit changes what it does not own")
)

// MalformedError names the 1-based line where the document stopped being
// strict JSON. Its text never quotes the document.
type MalformedError struct {
	Line   int
	Reason string
}

func (e *MalformedError) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Reason) }

// Is makes errors.Is(err, ErrMalformed) true.
func (e *MalformedError) Is(target error) bool { return target == ErrMalformed }

// Edit is the result of an edit: Out is the new document, and Out differs
// from the input only in Out[Start:NewEnd], which replaced
// input[Start:OldEnd]. Created is the pointer of the outermost member the
// edit added ("" when it replaced or removed): deleting it undoes the
// insert, and PruneEmpty on it removes what an insert created once the
// owned leaf is gone. Wrote is the exact bytes of the value or element the
// edit wrote (nil for a removal); FindElemWritten prefers an element with
// these bytes among several equal ones.
type Edit struct {
	Out                   []byte
	Start, OldEnd, NewEnd int
	Created               string
	Wrote                 []byte
}

// maxDepth bounds nesting, as the plan's JSON check does.
const maxDepth = 10000

var bom = []byte("\xef\xbb\xbf")

// node is one value: kind '{', '[' or 'v' (scalar); [start, end) is its
// span. A member also has its key and the span [keyStart, keyEnd) of the
// key string; an element has keyStart == start.
type node struct {
	kind             byte
	start, end       int
	keyStart, keyEnd int
	key              string
	kids             []*node
	hash             string // ValueHash, computed on demand
}

// tree is a parsed document; root is nil for an empty document (nothing
// but white space and a BOM).
type tree struct {
	doc  []byte
	bom  int
	root *node
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func malformedAt(doc []byte, at int, reason string) error {
	if at > len(doc) {
		at = len(doc)
	}
	return &MalformedError{Line: bytes.Count(doc[:at], []byte("\n")) + 1, Reason: reason}
}

// parse reads doc with encoding/json's tokenizer (strict: no comments, no
// trailing commas) and records every value's span from InputOffset.
func parse(doc []byte) (*tree, error) {
	if !utf8.Valid(doc) {
		at := 0
		for at < len(doc) {
			r, w := utf8.DecodeRune(doc[at:])
			if r == utf8.RuneError && w <= 1 {
				break
			}
			at += w
		}
		return nil, malformedAt(doc, at, "not UTF-8 text")
	}
	t := &tree{doc: doc}
	if bytes.HasPrefix(doc, bom) {
		t.bom = len(bom)
	}
	body := doc[t.bom:]
	if len(bytes.TrimLeft(body, " \t\r\n")) == 0 {
		return t, nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	type frame struct {
		n       *node
		wantKey bool
		key     string
		ks, ke  int
		seen    map[string]struct{}
	}
	var stack []*frame
	closed := false
	attach := func(n *node) {
		if len(stack) == 0 {
			return
		}
		f := stack[len(stack)-1]
		if f.n.kind == '{' {
			n.key, n.keyStart, n.keyEnd = f.key, f.ks, f.ke
			f.wantKey = true
		} else {
			n.keyStart, n.keyEnd = n.start, n.start
		}
		f.n.kids = append(f.n.kids, n)
	}
	for {
		prev := int(dec.InputOffset())
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		end := int(dec.InputOffset())
		if err != nil {
			at := end
			var se *json.SyntaxError
			if errors.As(err, &se) {
				at = int(se.Offset)
			}
			if len(stack) >= maxDepth-1 {
				// encoding/json refuses nesting past its own limit.
				return nil, malformedAt(doc, t.bom+at, "nested too deeply")
			}
			return nil, malformedAt(doc, t.bom+at, "not strict JSON (a comment, a trailing comma or a syntax error)")
		}
		if closed {
			return nil, malformedAt(doc, t.bom+end, "more than one JSON value")
		}
		start := prev
		for start < end && (isSpace(body[start]) || body[start] == ',' || body[start] == ':') {
			start++
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				if len(stack) == 0 && d != '{' {
					return nil, malformedAt(doc, t.bom+start, "not an object at the root")
				}
				if len(stack) >= maxDepth {
					return nil, malformedAt(doc, t.bom+start, "nested too deeply")
				}
				n := &node{kind: byte(d), start: t.bom + end - 1}
				attach(n)
				if t.root == nil {
					t.root = n
				}
				stack = append(stack, &frame{n: n, wantKey: d == '{'})
			case '}', ']':
				f := stack[len(stack)-1]
				f.n.end = t.bom + end
				stack = stack[:len(stack)-1]
				closed = len(stack) == 0
			}
			continue
		}
		if len(stack) == 0 {
			return nil, malformedAt(doc, t.bom+start, "not an object at the root")
		}
		f := stack[len(stack)-1]
		if f.n.kind == '{' && f.wantKey {
			k := tok.(string)
			if f.seen == nil && len(f.n.kids) >= 16 {
				f.seen = make(map[string]struct{}, 2*len(f.n.kids))
				for _, c := range f.n.kids {
					f.seen[c.key] = struct{}{}
				}
			}
			dup := false
			if f.seen != nil {
				_, dup = f.seen[k]
				f.seen[k] = struct{}{}
			} else {
				for _, c := range f.n.kids {
					dup = dup || c.key == k
				}
			}
			if dup {
				return nil, malformedAt(doc, t.bom+start, "duplicate key")
			}
			f.key, f.ks, f.ke, f.wantKey = k, t.bom+start, t.bom+end, false
			continue
		}
		attach(&node{kind: 'v', start: t.bom + start, end: t.bom + end})
	}
	if !closed {
		return nil, malformedAt(doc, len(doc), "unexpected end of JSON")
	}
	return t, nil
}

// find returns the index of the member named key, or -1.
func (n *node) find(key string) int {
	for i, c := range n.kids {
		if c.key == key {
			return i
		}
	}
	return -1
}

// parsePointer splits an RFC 6901 pointer; "" is the root.
func parsePointer(ptr string) ([]string, error) {
	if ptr == "" {
		return nil, nil
	}
	if ptr[0] != '/' {
		return nil, fmt.Errorf("%w: must start with /", ErrPointer)
	}
	parts := strings.Split(ptr[1:], "/")
	for i, p := range parts {
		for j := 0; j < len(p); j++ {
			if p[j] == '~' && (j+1 == len(p) || (p[j+1] != '0' && p[j+1] != '1')) {
				return nil, fmt.Errorf("%w: ~ must be ~0 or ~1", ErrPointer)
			}
		}
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
	}
	return parts, nil
}

func editPointer(ptr string) ([]string, error) {
	toks, err := parsePointer(ptr)
	if err == nil && len(toks) == 0 {
		err = fmt.Errorf("%w: the root itself is not edited", ErrPointer)
	}
	return toks, err
}

// pointerOf builds a pointer from tokens.
func pointerOf(toks []string) string {
	var b strings.Builder
	for _, t := range toks {
		b.WriteByte('/')
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(t, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

// ElemPointer names an owned array element for Check: the array's pointer
// and the element's ValueHash. A token "#<hash>" below an array selects
// elements by value (array indices are digits, so it cannot be confused).
func ElemPointer(ptr, valueHash string) string { return ptr + "/#" + valueHash }

// compactValue validates one JSON value (strict, as a document: no
// duplicate keys) and returns it compacted.
func compactValue(v []byte) ([]byte, error) {
	if !utf8.Valid(v) || !json.Valid(v) {
		return nil, ErrValue
	}
	var b bytes.Buffer
	if err := json.Compact(&b, v); err != nil {
		return nil, ErrValue
	}
	if _, err := parse(nest([]string{""}, b.Bytes())); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrValue, err)
	}
	return b.Bytes(), nil
}

// keyJSON encodes a member name without HTML escaping.
func keyJSON(k string) []byte {
	b, _ := marshal(k)
	return b
}

// Get returns the exact bytes of the value at ptr ("" is the whole root).
// An array is entered by a decimal index. A missing value is ok == false
// with no error.
func Get(doc []byte, ptr string) (raw []byte, ok bool, err error) {
	toks, err := parsePointer(ptr)
	if err != nil {
		return nil, false, err
	}
	t, err := parse(doc)
	if err != nil {
		return nil, false, err
	}
	n := t.root
	for _, tok := range toks {
		if n == nil {
			return nil, false, nil
		}
		switch n.kind {
		case '{':
			i := n.find(tok)
			if i < 0 {
				return nil, false, nil
			}
			n = n.kids[i]
		case '[':
			i := pointerIndex(tok)
			if i < 0 || i >= len(n.kids) {
				return nil, false, nil
			}
			n = n.kids[i]
		default:
			return nil, false, nil
		}
	}
	if n == nil {
		return nil, false, nil
	}
	return t.doc[n.start:n.end], true, nil
}

// pointerIndex parses an RFC 6901 array index (no sign, no leading zero).
func pointerIndex(tok string) int {
	if tok == "" || (len(tok) > 1 && tok[0] == '0') || len(tok) > 9 {
		return -1
	}
	i := 0
	for _, c := range tok {
		if c < '0' || c > '9' {
			return -1
		}
		i = i*10 + int(c-'0')
	}
	return i
}

// layout is how a container lays out its children.
type layout struct {
	multi  bool   // children on their own lines
	indent string // indentation of a child line
	unit   string // one indentation step
	colon  string // between a key and its value
	comma  string // after a comma between children on one line
}

func (t *tree) eol() string {
	i := bytes.IndexByte(t.doc, '\n')
	if i > 0 && t.doc[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// lineIndent is the leading white space of the line holding pos.
func (t *tree) lineIndent(pos int) string {
	ls := pos
	for ls > t.bom && t.doc[ls-1] != '\n' {
		ls--
	}
	e := ls
	for e < pos && (t.doc[e] == ' ' || t.doc[e] == '\t') {
		e++
	}
	return string(t.doc[ls:e])
}

// ownLine returns the start of pos's line when only spaces and tabs
// precede pos on it and a line break precedes the line.
func (t *tree) ownLine(pos int) (int, bool) {
	i := pos
	for i > t.bom && (t.doc[i-1] == ' ' || t.doc[i-1] == '\t') {
		i--
	}
	if i > t.bom && t.doc[i-1] == '\n' {
		return i, true
	}
	return pos, false
}

// unit is the document's indentation step: the root's child indentation,
// else two spaces.
func (t *tree) unit() string {
	r := t.root
	if r != nil && len(r.kids) > 0 && bytes.IndexByte(t.doc[r.start:r.kids[0].keyStart], '\n') >= 0 {
		if _, own := t.ownLine(r.kids[0].keyStart); own {
			base := t.lineIndent(r.start)
			ci := t.lineIndent(r.kids[0].keyStart)
			if strings.HasPrefix(ci, base) && len(ci) > len(base) {
				return ci[len(base):]
			}
		}
	}
	return "  "
}

func (t *tree) layoutOf(c *node) layout {
	l := layout{unit: t.unit()}
	base := t.lineIndent(c.start)
	if len(c.kids) == 0 {
		// Nothing to infer from in an empty root: two-space lines (spec
		// 8.2); an empty object inside a one-line document stays one line.
		l.multi = c == t.root || t.root != nil && bytes.IndexByte(t.doc[t.root.start:t.root.end], '\n') >= 0
		l.indent = base + l.unit
		if l.multi {
			l.colon = ": "
		} else {
			l.colon = ":"
		}
		return l
	}
	first, last := c.kids[0], c.kids[len(c.kids)-1]
	l.multi = bytes.IndexByte(t.doc[c.start:first.keyStart], '\n') >= 0
	switch {
	case !l.multi:
	case func() bool { _, own := t.ownLine(last.keyStart); return own }():
		l.indent = t.lineIndent(last.keyStart)
	case func() bool { _, own := t.ownLine(first.keyStart); return own }():
		l.indent = t.lineIndent(first.keyStart)
	default:
		l.indent = base + l.unit
	}
	if l.multi {
		if ci := l.indent; strings.HasPrefix(ci, base) && len(ci) > len(base) {
			l.unit = ci[len(base):]
		}
	}
	if c.kind == '{' {
		l.colon = string(t.doc[last.keyEnd:last.start])
		if strings.ContainsAny(l.colon, "\r\n") || strings.Count(l.colon, ":") != 1 {
			l.colon = ": "
			if !l.multi {
				l.colon = ":"
			}
		}
	}
	if !l.multi {
		if len(c.kids) >= 2 {
			gap := t.doc[c.kids[len(c.kids)-2].end:last.keyStart]
			if i := bytes.IndexByte(gap, ','); i >= 0 && !bytes.ContainsAny(gap, "\r\n") {
				l.comma = string(gap[i+1:])
			}
		} else if strings.HasSuffix(l.colon, " ") {
			l.comma = " "
		}
	}
	return l
}

// format lays out a compact value for a child line of l.
func (t *tree) format(compact []byte, l layout, indent string) []byte {
	if !l.multi || len(compact) < 3 || (compact[0] != '{' && compact[0] != '[') {
		return compact
	}
	var b bytes.Buffer
	_ = json.Indent(&b, compact, indent, l.unit)
	if e := t.eol(); e != "\n" {
		return bytes.ReplaceAll(b.Bytes(), []byte("\n"), []byte(e))
	}
	return b.Bytes()
}

// child renders a member (key != nil) or an element for container c.
func (t *tree) child(c *node, key []byte, compact []byte, l layout) []byte {
	var b []byte
	if key != nil {
		b = append(append(b, key...), l.colon...)
	}
	return append(b, t.format(compact, l, l.indent)...)
}

// insertLast places a new last child into c: after the last child with a
// comma, or inside an empty container.
func (t *tree) insertLast(c *node, key, compact []byte) (start, oldEnd int, repl []byte) {
	l := t.layoutOf(c)
	item := t.child(c, key, compact, l)
	e := t.eol()
	if n := len(c.kids); n > 0 {
		at := c.kids[n-1].end
		if l.multi {
			return at, at, append([]byte(","+e+l.indent), item...)
		}
		return at, at, append([]byte(","+l.comma), item...)
	}
	if l.multi {
		repl = append([]byte(e+l.indent), item...)
		repl = append(repl, e+t.lineIndent(c.start)...)
		return c.start + 1, c.end - 1, repl
	}
	return c.start + 1, c.end - 1, item
}

// removeKid deletes child i of c with its comma and, when the children
// stand on their own lines, the line it stood on.
func (t *tree) removeKid(c *node, i int) (start, end int) {
	kid := c.kids[i]
	n := len(c.kids)
	if i == n-1 && n > 1 {
		return c.kids[i-1].end, kid.end
	}
	next := c.end - 1
	if i < n-1 {
		next = c.kids[i+1].keyStart
	}
	ls, own1 := t.ownLine(kid.keyStart)
	ns, own2 := t.ownLine(next)
	if own1 && own2 {
		return ls, ns
	}
	return kid.keyStart, next
}

// nest wraps a compact value in the objects named by toks.
func nest(toks []string, compact []byte) []byte {
	var b []byte
	for _, k := range toks {
		b = append(append(append(b, '{'), keyJSON(k)...), ':')
	}
	b = append(b, compact...)
	for range toks {
		b = append(b, '}')
	}
	return b
}

// finish assembles an edit and checks the invariant against owned. leaf
// names the value written (elem: the last element of the array at leaf),
// so Edit.Wrote can hold its bytes; nil for a removal.
func finish(t *tree, start, oldEnd int, repl []byte, owned, created string, leaf []string, elem bool) (Edit, error) {
	return finishOwned(t, start, oldEnd, repl, []string{owned}, created, leaf, elem)
}

// finishOwned is finish with several owned pointers.
func finishOwned(t *tree, start, oldEnd int, repl []byte, owned []string, created string, leaf []string, elem bool) (Edit, error) {
	out := make([]byte, 0, len(t.doc)-(oldEnd-start)+len(repl))
	out = append(append(append(out, t.doc[:start]...), repl...), t.doc[oldEnd:]...)
	e := Edit{Out: out, Start: start, OldEnd: oldEnd, NewEnd: start + len(repl), Created: created}
	if bytes.Equal(out, t.doc) {
		return Edit{Out: t.doc, Start: start, OldEnd: start, NewEnd: start}, ErrUnchanged
	}
	after, err := parse(out)
	if err != nil {
		return Edit{}, fmt.Errorf("%w: result does not parse (%v)", ErrInvariant, err)
	}
	if err := checkTrees(t, after, owned, &e); err != nil {
		return Edit{}, err
	}
	if leaf != nil {
		if n := after.at(leaf); n != nil {
			if elem && n.kind == '[' && len(n.kids) > 0 {
				n = n.kids[len(n.kids)-1]
			}
			e.Wrote = out[n.start:n.end]
		}
	}
	return e, nil
}

// at returns the value at toks (through objects only), or nil.
func (t *tree) at(toks []string) *node {
	n := t.root
	for _, tok := range toks {
		if n == nil || n.kind != '{' {
			return nil
		}
		j := n.find(tok)
		if j < 0 {
			return nil
		}
		n = n.kids[j]
	}
	return n
}

// put sets toks to compact below the root, creating missing objects, or
// replaces the root of an empty document.
func put(t *tree, toks []string, compact []byte, owned string, elem bool) (Edit, error) {
	if t.root == nil {
		l := layout{multi: true, unit: "  "}
		e := t.eol()
		v := t.format(nest(toks, compact), l, "")
		return finish(t, t.bom, len(t.doc), append(v, e...), owned, pointerOf(toks[:1]), toks, elem)
	}
	c := t.root
	for i, tok := range toks {
		j := c.find(tok)
		if j < 0 {
			s, o, r := t.insertLast(c, keyJSON(tok), nest(toks[i+1:], compact))
			return finish(t, s, o, r, owned, pointerOf(toks[:i+1]), toks, elem)
		}
		kid := c.kids[j]
		if i == len(toks)-1 {
			if t.hash(kid) == rawHash(compact) {
				return Edit{Out: t.doc, Start: kid.start, OldEnd: kid.start, NewEnd: kid.start}, ErrUnchanged
			}
			l := t.layoutOf(c)
			v := t.format(compact, l, t.lineIndent(kid.keyStart))
			return finish(t, kid.start, kid.end, v, owned, "", toks, false)
		}
		if kid.kind != '{' {
			return Edit{}, fmt.Errorf("%w: %s is not an object", ErrType, pointerOf(toks[:i+1]))
		}
		c = kid
	}
	return Edit{}, ErrPointer // unreachable: toks is never empty
}

// SetEdit replaces the value of the member at ptr, or inserts the member
// last in its object, creating missing objects on the way; the inserted
// text takes its indentation from the sibling members (else two spaces)
// and the document's line ending. An empty document becomes
// "{\n  …\n}\n". A value equal to the present one (by ValueHash) returns
// the input and ErrUnchanged.
func SetEdit(doc []byte, ptr string, value []byte) (Edit, error) {
	toks, err := editPointer(ptr)
	if err != nil {
		return Edit{}, err
	}
	compact, err := compactValue(value)
	if err != nil {
		return Edit{}, err
	}
	t, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	return put(t, toks, compact, ptr, false)
}

// Set is SetEdit returning the new document.
func Set(doc []byte, ptr string, value []byte) ([]byte, error) { return out(SetEdit(doc, ptr, value)) }

func out(e Edit, err error) ([]byte, error) {
	if err != nil && !errors.Is(err, ErrUnchanged) {
		return nil, err
	}
	return e.Out, err
}

// locate walks toks through objects and returns the parent object of the
// last token and the member's index (-1 when missing).
func locate(t *tree, toks []string) (*node, int) {
	c := t.root
	for i, tok := range toks {
		if c == nil || c.kind != '{' {
			return nil, -1
		}
		j := c.find(tok)
		if j < 0 || i == len(toks)-1 {
			if i < len(toks)-1 {
				return nil, -1
			}
			return c, j
		}
		c = c.kids[j]
	}
	return nil, -1
}

// DeleteEdit removes the member at ptr with its comma and the line it
// stood on; a missing member is ErrNotFound.
func DeleteEdit(doc []byte, ptr string) (Edit, error) {
	toks, err := editPointer(ptr)
	if err != nil {
		return Edit{}, err
	}
	t, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	c, i := locate(t, toks)
	if i < 0 {
		return Edit{}, ErrNotFound
	}
	s, e := t.removeKid(c, i)
	return finish(t, s, e, nil, ptr, "", nil, false)
}

// Delete is DeleteEdit returning the new document.
func Delete(doc []byte, ptr string) ([]byte, error) { return out(DeleteEdit(doc, ptr)) }

// PruneEmptyEdit removes what an insert created around a leaf that is now
// gone: created is the insert's Edit.Created, leaf the pointer it wrote
// (below or equal to created). It deletes the outermost member on the
// chain from created to leaf that holds nothing but that chain, ending in
// an absent leaf or an empty object or array; a member that holds anything
// else (a sibling the user added, even an empty one) is kept, and so is
// everything above it. Nothing to prune returns the input and
// ErrUnchanged.
func PruneEmptyEdit(doc []byte, created, leaf string) (Edit, error) {
	ctoks, err := editPointer(created)
	if err != nil {
		return Edit{}, err
	}
	ltoks, err := editPointer(leaf)
	if err != nil {
		return Edit{}, err
	}
	if len(ltoks) < len(ctoks) || pointerOf(ltoks[:len(ctoks)]) != pointerOf(ctoks) {
		return Edit{}, fmt.Errorf("%w: %s is not below %s", ErrPointer, leaf, created)
	}
	t, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	parent, i := locate(t, ctoks)
	if i < 0 {
		return Edit{Out: doc}, ErrUnchanged
	}
	// chain[k] is the node at ltoks[:len(ctoks)+k]; the last one present.
	chain := []*node{parent.kids[i]}
	parents := []*node{parent}
	idx := []int{i}
	for d := len(ctoks); d < len(ltoks); d++ {
		n := chain[len(chain)-1]
		if n.kind != '{' {
			break
		}
		j := n.find(ltoks[d])
		if j < 0 {
			break
		}
		chain, parents, idx = append(chain, n.kids[j]), append(parents, n), append(idx, j)
	}
	// Bottom up: the deepest node must be empty; each node above must hold
	// only the next one.
	top := -1
	for k := len(chain) - 1; k >= 0; k-- {
		n := chain[k]
		var ok bool
		if k == len(chain)-1 {
			ok = n.kind != 'v' && len(n.kids) == 0
		} else {
			ok = len(n.kids) == 1 && n.kids[0] == chain[k+1]
		}
		if !ok {
			break
		}
		top = k
	}
	if top < 0 {
		return Edit{Out: doc}, ErrUnchanged
	}
	s, e := t.removeKid(parents[top], idx[top])
	return finish(t, s, e, nil, pointerOf(ltoks[:len(ctoks)+top]), "", nil, false)
}

// PruneEmpty is PruneEmptyEdit returning the new document.
func PruneEmpty(doc []byte, created, leaf string) ([]byte, error) {
	return out(PruneEmptyEdit(doc, created, leaf))
}

// array returns the array at ptr: nil without error when it (or an object
// on the way) is missing, ErrType when something else is there.
func array(t *tree, toks []string) (*node, error) {
	n := t.root
	for _, tok := range toks {
		if n == nil {
			return nil, nil
		}
		if n.kind != '{' {
			return nil, ErrType
		}
		j := n.find(tok)
		if j < 0 {
			return nil, nil
		}
		n = n.kids[j]
	}
	if n.kind != '[' {
		return nil, ErrType
	}
	return n, nil
}

// AppendElemEdit appends value as the last element of the array at ptr,
// creating the array (and missing objects above it) when absent.
func AppendElemEdit(doc []byte, ptr string, value []byte) (Edit, error) {
	toks, err := editPointer(ptr)
	if err != nil {
		return Edit{}, err
	}
	compact, err := compactValue(value)
	if err != nil {
		return Edit{}, err
	}
	t, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	owned := ElemPointer(ptr, rawHash(compact))
	a, err := array(t, toks)
	if err != nil {
		return Edit{}, fmt.Errorf("%w: %s is not an array", err, ptr)
	}
	if a == nil {
		return put(t, toks, append(append([]byte{'['}, compact...), ']'), owned, true)
	}
	s, o, r := t.insertLast(a, nil, compact)
	return finish(t, s, o, r, owned, "", toks, true)
}

// AppendElem is AppendElemEdit returning the new document.
func AppendElem(doc []byte, ptr string, value []byte) ([]byte, error) {
	return out(AppendElemEdit(doc, ptr, value))
}

func findElem(t *tree, toks []string, valueHash string, wrote []byte) (*node, int, error) {
	a, err := array(t, toks)
	if err != nil || a == nil || valueHash == "" {
		return a, -1, err
	}
	last := -1
	if wrote != nil {
		for i := len(a.kids) - 1; i >= 0; i-- {
			k := a.kids[i]
			if bytes.Equal(t.doc[k.start:k.end], wrote) && t.hash(k) == valueHash {
				return a, i, nil
			}
		}
	}
	for i := len(a.kids) - 1; i >= 0 && last < 0; i-- {
		if t.hash(a.kids[i]) == valueHash {
			last = i
		}
	}
	return a, last, nil
}

// FindElem returns the index of the element of the array at ptr whose
// ValueHash is valueHash; elements are found by value, never by a recorded
// index, because the user and the tool insert elements around ours. Of
// several equal elements the last is returned (cairn appends).
func FindElem(doc []byte, ptr, valueHash string) (int, bool, error) {
	return FindElemWritten(doc, ptr, valueHash, nil)
}

// FindElemWritten is FindElem preferring, among elements with the hash,
// the last whose bytes equal wrote (Edit.Wrote of the append), so a copy
// the user added with other formatting is not taken for ours.
func FindElemWritten(doc []byte, ptr, valueHash string, wrote []byte) (int, bool, error) {
	toks, err := editPointer(ptr)
	if err != nil {
		return -1, false, err
	}
	t, err := parse(doc)
	if err != nil {
		return -1, false, err
	}
	_, i, err := findElem(t, toks, valueHash, wrote)
	return i, i >= 0, err
}

// DeleteElemEdit removes the element FindElem finds, with its comma and
// the line it stood on; none is ErrNotFound. An array left empty stays.
func DeleteElemEdit(doc []byte, ptr, valueHash string) (Edit, error) {
	return DeleteElemWrittenEdit(doc, ptr, valueHash, nil)
}

// DeleteElemWrittenEdit removes the element FindElemWritten finds.
func DeleteElemWrittenEdit(doc []byte, ptr, valueHash string, wrote []byte) (Edit, error) {
	toks, err := editPointer(ptr)
	if err != nil {
		return Edit{}, err
	}
	t, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	a, i, err := findElem(t, toks, valueHash, wrote)
	if err != nil {
		return Edit{}, err
	}
	if i < 0 {
		return Edit{}, ErrNotFound
	}
	s, e := t.removeKid(a, i)
	return finish(t, s, e, nil, ElemPointer(ptr, valueHash), "", nil, false)
}

// ReplaceElemEdit replaces in place the element of the array at ptr that
// FindElemWritten(ptr, valueHash, wrote) finds with value: its position,
// the white space around it and every other element stay as they are
// (an overwrite of a hand-edited element never appends a second copy).
// None is ErrNotFound; a value equal to the element is ErrUnchanged.
// Edit.Wrote holds the bytes written. The invariant owns the old and the
// new element.
func ReplaceElemEdit(doc []byte, ptr, valueHash string, wrote, value []byte) (Edit, error) {
	toks, err := editPointer(ptr)
	if err != nil {
		return Edit{}, err
	}
	compact, err := compactValue(value)
	if err != nil {
		return Edit{}, err
	}
	t, err := parse(doc)
	if err != nil {
		return Edit{}, err
	}
	a, i, err := findElem(t, toks, valueHash, wrote)
	if err != nil {
		return Edit{}, err
	}
	if i < 0 {
		return Edit{}, ErrNotFound
	}
	k := a.kids[i]
	nh := rawHash(compact)
	if t.hash(k) == nh {
		return Edit{Out: t.doc, Start: k.start, OldEnd: k.start, NewEnd: k.start}, ErrUnchanged
	}
	v := t.format(compact, t.layoutOf(a), t.lineIndent(k.start))
	e, err := finishOwned(t, k.start, k.end, v, []string{ElemPointer(ptr, valueHash), ElemPointer(ptr, nh)}, "", nil, false)
	if err != nil {
		return Edit{}, err
	}
	e.Wrote = e.Out[e.Start:e.NewEnd]
	return e, nil
}

// DeleteElem is DeleteElemEdit returning the new document.
func DeleteElem(doc []byte, ptr, valueHash string) ([]byte, error) {
	return out(DeleteElemEdit(doc, ptr, valueHash))
}

// DeleteElemWritten is DeleteElemWrittenEdit returning the new document.
func DeleteElemWritten(doc []byte, ptr, valueHash string, wrote []byte) ([]byte, error) {
	return out(DeleteElemWrittenEdit(doc, ptr, valueHash, wrote))
}
