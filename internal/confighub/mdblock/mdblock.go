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

// Canonical is the inner text as Put stores it, line endings aside: no BOM,
// LF line breaks, and a final line break unless empty.
func Canonical(inner []byte) []byte {
	c := crlfToLF(bytes.TrimPrefix(inner, bom))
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
		if f := fenceOf(string(line)); f != "" {
			switch {
			case fence == "":
				fence = f
			case strings.HasPrefix(f, fence) && strings.TrimLeft(trim, f[:1]) == "":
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

// fenceOf returns the fence run (``` or ~~~, three or more) a line opens or
// closes with, indented at most three spaces, or "".
func fenceOf(line string) string {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || len(t) < 3 {
		return ""
	}
	c := t[0]
	if c != '`' && c != '~' {
		return ""
	}
	n := 0
	for n < len(t) && t[n] == c {
		n++
	}
	if n < 3 {
		return ""
	}
	return t[:n]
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

// Put replaces the block's inner text with inner, or appends a new block
// after Separator(doc). Marker and inner lines use the document's line
// ending; a replaced block whose end marker had no line break keeps it
// that way. Bytes outside the block are never changed. A malformed doc, or
// an inner text that would not read back as this one block (a marker line,
// an unclosed fence, NUL, invalid UTF-8), is refused with nothing changed;
// an edit that changes nothing returns doc and ErrUnchanged.
func Put(doc, inner []byte) ([]byte, error) {
	cur, err := Find(doc)
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(inner, 0) >= 0 || !utf8.Valid(inner) {
		return nil, errors.New("block text is not UTF-8 text")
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
		return nil, errors.New("block text would break the block (a marker line or an unclosed code fence)")
	}

	var out []byte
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
		start += len(sep)
		out = make([]byte, 0, len(doc)+len(sep)+blk.Len())
		out = append(append(append(out, doc...), sep...), blk.Bytes()...)
	}
	// The result must read back as exactly this block at this place.
	got, err := Find(out)
	switch {
	case err != nil:
		return nil, &MalformedError{Line: bytes.Count(doc, []byte("\n")) + 1,
			Reason: "a block written here would not read back (an unclosed code fence?)"}
	case !got.Found || got.Start != start || !bytes.Equal(Normalize(got.Inner), want):
		return nil, errors.New("block text would break the block")
	}
	if bytes.Equal(out, doc) {
		return doc, ErrUnchanged
	}
	return out, nil
}

// Remove deletes the block. When nothing follows it, the line break Put
// would have added before it goes too: Remove(Put(doc)) is doc when doc is
// empty or ends in exactly one line break. Otherwise the original cannot be
// told from the result (Put adds two breaks after a last line without one,
// none after a blank line) and Remove keeps one break; Put on the result
// gives the same file again. Without a block it returns doc and
// ErrUnchanged.
func Remove(doc []byte) ([]byte, error) {
	cur, err := Find(doc)
	if err != nil {
		return nil, err
	}
	if !cur.Found {
		return doc, ErrUnchanged
	}
	head := doc[:cur.Start]
	if cur.End == len(doc) {
		// head minus its last line break is the original when Put would
		// have added exactly that break (it ended in one line break).
		if n, last := trailingBreaks(bytes.TrimPrefix(head, bom)); n > 0 {
			if prev := head[:len(head)-last]; bytes.Equal(Separator(prev), head[len(prev):]) {
				head = prev
			}
		}
	}
	out := make([]byte, 0, len(head)+len(doc)-cur.End)
	return append(append(out, head...), doc[cur.End:]...), nil
}
