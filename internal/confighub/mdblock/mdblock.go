// Package mdblock edits cairn's managed block in a Markdown file
// surgically: only the bytes from the begin-marker line through the
// end-marker line are cairn's, every other byte (BOM, line endings, a lone
// \r, text that merely looks like a marker) is kept as it was (spec 8.1,
// 8.2). The plan reads blocks with the same Find, so a preview and a write
// never disagree about where the block is.
package mdblock

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Markers of the managed block (spec 8.1).
const (
	BeginMarker = "<!-- cairn:begin hub -->"
	EndMarker   = "<!-- cairn:end hub -->"
)

var (
	// ErrMalformed matches every MalformedError: the file's markers cannot
	// be trusted (duplicated, unbalanced, fenced) or it is not text.
	ErrMalformed = errors.New("malformed cairn block")
	// ErrUnchanged is returned with the input when an edit changes nothing.
	ErrUnchanged = errors.New("unchanged")
)

// MalformedError names the 1-based line where the document stopped being
// editable.
type MalformedError struct {
	Line   int
	Reason string
}

func (e *MalformedError) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Reason) }

// Is makes errors.Is(err, ErrMalformed) true.
func (e *MalformedError) Is(target error) bool { return target == ErrMalformed }

// Block is the managed block of a document: [Start, End) spans the start
// of the begin-marker line through the end of the end-marker line (its line
// break included when it has one); Inner is the raw bytes between the two
// marker lines.
type Block struct {
	Found      bool
	Start, End int
	Inner      []byte
}

var bom = []byte("\xef\xbb\xbf")

// Normalize removes a leading UTF-8 BOM and turns CRLF into LF; a lone \r
// stays.
func Normalize(b []byte) []byte {
	b = bytes.TrimPrefix(b, bom)
	if !bytes.Contains(b, []byte("\r\n")) {
		return b
	}
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}

// Canonical is the inner text as Put stores it, line endings aside: no
// leading BOM (however many), LF line breaks, and a final line break
// unless empty.
func Canonical(inner []byte) []byte {
	for bytes.HasPrefix(inner, bom) {
		inner = inner[len(bom):] // a BOM inside a file means nothing
	}
	c := crlfToLF(inner)
	if len(c) > 0 && c[len(c)-1] != '\n' {
		c = crlfToLF(append(c, '\n'))
	}
	return c
}

// crlfToLF replaces CRLF until none is left ("\r\r\n" → "\n"), so the
// result is a fixed point of Normalize.
func crlfToLF(b []byte) []byte {
	out := append([]byte(nil), b...)
	for bytes.Contains(out, []byte("\r\n")) {
		out = bytes.ReplaceAll(out, []byte("\r\n"), []byte("\n"))
	}
	return out
}

// Find locates the block. Two begin markers, an end without begin, a begin
// without end, a marker inside a fenced code block (``` or ~~~), a NUL byte
// or invalid UTF-8 are a *MalformedError. A marker is a whole line (up to
// three spaces of indentation, surrounding white space ignored); a marker
// inside other text or indented four spaces or a tab is text.
func Find(doc []byte) (Block, error) {
	if i := bytes.IndexByte(doc, 0); i >= 0 {
		return Block{}, malformed(doc, i, "not UTF-8 text (NUL byte)")
	}
	if !utf8.Valid(doc) {
		return Block{}, malformed(doc, firstInvalid(doc), "not UTF-8 text")
	}
	var b Block
	open, openLine, innerStart := -1, 0, 0
	fence := ""
	off := 0
	if bytes.HasPrefix(doc, bom) {
		off = len(bom)
	}
	for n := 1; off < len(doc); n++ {
		line, next := doc[off:], len(doc)
		if nl := bytes.IndexByte(doc[off:], '\n'); nl >= 0 {
			line, next = doc[off:off+nl], off+nl+1
		}
		trim := strings.TrimSpace(string(line))
		if f, info := fenceOf(string(line)); f != "" {
			switch {
			case fence == "":
				fence = f
			case f[0] == fence[0] && len(f) >= len(fence) && info == "":
				fence = ""
			}
		}
		if lead := len(line) - len(bytes.TrimLeft(line, " ")); lead > 3 || bytes.HasPrefix(bytes.TrimLeft(line, " "), []byte("\t")) {
			trim = "" // indented code: never a marker
		}
		switch trim {
		case BeginMarker:
			switch {
			case fence != "":
				return Block{}, &MalformedError{n, "cairn marker inside a code fence"}
			case open >= 0 || b.Found:
				return Block{}, &MalformedError{n, "two cairn begin markers"}
			}
			open, openLine, innerStart = off, n, next
		case EndMarker:
			switch {
			case fence != "":
				return Block{}, &MalformedError{n, "cairn marker inside a code fence"}
			case open < 0:
				return Block{}, &MalformedError{n, "cairn end marker without begin"}
			}
			b = Block{Found: true, Start: open, End: next, Inner: doc[innerStart:off]}
			open = -1
		}
		off = next
	}
	if open >= 0 {
		return Block{}, &MalformedError{openLine, "cairn begin marker without end"}
	}
	return b, nil
}

func malformed(doc []byte, at int, reason string) error {
	return &MalformedError{Line: bytes.Count(doc[:at], []byte("\n")) + 1, Reason: reason}
}

func firstInvalid(b []byte) int {
	for i := 0; i < len(b); {
		r, w := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && w <= 1 {
			return i
		}
		i += w
	}
	return len(b)
}

// fenceOf returns the fence run (``` or ~~~, three or more) a line opens
// or closes with and the text after it, or "". Container prefixes (list
// markers, block quotes) and any indentation are skipped, so a fence inside
// a list item or quote counts: reading too many lines as fenced can only
// refuse a marker, never accept a fenced one. A backtick run followed by
// text holding a backtick ("```js```") is inline code, not a fence.
func fenceOf(line string) (run, info string) {
	t := stripContainers(line)
	if len(t) < 3 || (t[0] != '`' && t[0] != '~') {
		return "", ""
	}
	c := t[0]
	n := 0
	for n < len(t) && t[n] == c {
		n++
	}
	if n < 3 {
		return "", ""
	}
	info = strings.TrimSpace(t[n:])
	if c == '`' && strings.ContainsRune(info, '`') {
		return "", ""
	}
	return t[:n], info
}

// stripContainers removes leading white space, block-quote markers and
// list markers ("-", "*", "+", "1.", "1)" followed by white space).
func stripContainers(s string) string {
	for {
		s = strings.TrimLeft(s, " \t")
		switch {
		case strings.HasPrefix(s, ">"):
			s = s[1:]
			continue
		case len(s) >= 2 && strings.ContainsRune("-*+", rune(s[0])) && (s[1] == ' ' || s[1] == '\t'):
			s = s[2:]
			continue
		}
		d := 0
		for d < len(s) && d < 9 && s[d] >= '0' && s[d] <= '9' {
			d++
		}
		if d > 0 && d+1 < len(s) && (s[d] == '.' || s[d] == ')') && (s[d+1] == ' ' || s[d+1] == '\t') {
			s = s[d+2:]
			continue
		}
		return s
	}
}

// eol is the document's line ending: CRLF when its first line ends in
// CRLF, else LF. A document without any line break that ends in a lone \r
// counts as CRLF: an LF appended after that \r would make its first line
// end in CRLF, and the next edit would then disagree with this one.
func eol(doc []byte) string {
	body := bytes.TrimPrefix(doc, bom)
	i := bytes.IndexByte(body, '\n')
	if (i > 0 && body[i-1] == '\r') || (i < 0 && bytes.HasSuffix(body, []byte("\r"))) {
		return "\r\n"
	}
	return "\n"
}

// trailingBreaks counts the line breaks (LF or CRLF) ending b and returns
// the width of the last one.
func trailingBreaks(b []byte) (n, last int) {
	for i := len(b); i > 0 && b[i-1] == '\n'; n++ {
		w := 1
		if i > 1 && b[i-2] == '\r' {
			w = 2
		}
		if n == 0 {
			last = w
		}
		i -= w
	}
	return n, last
}

// Separator is what Put inserts before a block it appends, so the block
// follows exactly one blank line: nothing for an empty document (a BOM
// alone is empty) or one already ending in a blank line, one line break
// after a final line break, two without one.
func Separator(doc []byte) []byte {
	body := bytes.TrimPrefix(doc, bom)
	if len(body) == 0 {
		return nil
	}
	e := eol(doc)
	switch n, _ := trailingBreaks(body); n {
	case 0:
		return []byte(e + e)
	case 1:
		return []byte(e)
	}
	return nil
}

// Sep is what Put inserted around a block it appended: Lead before the
// begin marker, Trail after the end marker (Put never inserts a Trail
// today; Remove honours one). Both hold only \r and \n. The zero Sep means
// "nothing recorded": Remove then deletes the marker lines and what is
// between them, nothing else.
//
// Sep is part of the on-disk format (the inventory record of a block keeps
// it): String / MarshalText encode it as "v1:<lead>:<trail>" where each
// byte is written as "r" (\r) or "n" (\n), e.g. "v1:nn:" or "v1:rnrn:";
// the zero Sep is "v1::". ParseSep reads that form back; a later encoding
// gets a new version prefix and ParseSep keeps reading v1.
type Sep struct{ Lead, Trail string }

// sepVersion prefixes the encoding of Sep.
const sepVersion = "v1"

// maxSepBytes bounds each side of a decoded Sep.
const maxSepBytes = 8

func (s Sep) String() string { return sepVersion + ":" + encBreaks(s.Lead) + ":" + encBreaks(s.Trail) }

// MarshalText encodes s as String does.
func (s Sep) MarshalText() ([]byte, error) {
	if !breaksOnly(s.Lead) || !breaksOnly(s.Trail) {
		return nil, errors.New("mdblock: separator holds more than line breaks")
	}
	return []byte(s.String()), nil
}

// UnmarshalText decodes the String form.
func (s *Sep) UnmarshalText(b []byte) error {
	v, err := ParseSep(string(b))
	if err != nil {
		return err
	}
	*s = v
	return nil
}

// ParseSep decodes the String form of a Sep.
func ParseSep(text string) (Sep, error) {
	parts := strings.Split(text, ":")
	if len(parts) != 3 || parts[0] != sepVersion {
		return Sep{}, fmt.Errorf("mdblock: unknown separator encoding %q", text)
	}
	lead, err := decBreaks(parts[1])
	if err != nil {
		return Sep{}, err
	}
	trail, err := decBreaks(parts[2])
	if err != nil {
		return Sep{}, err
	}
	return Sep{Lead: lead, Trail: trail}, nil
}

func breaksOnly(s string) bool { return strings.Trim(s, "\r\n") == "" && len(s) <= maxSepBytes }

func encBreaks(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\r':
			b.WriteByte('r')
		case '\n':
			b.WriteByte('n')
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}

func decBreaks(s string) (string, error) {
	if len(s) > maxSepBytes {
		return "", fmt.Errorf("mdblock: separator %q too long", s)
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 'r':
			b.WriteByte('\r')
		case 'n':
			b.WriteByte('\n')
		default:
			return "", fmt.Errorf("mdblock: separator %q holds %q", s, s[i])
		}
	}
	return b.String(), nil
}

// Put replaces the block's inner text with inner, or appends a new block
// after Separator(doc). Marker and inner lines use the document's line
// ending; a replaced block whose end marker had no line break keeps it
// that way. Bytes outside the block are never changed. The returned Sep is
// exactly what Put inserted outside the block: Separator(doc) when it
// appended, the zero Sep when it replaced (the record of the earlier append
// stays valid: the bytes around the block did not change). The caller
// keeps it with the block's ownership record and hands it to Remove.
//
// A malformed doc, or an inner text that would not read back as this one
// block (a marker line, an unclosed fence, NUL, invalid UTF-8), is refused
// with nothing changed; an edit that changes nothing returns doc and
// ErrUnchanged.
func Put(doc, inner []byte) ([]byte, Sep, error) {
	cur, err := Find(doc)
	if err != nil {
		return nil, Sep{}, err
	}
	if bytes.IndexByte(inner, 0) >= 0 || !utf8.Valid(inner) {
		return nil, Sep{}, errors.New("block text is not UTF-8 text")
	}
	want := Canonical(inner)
	e := eol(doc)
	var blk bytes.Buffer
	blk.WriteString(BeginMarker + e)
	if e == "\n" {
		blk.Write(want)
	} else {
		blk.Write(bytes.ReplaceAll(want, []byte("\n"), []byte(e)))
	}
	blk.WriteString(EndMarker + e)
	if own, err := Find(blk.Bytes()); err != nil || own.Start != 0 || own.End != blk.Len() {
		return nil, Sep{}, errors.New("block text would break the block (a marker line or an unclosed code fence)")
	}

	var out []byte
	var added Sep
	start := len(doc)
	if cur.Found {
		start = cur.Start
		nb := blk.Bytes()
		if !bytes.HasSuffix(doc[cur.Start:cur.End], []byte("\n")) {
			nb = nb[:len(nb)-len(e)]
		}
		out = make([]byte, 0, len(doc)-(cur.End-cur.Start)+len(nb))
		out = append(append(append(out, doc[:cur.Start]...), nb...), doc[cur.End:]...)
	} else {
		sep := Separator(doc)
		added.Lead = string(sep)
		start += len(sep)
		out = make([]byte, 0, len(doc)+len(sep)+blk.Len())
		out = append(append(append(out, doc...), sep...), blk.Bytes()...)
	}
	// The result must read back as exactly this block at this place.
	got, err := Find(out)
	switch {
	case err != nil:
		return nil, Sep{}, &MalformedError{Line: bytes.Count(doc, []byte("\n")) + 1,
			Reason: "a block written here would not read back (an unclosed code fence?)"}
	case !got.Found || got.Start != start || !bytes.Equal(Normalize(got.Inner), want):
		return nil, Sep{}, errors.New("block text would break the block")
	}
	if bytes.Equal(out, doc) {
		return doc, Sep{}, ErrUnchanged
	}
	return out, added, nil
}

// PutBlock is Put for a rendered block: block must be exactly the begin
// marker line, the inner text and the end marker line (LF or CRLF), as the
// plan renders it; anything else is refused, so a rendered block and its
// inner text cannot be confused.
func PutBlock(doc, block []byte) ([]byte, Sep, error) {
	inner, err := InnerOf(block)
	if err != nil {
		return nil, Sep{}, err
	}
	return Put(doc, inner)
}

// InnerOf returns the text between the marker lines of a rendered block
// that holds nothing else.
func InnerOf(block []byte) ([]byte, error) {
	b, err := Find(block)
	if err != nil {
		return nil, err
	}
	n := Normalize(block)
	if !b.Found || !bytes.HasPrefix(n, []byte(BeginMarker+"\n")) || !bytes.HasSuffix(n, []byte(EndMarker+"\n")) ||
		b.Start != len(block)-len(bytes.TrimPrefix(block, bom)) || b.End != len(block) {
		return nil, errors.New("mdblock: not a rendered block (begin marker line, text, end marker line)")
	}
	return b.Inner, nil
}

// Remove deletes the block: the begin-marker line through the end-marker
// line. sep is what Put recorded when it appended the block: its Lead goes
// too when those exact bytes sit right before the block and nothing follows
// it, its Trail when those bytes sit right after the block and nothing
// precedes it (a BOM aside). No other byte is ever removed, so
// Remove(Put(doc)) is doc for every doc Put accepted; with the zero Sep
// (adopted blocks, no record) only the marked span goes. Without a block it
// returns doc and ErrUnchanged.
func Remove(doc []byte, sep Sep) ([]byte, error) {
	cur, err := Find(doc)
	if err != nil {
		return nil, err
	}
	if !cur.Found {
		return doc, ErrUnchanged
	}
	head, tail := doc[:cur.Start], doc[cur.End:]
	if len(tail) == 0 && sep.Lead != "" && bytes.HasSuffix(head, []byte(sep.Lead)) {
		head = head[:len(head)-len(sep.Lead)]
	}
	if len(bytes.TrimPrefix(head, bom)) == 0 && sep.Trail != "" && bytes.HasPrefix(tail, []byte(sep.Trail)) {
		tail = tail[len(sep.Trail):]
	}
	out := make([]byte, 0, len(head)+len(tail))
	return append(append(out, head...), tail...), nil
}
