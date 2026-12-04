package knowledge

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseFrontmatterTable(t *testing.T) {
	type want struct {
		name   string
		value  Value
		opaque bool
	}
	tests := []struct {
		name    string
		in      string
		present bool
		bom     bool
		crlf    bool
		keys    []want
		body    string
	}{
		{name: "flat keys", in: "---\ntitle: Hello\ntype: decision\n---\nbody\n", present: true,
			keys: []want{{"title", Value{Scalar: "Hello"}, false}, {"type", Value{Scalar: "decision"}, false}}, body: "body\n"},
		{name: "inline list", in: "---\ntags: [db, 'a, b', \"c\"]\n---\n", present: true,
			keys: []want{{"tags", Value{List: []string{"db", "a, b", "c"}, IsList: true}, false}}},
		{name: "block list", in: "---\nanchors:\n  - a.go\n  - api:b.go#L1-2 sym=X\ncreated: 1\n---\nx", present: true,
			keys: []want{{"anchors", Value{List: []string{"a.go", "api:b.go#L1-2 sym=X"}, IsList: true}, false}, {"created", Value{Scalar: "1"}, false}}, body: "x"},
		{name: "quoted scalars", in: "---\na: 'it''s'\nb: \"q\\\"x\"\nc: plain # comment\n---\n", present: true,
			keys: []want{{"a", Value{Scalar: "it's"}, false}, {"b", Value{Scalar: `q"x`}, false}, {"c", Value{Scalar: "plain"}, false}}},
		{name: "nested map opaque", in: "---\nmeta:\n  a: 1\n  b: 2\ntitle: t\n---\n", present: true,
			keys: []want{{"meta", Value{}, true}, {"title", Value{Scalar: "t"}, false}}},
		{name: "pipe block opaque", in: "---\ndesc: |\n  line one\n  line two\ntitle: t\n---\n", present: true,
			keys: []want{{"desc", Value{}, true}, {"title", Value{Scalar: "t"}, false}}},
		{name: "yaml anchor opaque", in: "---\nbase: &b value\n---\n", present: true,
			keys: []want{{"base", Value{}, true}}},
		{name: "duplicate first wins", in: "---\ntitle: one\ntitle: two\n---\n", present: true,
			keys: []want{{"title", Value{Scalar: "one"}, false}, {"title", Value{Scalar: "two"}, false}}},
		{name: "bom", in: "\xef\xbb\xbf---\ntitle: t\n---\nb", present: true, bom: true,
			keys: []want{{"title", Value{Scalar: "t"}, false}}, body: "b"},
		{name: "crlf", in: "---\r\ntitle: t\r\n---\r\nb\r\n", present: true, crlf: true,
			keys: []want{{"title", Value{Scalar: "t"}, false}}, body: "b\r\n"},
		{name: "no closing", in: "---\ntitle: t\nbody\n", body: "---\ntitle: t\nbody\n"},
		{name: "plus plus plus", in: "+++\ntitle = \"t\"\n+++\nbody", body: "+++\ntitle = \"t\"\n+++\nbody"},
		{name: "not at byte 0", in: "\n---\ntitle: t\n---\n", body: "\n---\ntitle: t\n---\n"},
		{name: "empty block", in: "---\n---\nb", present: true, body: "b"},
		{name: "closing without newline", in: "---\na: b\n---", present: true,
			keys: []want{{"a", Value{Scalar: "b"}, false}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := ParseFrontmatter([]byte(tc.in))
			if f.Present != tc.present || f.BOM != tc.bom || f.CRLF != tc.crlf {
				t.Fatalf("present/bom/crlf = %v/%v/%v, want %v/%v/%v", f.Present, f.BOM, f.CRLF, tc.present, tc.bom, tc.crlf)
			}
			var got []want
			for _, k := range f.Keys {
				got = append(got, want{k.Name, k.Value, k.Opaque})
			}
			if !reflect.DeepEqual(got, tc.keys) {
				t.Fatalf("keys = %+v, want %+v", got, tc.keys)
			}
			if tc.body != "" || tc.present {
				if b := tc.in[f.BodyOffset:]; b != tc.body {
					t.Fatalf("body = %q, want %q", b, tc.body)
				}
			}
		})
	}
}

func TestFrontmatterGetAndLines(t *testing.T) {
	f := ParseFrontmatter([]byte("---\ntitle: one\nmeta:\n  a: 1\ntitle: two\n---\n"))
	if v, ok := f.Get("title"); !ok || v.Scalar != "one" {
		t.Fatalf("title = %+v %v", v, ok)
	}
	if _, ok := f.Get("meta"); ok {
		t.Fatal("opaque key must not be returned")
	}
	if _, ok := f.Get("nope"); ok {
		t.Fatal("missing key found")
	}
	if f.Keys[1].First != 1 || f.Keys[1].Last != 2 || len(f.Lines) != 4 {
		t.Fatalf("meta key range %d-%d, lines %d", f.Keys[1].First, f.Keys[1].Last, len(f.Lines))
	}
}

func TestFrontmatterLimits(t *testing.T) {
	// 400 lines in total (both fences included) is accepted, 401 is not.
	mk := func(total int) string {
		return "---\n" + strings.Repeat("a: b\n", total-2) + "---\nx"
	}
	if !ParseFrontmatter([]byte(mk(400))).Present {
		t.Error("400 lines should parse")
	}
	if ParseFrontmatter([]byte(mk(401))).Present {
		t.Error("401 lines must not parse")
	}
	// 16 KiB exactly accepted, 16 KiB + 1 not.
	fill := func(total int) string {
		head, tail := "---\nk: ", "\n---\n"
		return head + strings.Repeat("v", total-len(head)-len(tail)) + tail
	}
	if !ParseFrontmatter([]byte(fill(16384))).Present {
		t.Error("16384 bytes should parse")
	}
	if ParseFrontmatter([]byte(fill(16385))).Present {
		t.Error("16385 bytes must not parse")
	}
}

func FuzzParseFrontmatter(f *testing.F) {
	for _, s := range []string{"", "---", "---\n---", "\xef\xbb\xbf---\r\na: [\r\n---\r\n", "---\na:\n - b\n  c: d\n---\n", "---\nk: |\n---\n"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		fm := ParseFrontmatter(data)
		if fm.BodyOffset < 0 || fm.BodyOffset > len(data) {
			t.Fatalf("BodyOffset %d out of [0,%d]", fm.BodyOffset, len(data))
		}
		for _, k := range fm.Keys {
			if k.First < 0 || k.Last < k.First || k.Last >= len(fm.Lines) {
				t.Fatalf("bad key range %+v of %d lines", k, len(fm.Lines))
			}
		}
	})
}
