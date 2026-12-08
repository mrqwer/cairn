package mdblock_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/confighub/mdblock"
)

const (
	begin = mdblock.BeginMarker
	end   = mdblock.EndMarker
)

func block(inner string) string { return begin + "\n" + inner + end + "\n" }

func TestBlockMarkersMalformedTable(t *testing.T) {
	cases := []struct {
		name, doc string
		line      int // 0: not malformed
		found     bool
	}{
		{name: "duplicated begin", doc: "x\n" + begin + "\n" + block("a\n"), line: 3},
		{name: "duplicated block", doc: block("a\n") + block("b\n"), line: 4},
		{name: "end only", doc: "x\n" + end + "\n", line: 2},
		{name: "begin only", doc: "x\n\n" + begin + "\nrest\n", line: 3},
		{name: "deleted end marker", doc: "mine\n\n" + begin + "\ncairn text\n", line: 3},
		{name: "begin in backtick fence", doc: "```\n" + begin + "\n```\n", line: 2},
		{name: "end in tilde fence", doc: begin + "\n~~~\n" + end + "\n~~~\n", line: 3},
		{name: "fence inside block left open", doc: begin + "\n```go\n" + end + "\n", line: 3},
		{name: "marker pasted mid-line is text", doc: "see " + begin + " here\nand " + end + "\n", found: false},
		{name: "marker in indented code is text", doc: "    " + begin + "\n    " + end + "\n", found: false},
		{name: "marker after closed fence counts", doc: "```\ncode\n```\n" + block("a\n"), found: true},
		{name: "longer fence closes only with as long", doc: "````\n```\n" + begin + "\n````\n", line: 3},
		{name: "valid with CRLF", doc: "a\r\n" + begin + "\r\nx\r\n" + end + "\r\n", found: true},
		{name: "valid with BOM and indented 3", doc: "\xef\xbb\xbf" + "   " + begin + "\nx\n" + end, found: true},
		{name: "no markers", doc: "plain\n", found: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := mdblock.Find([]byte(c.doc))
			if c.line > 0 {
				var me *mdblock.MalformedError
				if !errors.Is(err, mdblock.ErrMalformed) || !errors.As(err, &me) {
					t.Fatalf("err %v, want malformed", err)
				}
				if me.Line != c.line {
					t.Fatalf("line %d, want %d (%v)", me.Line, c.line, err)
				}
				// Nothing is written into a malformed file.
				if _, err := mdblock.Put([]byte(c.doc), []byte("new\n")); !errors.Is(err, mdblock.ErrMalformed) {
					t.Fatalf("Put on malformed: %v", err)
				}
				if _, err := mdblock.Remove([]byte(c.doc)); !errors.Is(err, mdblock.ErrMalformed) {
					t.Fatalf("Remove on malformed: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("err %v", err)
			}
			if b.Found != c.found {
				t.Fatalf("found %v, want %v", b.Found, c.found)
			}
		})
	}
}

func TestFindSpanAndInner(t *testing.T) {
	doc := "head\n\n" + block("one\ntwo\n") + "tail\n"
	b, err := mdblock.Find([]byte(doc))
	if err != nil || !b.Found {
		t.Fatal(b, err)
	}
	if got := doc[b.Start:b.End]; got != block("one\ntwo\n") {
		t.Fatalf("span %q", got)
	}
	if string(b.Inner) != "one\ntwo\n" {
		t.Fatalf("inner %q", b.Inner)
	}
}

func TestPutAppendsAfterOneBlankLine(t *testing.T) {
	cases := map[string]string{
		"":             block("x\n"),
		"mine\n":       "mine\n\n" + block("x\n"),
		"mine":         "mine\n\n" + block("x\n"),
		"mine\n\n":     "mine\n\n" + block("x\n"),
		"mine\n\n\n":   "mine\n\n\n" + block("x\n"),
		"\xef\xbb\xbf": "\xef\xbb\xbf" + block("x\n"),
	}
	for doc, want := range cases {
		got, err := mdblock.Put([]byte(doc), []byte("x"))
		if err != nil {
			t.Fatalf("%q: %v", doc, err)
		}
		if string(got) != want {
			t.Fatalf("%q: got %q, want %q", doc, got, want)
		}
	}
}

func TestPutReplacesKeepsOutside(t *testing.T) {
	head := "# Mine\n\nsee <!-- cairn:begin hub --> inline\n\n```\nfenced text\n```\n\n"
	tail := "\n## After\n    " + end + "\n"
	doc := head + block("old\n") + tail
	got, err := mdblock.Put([]byte(doc), []byte("new\nlines\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := head + block("new\nlines\n") + tail; string(got) != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if again, err := mdblock.Put(got, []byte("new\nlines\n")); !errors.Is(err, mdblock.ErrUnchanged) || !bytes.Equal(again, got) {
		t.Fatalf("second Put: %v", err)
	}
}

func TestPutEndMarkerLastLineWithoutNewline(t *testing.T) {
	doc := "mine\n\n" + strings.TrimSuffix(block("old\n"), "\n")
	got, err := mdblock.Put([]byte(doc), []byte("new\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "mine\n\n" + strings.TrimSuffix(block("new\n"), "\n"); string(got) != want {
		t.Fatalf("got %q", got)
	}
	if _, err := mdblock.Put([]byte(doc), []byte("old\n")); !errors.Is(err, mdblock.ErrUnchanged) {
		t.Fatalf("same content without final newline: %v", err)
	}
}

func TestPutKeepsCRLFAndBOM(t *testing.T) {
	doc := "\xef\xbb\xbfmine\r\nmore\r\n"
	got, err := mdblock.Put([]byte(doc), []byte("a\nb\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := "\xef\xbb\xbfmine\r\nmore\r\n\r\n" + begin + "\r\na\r\nb\r\n" + end + "\r\n"
	if string(got) != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	// Replacing inside a CRLF file keeps CRLF.
	got2, err := mdblock.Put(got, []byte("c\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want2 := "\xef\xbb\xbfmine\r\nmore\r\n\r\n" + begin + "\r\nc\r\n" + end + "\r\n"; string(got2) != want2 {
		t.Fatalf("got %q", got2)
	}
	// An LF file stays LF even when the inner text has CRLF.
	got3, err := mdblock.Put([]byte("mine\n"), []byte("a\r\nb\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got3, []byte("\r")) {
		t.Fatalf("CR in LF file: %q", got3)
	}
}

func TestLoneCRAndNULAndNonUTF8(t *testing.T) {
	doc := "a\rb\nc\r\n"
	got, err := mdblock.Put([]byte(doc), []byte("x\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(got, []byte(doc)) {
		t.Fatalf("outside changed: %q", got)
	}
	for _, bad := range []string{"ok\nnul\x00here\n", "ok\ncaf\xe9\n"} {
		_, err := mdblock.Find([]byte(bad))
		var me *mdblock.MalformedError
		if !errors.As(err, &me) || me.Line != 2 || !strings.Contains(err.Error(), "not UTF-8 text") {
			t.Fatalf("%q: %v", bad, err)
		}
		if _, err := mdblock.Put([]byte(bad), []byte("x\n")); !errors.Is(err, mdblock.ErrMalformed) {
			t.Fatalf("Put %q: %v", bad, err)
		}
	}
	if _, err := mdblock.Put([]byte("ok\n"), []byte("nul\x00")); err == nil {
		t.Fatal("NUL inner accepted")
	}
}

func TestPutRefusesInnerThatBreaksTheBlock(t *testing.T) {
	for _, inner := range []string{begin + "\n", end + "\n", "```\nunclosed\n"} {
		if _, err := mdblock.Put([]byte("mine\n"), []byte(inner)); err == nil {
			t.Fatalf("inner %q accepted", inner)
		}
	}
	// A file ending inside an unclosed fence would swallow the block.
	if _, err := mdblock.Put([]byte("```\ncode\n"), []byte("x\n")); !errors.Is(err, mdblock.ErrMalformed) {
		t.Fatalf("unclosed fence: %v", err)
	}
}

func TestRemoveRestoresOriginal(t *testing.T) {
	for _, doc := range []string{"", "mine\n", "\xef\xbb\xbfmine\r\nmore\r\n", "a\n\n\nb\n\n\n", "\n", "a\rb\n", "x\r\n"} {
		put, err := mdblock.Put([]byte(doc), []byte("cairn\n"))
		if err != nil {
			t.Fatalf("%q: %v", doc, err)
		}
		got, err := mdblock.Remove(put)
		if err != nil {
			t.Fatalf("%q: %v", doc, err)
		}
		if string(got) != doc {
			t.Fatalf("%q: Remove(Put) = %q", doc, got)
		}
	}
	// The two inherently ambiguous originals settle on one line break.
	for doc, want := range map[string]string{"mine": "mine\n", "mine\n\n": "mine\n"} {
		put, _ := mdblock.Put([]byte(doc), []byte("cairn\n"))
		got, err := mdblock.Remove(put)
		if err != nil || string(got) != want {
			t.Fatalf("%q: %q %v", doc, got, err)
		}
	}
	// A block in the middle is removed alone; nothing to remove is unchanged.
	mid := "a\n\n" + block("x\n") + "b\n"
	if got, err := mdblock.Remove([]byte(mid)); err != nil || string(got) != "a\n\nb\n" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := mdblock.Remove([]byte("a\n")); !errors.Is(err, mdblock.ErrUnchanged) {
		t.Fatalf("no block: %v", err)
	}
}

func TestSeparatorMatchesPut(t *testing.T) {
	for _, doc := range []string{"", "a", "a\n", "a\n\n", "a\r\n"} {
		put, err := mdblock.Put([]byte(doc), nil)
		if err != nil {
			t.Fatal(err)
		}
		want := doc + string(mdblock.Separator([]byte(doc)))
		if !strings.HasPrefix(string(put), want) || !strings.HasPrefix(string(put[len(want):]), begin) {
			t.Fatalf("%q: put %q, separator %q", doc, put, mdblock.Separator([]byte(doc)))
		}
	}
}

// FuzzBlockEditPreservesOutside checks the surgical invariant: for any
// document Find accepts and any inner text Put accepts, the bytes before
// the block and after it are the original's, the block reads back as the
// inner text, a second Put is ErrUnchanged, and Remove restores the
// original when cairn appended the block.
func FuzzBlockEditPreservesOutside(f *testing.F) {
	for _, s := range [][2]string{
		{"", "x\n"},
		{"mine\n", "a\nb\n"},
		{"mine", "a"},
		{"\xef\xbb\xbfmine\r\nmore\r\n", "a\r\nb\n"},
		{"head\n\n" + block("old\n") + "tail\n", "new\n"},
		{"h\r\n" + begin + "\r\nold\r\n" + end, "n\n"},
		{"a\rb\n```\n" + begin + "\n```\n~~~\n~~~\n", "x\r"},
		{"see " + begin + " inline\n    " + end + "\n", ""},
		{"```\ncode\n", "x"},
		{"x\n", "```\n"},
		{"x\n\n\n", "\xef\xbb\xbfy\r\r\n"},
		{"\n", "z\n"},
	} {
		f.Add([]byte(s[0]), []byte(s[1]))
	}
	f.Fuzz(func(t *testing.T, doc, inner []byte) {
		before, err := mdblock.Find(doc)
		// The plan reads blocks from Normalize(doc), the editor from doc:
		// both must see the same block (or the same malformed line).
		normB, normErr := mdblock.Find(mdblock.Normalize(doc))
		if (err == nil) != (normErr == nil) || normB.Found != before.Found ||
			(err != nil && err.Error() != normErr.Error()) {
			t.Fatalf("raw and normalized disagree: %v / %v", err, normErr)
		}
		if err != nil {
			if !errors.Is(err, mdblock.ErrMalformed) {
				t.Fatalf("Find error not malformed: %v", err)
			}
			if _, perr := mdblock.Put(doc, inner); perr == nil {
				t.Fatal("Put wrote into a malformed document")
			}
			return
		}
		out, err := mdblock.Put(doc, inner)
		if errors.Is(err, mdblock.ErrUnchanged) {
			if !bytes.Equal(out, doc) {
				t.Fatal("ErrUnchanged with different bytes")
			}
		} else if err != nil {
			return // refused: nothing written
		}
		after, err := mdblock.Find(out)
		if err != nil || !after.Found {
			t.Fatalf("Put result does not parse back: %v", err)
		}
		if !bytes.Equal(mdblock.Normalize(after.Inner), mdblock.Canonical(inner)) {
			t.Fatalf("inner %q, want %q", after.Inner, mdblock.Canonical(inner))
		}
		if before.Found {
			if after.Start != before.Start || !bytes.Equal(out[:after.Start], doc[:before.Start]) {
				t.Fatal("bytes before the block changed")
			}
			if !bytes.Equal(out[after.End:], doc[before.End:]) {
				t.Fatal("bytes after the block changed")
			}
		} else {
			if !bytes.Equal(out[:len(doc)], doc) || after.End != len(out) {
				t.Fatal("append changed existing bytes or left bytes after the block")
			}
			if sep := out[len(doc):after.Start]; !bytes.Equal(sep, mdblock.Separator(doc)) {
				t.Fatalf("separator %q", sep)
			}
		}
		again, err := mdblock.Put(out, inner)
		if !errors.Is(err, mdblock.ErrUnchanged) || !bytes.Equal(again, out) {
			t.Fatalf("second Put not unchanged: %v", err)
		}
		if before.Found {
			return
		}
		removed, err := mdblock.Remove(out)
		if err != nil {
			t.Fatalf("Remove: %v", err)
		}
		if exactAfterRemove(doc) && !bytes.Equal(removed, doc) {
			t.Fatalf("Remove(Put(%q)) = %q", doc, removed)
		}
		if trimmed := bytes.TrimRight(doc, "\r\n"); !bytes.HasPrefix(removed, trimmed) ||
			len(bytes.TrimRight(removed[len(trimmed):], "\r\n")) != 0 {
			t.Fatalf("Remove(Put(%q)) = %q changed more than the final line breaks", doc, removed)
		}
		// Put after Remove reproduces the same file (stable round trip).
		if re, err := mdblock.Put(removed, inner); err != nil || !bytes.Equal(re, out) {
			t.Fatalf("Put(Remove(Put)) differs: %v", err)
		}
	})
}

// exactAfterRemove reports whether Remove(Put(doc)) must be doc itself:
// doc is empty or ends in exactly one line break. Otherwise Put's "exactly
// one blank line" makes the original undecidable from the result.
func exactAfterRemove(doc []byte) bool {
	body := bytes.TrimPrefix(doc, []byte("\xef\xbb\xbf"))
	n, _ := breaks(body)
	return len(body) == 0 || n == 1
}

// breaks counts the line breaks ending b and the size of the last one.
func breaks(b []byte) (n, last int) {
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
