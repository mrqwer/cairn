package mdblock_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
)

const (
	begin = mdblock.BeginMarker
	end   = mdblock.EndMarker
)

func block(inner string) string { return begin + "\n" + inner + end + "\n" }

// put is mdblock.Put without the recorded separator.
func put(doc, inner []byte) ([]byte, error) {
	out, _, err := mdblock.Put(doc, inner)
	return out, err
}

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
				if _, err := put([]byte(c.doc), []byte("new\n")); !errors.Is(err, mdblock.ErrMalformed) {
					t.Fatalf("Put on malformed: %v", err)
				}
				if _, err := mdblock.Remove([]byte(c.doc), mdblock.Sep{}); !errors.Is(err, mdblock.ErrMalformed) {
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
		got, err := put([]byte(doc), []byte("x"))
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
	got, err := put([]byte(doc), []byte("new\nlines\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := head + block("new\nlines\n") + tail; string(got) != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if again, err := put(got, []byte("new\nlines\n")); !errors.Is(err, mdblock.ErrUnchanged) || !bytes.Equal(again, got) {
		t.Fatalf("second Put: %v", err)
	}
}

func TestPutEndMarkerLastLineWithoutNewline(t *testing.T) {
	doc := "mine\n\n" + strings.TrimSuffix(block("old\n"), "\n")
	got, err := put([]byte(doc), []byte("new\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "mine\n\n" + strings.TrimSuffix(block("new\n"), "\n"); string(got) != want {
		t.Fatalf("got %q", got)
	}
	if _, err := put([]byte(doc), []byte("old\n")); !errors.Is(err, mdblock.ErrUnchanged) {
		t.Fatalf("same content without final newline: %v", err)
	}
}

func TestPutKeepsCRLFAndBOM(t *testing.T) {
	doc := "\xef\xbb\xbfmine\r\nmore\r\n"
	got, err := put([]byte(doc), []byte("a\nb\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := "\xef\xbb\xbfmine\r\nmore\r\n\r\n" + begin + "\r\na\r\nb\r\n" + end + "\r\n"
	if string(got) != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	// Replacing inside a CRLF file keeps CRLF.
	got2, err := put(got, []byte("c\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want2 := "\xef\xbb\xbfmine\r\nmore\r\n\r\n" + begin + "\r\nc\r\n" + end + "\r\n"; string(got2) != want2 {
		t.Fatalf("got %q", got2)
	}
	// An LF file stays LF even when the inner text has CRLF.
	got3, err := put([]byte("mine\n"), []byte("a\r\nb\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got3, []byte("\r")) {
		t.Fatalf("CR in LF file: %q", got3)
	}
}

func TestLoneCRAndNULAndNonUTF8(t *testing.T) {
	doc := "a\rb\nc\r\n"
	got, err := put([]byte(doc), []byte("x\n"))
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
		if _, err := put([]byte(bad), []byte("x\n")); !errors.Is(err, mdblock.ErrMalformed) {
			t.Fatalf("Put %q: %v", bad, err)
		}
	}
	if _, err := put([]byte("ok\n"), []byte("nul\x00")); err == nil {
		t.Fatal("NUL inner accepted")
	}
}

func TestPutRefusesInnerThatBreaksTheBlock(t *testing.T) {
	for _, inner := range []string{begin + "\n", end + "\n", "```\nunclosed\n"} {
		if _, err := put([]byte("mine\n"), []byte(inner)); err == nil {
			t.Fatalf("inner %q accepted", inner)
		}
	}
	// A file ending inside an unclosed fence would swallow the block.
	if _, err := put([]byte("```\ncode\n"), []byte("x\n")); !errors.Is(err, mdblock.ErrMalformed) {
		t.Fatalf("unclosed fence: %v", err)
	}
}

func TestRemoveRestoresOriginal(t *testing.T) {
	for _, doc := range []string{
		"", "\xef\xbb\xbf", "mine", "mine\n", "mine\n\n", "mine\n\n\n", "mine\r", "\r", "\n", "\n\r",
		"\xef\xbb\xbfmine\r\nmore\r\n", "a\r\nb", "a\r\nb\r\n\r\n", "a\rb\n", "a\nb\r\nc",
	} {
		out, sep, err := mdblock.Put([]byte(doc), []byte("cairn\n"))
		if err != nil {
			t.Fatalf("%q: %v", doc, err)
		}
		got, err := mdblock.Remove(out, sep)
		if err != nil {
			t.Fatalf("%q: %v", doc, err)
		}
		if string(got) != doc {
			t.Fatalf("%q: Remove(Put) = %q (sep %s)", doc, got, sep)
		}
		// The recorded separator survives its text encoding.
		text, err := sep.MarshalText()
		if err != nil {
			t.Fatal(err)
		}
		var back mdblock.Sep
		if err := back.UnmarshalText(text); err != nil || back != sep {
			t.Fatalf("%q: sep %q round trip %v %v", doc, text, back, err)
		}
	}
}

func TestRemoveWithoutRecordDeletesOnlyTheSpan(t *testing.T) {
	cases := map[string]string{
		"a\n\n" + block("x\n"):                                       "a\n\n",  // the user's blank line stays
		block("x\n") + "mine\n":                                      "mine\n", // block at start
		"a\n\n" + block("x\n") + "b\n":                               "a\n\nb\n",
		"a\n" + strings.TrimSuffix(block("x\n"), "\n"):               "a\n",
		"\xef\xbb\xbf" + block("x\n"):                                "\xef\xbb\xbf",
		"a\r\n\r\n" + strings.ReplaceAll(block("x\n"), "\n", "\r\n"): "a\r\n\r\n",
	}
	for doc, want := range cases {
		got, err := mdblock.Remove([]byte(doc), mdblock.Sep{})
		if err != nil || string(got) != want {
			t.Fatalf("%q: %q %v", doc, got, err)
		}
	}
	// A recorded lead is removed only when it is really there and the
	// block still ends the file.
	if got, _ := mdblock.Remove([]byte("a\n"+block("x\n")), mdblock.Sep{Lead: "\n\n"}); string(got) != "a\n" {
		t.Fatalf("lead not adjacent: %q", got)
	}
	if got, _ := mdblock.Remove([]byte("a\n\n"+block("x\n")+"b\n"), mdblock.Sep{Lead: "\n"}); string(got) != "a\n\nb\n" {
		t.Fatalf("block not at end: %q", got)
	}
	if got, _ := mdblock.Remove([]byte(block("x\n")+"\nb\n"), mdblock.Sep{Trail: "\n"}); string(got) != "b\n" {
		t.Fatalf("trail: %q", got)
	}
	if _, err := mdblock.Remove([]byte("a\n"), mdblock.Sep{}); !errors.Is(err, mdblock.ErrUnchanged) {
		t.Fatalf("no block: %v", err)
	}
}

func TestSepEncoding(t *testing.T) {
	for sep, text := range map[mdblock.Sep]string{
		{}: "v1::", {Lead: "\n\n"}: "v1:nn:", {Lead: "\r\n"}: "v1:rn:", {Lead: "\r\n\r\n", Trail: "\n"}: "v1:rnrn:n",
	} {
		if got := sep.String(); got != text {
			t.Fatalf("%q: %q", sep, got)
		}
		if back, err := mdblock.ParseSep(text); err != nil || back != sep {
			t.Fatalf("%q: %v %v", text, back, err)
		}
	}
	for _, bad := range []string{"", "v2:n:", "v1:x:", "v1:n", "v1:nnnnnnnnn:"} {
		if _, err := mdblock.ParseSep(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if _, err := (mdblock.Sep{Lead: "x"}).MarshalText(); err == nil {
		t.Fatal("non-break separator encoded")
	}
}

func TestPutBlockTakesTheRenderedBlock(t *testing.T) {
	rendered := block("<!-- cairn:section a -->\nbody\n")
	out, sep, err := mdblock.PutBlock(nil, []byte(rendered))
	if err != nil || string(out) != rendered || sep != (mdblock.Sep{}) {
		t.Fatalf("%q %v %v", out, sep, err)
	}
	out, _, err = mdblock.PutBlock([]byte("mine\n"), []byte(rendered))
	if err != nil || string(out) != "mine\n\n"+rendered {
		t.Fatalf("%q %v", out, err)
	}
	for _, bad := range []string{"body\n", "x\n" + rendered, rendered + "x\n", begin + "\n" + rendered + end + "\n"} {
		if _, _, err := mdblock.PutBlock(nil, []byte(bad)); err == nil {
			t.Fatalf("%q accepted as a rendered block", bad)
		}
	}
}

func TestFenceEdges(t *testing.T) {
	// Inline code on one line opens no fence: the block after it is valid.
	if b, err := mdblock.Find([]byte("```js```\n" + block("x\n"))); err != nil || !b.Found {
		t.Fatalf("inline code: %v %v", b, err)
	}
	// Fences inside list items and quotes hide markers.
	for _, doc := range []string{
		"- ```\n  " + begin + "\n  " + end + "\n  ```\n",
		"1. ~~~\n   " + begin + "\n",
		"> ```\n> x\n" + begin + "\n",
	} {
		if _, err := mdblock.Find([]byte(doc)); !errors.Is(err, mdblock.ErrMalformed) {
			t.Fatalf("%q: %v", doc, err)
		}
	}
	// A fence closes only with a bare run of the same character, as long.
	if b, err := mdblock.Find([]byte("- ```\n  code\n  ```\n" + block("x\n"))); err != nil || !b.Found {
		t.Fatalf("closed list fence: %v %v", b, err)
	}
}

func TestSeparatorMatchesPut(t *testing.T) {
	for _, doc := range []string{"", "a", "a\n", "a\n\n", "a\r\n"} {
		out, sep, err := mdblock.Put([]byte(doc), nil)
		if err != nil {
			t.Fatal(err)
		}
		if sep.Lead != string(mdblock.Separator([]byte(doc))) || !strings.HasPrefix(string(out), doc+sep.Lead+begin) {
			t.Fatalf("%q: put %q, sep %q", doc, out, sep.Lead)
		}
	}
}

// safe reports whether b cannot hold a marker line, a fence or bytes Put
// refuses: no NUL, valid UTF-8, none of "<", "`", "~". It is the
// fuzz test's own oracle for "Put must accept this".
func safe(b []byte) bool {
	return utf8.Valid(b) && !bytes.ContainsAny(b, "\x00<`~")
}

// FuzzBlockEditPreservesOutside checks the surgical invariant of Put and
// Remove against oracles that do not use the editor's own helpers.
func FuzzBlockEditPreservesOutside(f *testing.F) {
	for _, s := range [][2]string{
		{"", "x\n"},
		{"mine\n", "a\nb\n"},
		{"mine", "a"},
		{"mine\n\n", "a"},
		{"mine\r", "a"},
		{"\r", "a"},
		{"\xef\xbb\xbf", "a"},
		{"\xef\xbb\xbfmine\r\nmore\r\n", "a\r\nb\n"},
		{"head\n\n" + block("old\n") + "tail\n", "new\n"},
		{"h\r\n" + begin + "\r\nold\r\n" + end, "n\n"},
		{"a\rb\n```\n" + begin + "\n```\n~~~\n~~~\n", "x\r"},
		{"see " + begin + " inline\n    " + end + "\n", ""},
		{"```\ncode\n", "x"},
		{"x\n", "```\n"},
		{"x\n\n\n", "\xef\xbb\xbfy\r\r\n"},
		{"- ```\n  " + begin + "\n", "z\n"},
		{"```js```\n", "z\n"},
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
			if _, _, perr := mdblock.Put(doc, inner); perr == nil {
				t.Fatal("Put wrote into a malformed document")
			}
			if _, rerr := mdblock.Remove(doc, mdblock.Sep{Lead: "\n"}); rerr == nil {
				t.Fatal("Remove edited a malformed document")
			}
			return
		}
		out, sep, err := mdblock.Put(doc, inner)
		switch {
		case errors.Is(err, mdblock.ErrUnchanged):
			if !bytes.Equal(out, doc) || sep != (mdblock.Sep{}) {
				t.Fatal("ErrUnchanged with different bytes or a separator")
			}
		case err != nil:
			// A safe inner text into a document that has a block, or
			// that holds no fence character at all, must be accepted.
			if safe(inner) && (before.Found || !bytes.ContainsAny(doc, "`~")) {
				t.Fatalf("Put refused valid input: %v", err)
			}
			return
		}
		after, err := mdblock.Find(out)
		if err != nil || !after.Found {
			t.Fatalf("Put result does not parse back: %v", err)
		}
		if !bytes.Equal(mdblock.Normalize(after.Inner), mdblock.Canonical(inner)) {
			t.Fatalf("inner %q, want %q", after.Inner, mdblock.Canonical(inner))
		}
		if before.Found {
			if sep != (mdblock.Sep{}) {
				t.Fatalf("replace recorded separator %v", sep)
			}
			if after.Start != before.Start || !bytes.Equal(out[:after.Start], doc[:before.Start]) {
				t.Fatal("bytes before the block changed")
			}
			if !bytes.Equal(out[after.End:], doc[before.End:]) {
				t.Fatal("bytes after the block changed")
			}
		} else {
			// Independent separator oracle: the original is a prefix,
			// only line breaks follow it (at most two), the block starts
			// right after them and ends the file, and the text before the
			// block is empty (a BOM aside) or ends in a blank line.
			lead := out[len(doc):after.Start]
			if !bytes.Equal(out[:len(doc)], doc) || after.End != len(out) || string(lead) != sep.Lead {
				t.Fatalf("append: lead %q, sep %q", lead, sep.Lead)
			}
			if len(bytes.Trim(lead, "\r\n")) != 0 || bytes.Count(lead, []byte("\n")) > 2 {
				t.Fatalf("separator %q", lead)
			}
			pre := bytes.TrimPrefix(out[:after.Start], []byte("\xef\xbb\xbf"))
			pre = bytes.ReplaceAll(pre, []byte("\r\n"), []byte("\n"))
			if len(pre) != 0 && !bytes.HasSuffix(pre, []byte("\n\n")) {
				t.Fatalf("no blank line before the block: %q", out[:after.Start])
			}
			if len(bytes.TrimPrefix(doc, []byte("\xef\xbb\xbf"))) == 0 && len(lead) != 0 {
				t.Fatalf("separator %q in an empty document", lead)
			}
		}
		again, sep2, err := mdblock.Put(out, inner)
		if !errors.Is(err, mdblock.ErrUnchanged) || !bytes.Equal(again, out) || sep2 != (mdblock.Sep{}) {
			t.Fatalf("second Put not unchanged: %v", err)
		}
		if before.Found {
			return
		}
		removed, err := mdblock.Remove(out, sep)
		if err != nil || !bytes.Equal(removed, doc) {
			t.Fatalf("Remove(Put(%q)) = %q, %v", doc, removed, err)
		}
	})
}

// FuzzRemoveKeepsOutside builds a document from fuzzed text around a block
// it places itself: when the document is well formed, the block found must
// be that one and Remove must delete exactly its bytes (plus a recorded
// lead or trail only where the record says and only when adjacent).
func FuzzRemoveKeepsOutside(f *testing.F) {
	for _, s := range [][4]string{
		{"", "x\n", "", ""},
		{"mine\n\n", "x\n", "", "\n"},
		{"mine\n", "x\n", "tail\n", "\n"},
		{"a\r\n\r\n", "x\r\n", "", "\r\n"},
		{"\xef\xbb\xbf", "x\n", "\nb", ""},
		{"```\n```\n", "", "~~~\n", "\n\n"},
		{"- ```\n  ```\n", "y\n", "", "\n"},
	} {
		f.Add([]byte(s[0]), []byte(s[1]), []byte(s[2]), []byte(s[3]))
	}
	f.Fuzz(func(t *testing.T, prefix, inner, suffix, rec []byte) {
		if len(rec) > 8 || len(bytes.Trim(rec, "\r\n")) != 0 {
			return
		}
		blk := begin + "\n" + string(inner) + end + "\n"
		doc := append(append(append([]byte(nil), prefix...), blk...), suffix...)
		b, err := mdblock.Find(doc)
		if err != nil {
			if _, rerr := mdblock.Remove(doc, mdblock.Sep{}); rerr == nil {
				t.Fatal("Remove edited a malformed document")
			}
			return
		}
		if !b.Found {
			return // the placed markers are text (e.g. prefix ends mid-line)
		}
		if b.Start != len(prefix) || b.End != len(prefix)+len(blk) {
			// Only possible when the prefix itself held the block and ours
			// is text; the removal check below still holds for b.
			return
		}
		got, err := mdblock.Remove(doc, mdblock.Sep{})
		if err != nil || !bytes.Equal(got, append(append([]byte(nil), prefix...), suffix...)) {
			t.Fatalf("Remove without record: %q, %v", got, err)
		}
		want := append(append([]byte(nil), prefix...), suffix...)
		if len(suffix) == 0 && bytes.HasSuffix(prefix, rec) {
			want = append([]byte(nil), prefix[:len(prefix)-len(rec)]...)
		}
		got, err = mdblock.Remove(doc, mdblock.Sep{Lead: string(rec)})
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("Remove with lead %q: %q, want %q, %v", rec, got, want, err)
		}
	})
}
