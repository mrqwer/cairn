package knowledge

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func sc(s string) Value       { return Value{Scalar: s} }
func ls(s ...string) Value    { return Value{List: s, IsList: true} }
func kv(n string, v Value) KV { return KV{Name: n, Value: v} }
func kvs(n, s string) KV      { return kv(n, sc(s)) }
func sameValue(a, b Value) bool {
	if a.IsList != b.IsList {
		return false
	}
	if a.IsList {
		return len(a.List) == len(b.List) && (len(a.List) == 0 || reflect.DeepEqual(a.List, b.List))
	}
	return a.Scalar == b.Scalar
}

func TestSetKeysForeignTable(t *testing.T) {
	bom := "\xEF\xBB\xBF"
	for _, tc := range []struct {
		name, in string
		set      []KV
		del      []string
		want     string
	}{
		{
			name: "nested map and block scalar untouched",
			in:   "---\nmeta:\n  a: 1\n  b: [x]\ndesc: |\n  line one\n  line two\ntitle: old\n---\nbody\n",
			set:  []KV{kvs("title", "new"), kvs("cairn", "1")},
			want: "---\nmeta:\n  a: 1\n  b: [x]\ndesc: |\n  line one\n  line two\ntitle: new\ncairn: 1\n---\nbody\n",
		},
		{
			name: "duplicate set key: first replaced, later dropped; foreign duplicate kept",
			in:   "---\nid: one\nfoo: bar\nid: two\nfoo: baz\n---\n",
			set:  []KV{kvs("id", "X")},
			want: "---\nid: X\nfoo: bar\nfoo: baz\n---\n",
		},
		{
			name: "tags scalar becomes a list, comments kept",
			in:   "---\n# a comment\ntags: a # trailing\n# after tags\nfoo: 1\n---\n",
			set:  []KV{kv("tags", ls("a", "b"))},
			want: "---\n# a comment\ntags: [a, b]\n# after tags\nfoo: 1\n---\n",
		},
		{
			name: "block list replaced with its items",
			in:   "---\nanchors:\n  - x.go\n  - y.go\n\n# note\nz: 1\n---\n",
			set:  []KV{kv("anchors", ls("a.go#L1-2 at="+strings.Repeat("a", 40)))},
			want: "---\nanchors:\n  - a.go#L1-2 at=" + strings.Repeat("a", 40) + "\n\n# note\nz: 1\n---\n",
		},
		{
			name: "BOM and CRLF kept, lone CR in body kept",
			in:   bom + "---\r\nfoo: 1\r\n---\r\nbody\rmore\r\n",
			set:  []KV{kvs("cairn", "1")},
			want: bom + "---\r\nfoo: 1\r\ncairn: 1\r\n---\r\nbody\rmore\r\n",
		},
		{
			name: "no frontmatter: block created after BOM",
			in:   bom + "# Title\r\nbody\n",
			set:  []KV{kvs("cairn", "1"), kvs("id", "01ABC")},
			want: bom + "---\r\ncairn: 1\r\nid: 01ABC\r\n---\r\n# Title\r\nbody\n",
		},
		{
			name: "empty file",
			in:   "",
			set:  []KV{kvs("cairn", "1")},
			want: "---\ncairn: 1\n---\n",
		},
		{
			name: "no closing --- is no frontmatter: block prepended",
			in:   "---\nfoo: 1\nbody without end\n",
			set:  []KV{kvs("cairn", "1")},
			want: "---\ncairn: 1\n---\n---\nfoo: 1\nbody without end\n",
		},
		{
			name: "delete removes every occurrence, keeps neighbours",
			in:   "---\narchived: 2026-01-01T00:00:00Z\nfoo: 1\narchived: x\n---\n",
			del:  []string{"archived"},
			want: "---\nfoo: 1\n---\n",
		},
		{
			name: "quoting where needed",
			in:   "---\n---\n",
			set:  []KV{kvs("title", "a: b # c"), kvs("type", ""), kv("tags", ls("x,y", "#z")), kvs("p", "line\nbreak\r\t\"q\"\\")},
			want: "---\ntitle: \"a: b # c\"\ntype: \"\"\ntags:\n  - x,y\n  - \"#z\"\np: \"line\\nbreak\\r\\t\\\"q\\\"\\\\\"\n---\n",
		},
		{
			name: "YAML specials quoted, cairn marker plain",
			in:   "---\n---\n",
			set: []KV{kvs("cairn", "1"), kvs("title", "true"), kvs("type", "NULL"), kvs("project", "2026"),
				kvs("task", "0x1F"), kvs("a", "~"), kvs("b", "Off"), kv("tags", ls("yes", "1.5", "ok")), kvs("c", "2026-12-04T10:00:00Z")},
			want: "---\ncairn: 1\ntitle: \"true\"\ntype: \"NULL\"\nproject: \"2026\"\ntask: \"0x1F\"\na: \"~\"\nb: \"Off\"\ntags:\n  - \"yes\"\n  - \"1.5\"\n  - ok\nc: 2026-12-04T10:00:00Z\n---\n",
		},
		{
			name: "nothing to set on a note without frontmatter: unchanged",
			in:   "# Title\n",
			del:  []string{"archived"},
			want: "# Title\n",
		},
		{
			name: "closing --- at EOF without newline",
			in:   "---\nfoo: 1\n---",
			set:  []KV{kvs("cairn", "1")},
			want: "---\nfoo: 1\ncairn: 1\n---",
		},
		{
			name: "nested map under a cairn key is replaced",
			in:   "---\nproject:\n  name: x\nfoo: 1\n---\n",
			set:  []KV{kvs("project", "api")},
			want: "---\nproject: api\nfoo: 1\n---\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SetKeys([]byte(tc.in), tc.set, tc.del)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got\n%q\nwant\n%q", got, tc.want)
			}
			fm := ParseFrontmatter(got)
			for _, k := range tc.set {
				if v, ok := fm.Get(k.Name); !ok || !sameValue(v, k.Value) {
					t.Fatalf("%s = %+v %v, want %+v", k.Name, v, ok, k.Value)
				}
			}
			for _, d := range tc.del {
				if _, ok := fm.Get(d); ok {
					t.Fatalf("%s still present", d)
				}
			}
		})
	}
}

// Review Focus 1: a closed frontmatter beyond the reader's limits is the
// user's; cairn refuses instead of prepending a block that pushes it into the
// body. An unclosed block still gets one prepended (table above).
func TestSetKeysClosedBlockBeyondLimitsRefused(t *testing.T) {
	var b strings.Builder
	b.WriteString("---\n")
	for i := 0; i < 450; i++ {
		b.WriteString("alias_x: y\n")
	}
	b.WriteString("---\nbody\n")
	_, err := SetKeys([]byte(b.String()), []KV{kvs("cairn", "1")}, nil)
	if !errors.Is(err, ErrFrontmatterTooLarge) {
		t.Fatalf("err %v", err)
	}
}

func TestSetKeysRefusesBadInput(t *testing.T) {
	if _, err := SetKeys(nil, []KV{kvs("bad key", "x")}, nil); err == nil {
		t.Fatal("bad key name accepted")
	}
	if _, err := SetKeys(nil, []KV{kvs("a", "x")}, []string{"a"}); err == nil {
		t.Fatal("set and delete of one key accepted")
	}
}

// rawLines splits b into lines that keep their terminators.
func rawLines(b []byte) [][]byte {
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

// withoutKeys is data with the frontmatter lines of the named keys removed
// (only the first occurrence for first, every occurrence for all).
func withoutKeys(data []byte, first, all map[string]bool) string {
	fm := ParseFrontmatter(data)
	if !fm.Present {
		return string(data)
	}
	drop := map[int]bool{}
	seen := map[string]bool{}
	for _, k := range fm.Keys {
		if all[k.Name] || first[k.Name] && !seen[k.Name] {
			for i := k.First; i <= k.Last; i++ {
				drop[i] = true
			}
		}
		seen[k.Name] = true
	}
	start := 0
	if fm.BOM {
		start = 3
	}
	lines := rawLines(data[start:fm.BodyOffset])
	var b strings.Builder
	b.WriteString(string(data[:start]))
	for i, l := range lines {
		// lines[0] is the opening ---; Lines index i-1.
		if i == 0 || i == len(lines)-1 || !drop[i-1] {
			b.Write(l)
		}
	}
	b.Write(data[fm.BodyOffset:])
	return b.String()
}

var cairnKeys = []string{"cairn", "id", "title", "type", "project", "tags", "task", "conversations", "anchors", "created", "updated", "archived"}

func FuzzSetKeysPreservesForeignBytes(f *testing.F) {
	f.Add([]byte("---\nmeta:\n  a: 1\ntitle: x\ntags: a\n---\nbody\r\n"), uint16(5), "v", "w")
	f.Add([]byte("\xEF\xBB\xBF---\r\nid: 1\r\nid: 2\r\n---\r\nb\rc"), uint16(3), "a: b", "#c")
	f.Add([]byte("no frontmatter\n"), uint16(1), "", "x,y")
	f.Add([]byte("---\nunclosed\n"), uint16(300), "\n\r\t\"\\", "[x]")
	f.Add([]byte("---\ndesc: |\n  a\n  # b\nanchors:\n  - x\n---\n"), uint16(0xffff), "- x", "k: v")
	f.Fuzz(func(t *testing.T, data []byte, mask uint16, v1, v2 string) {
		var set []KV
		var del []string
		first, all := map[string]bool{}, map[string]bool{}
		for i, k := range cairnKeys {
			switch (mask >> (i % 16)) & 3 {
			case 1:
				set = append(set, kvs(k, v1))
				first[k] = true
			case 2:
				set = append(set, kv(k, ls(v1, v2)))
				first[k] = true
			case 3:
				if i%2 == 0 {
					del = append(del, k)
					all[k] = true
				}
			}
		}
		out, err := SetKeys(data, set, del)
		if err != nil {
			if errors.Is(err, ErrFrontmatterTooLarge) {
				return
			}
			t.Fatalf("SetKeys: %v", err)
		}
		in := ParseFrontmatter(data)
		if !in.Present && len(set) == 0 {
			if !bytes.Equal(out, data) {
				t.Fatalf("changed without anything to set: %q", out)
			}
			return
		}
		fm := ParseFrontmatter(out)
		if !fm.Present {
			t.Fatalf("no frontmatter in %q", out)
		}
		for _, k := range set {
			if v, ok := fm.Get(k.Name); !ok || !sameValue(v, k.Value) {
				t.Fatalf("%s = %+v %v, want %+v\n%q", k.Name, v, ok, k.Value, out)
			}
		}
		for _, d := range del {
			if _, ok := fm.Get(d); ok {
				t.Fatalf("%s still present in %q", d, out)
			}
		}
		if !in.Present {
			// A block was created: the original bytes follow it unchanged.
			if !bytes.HasSuffix(out, data[in.BodyOffset:]) || !bytes.HasPrefix(out, data[:in.BodyOffset]) {
				t.Fatalf("original bytes changed:\n%q\n%q", data, out)
			}
			return
		}
		// Every byte outside the cairn key lines is identical.
		// Appended keys are first occurrences in out, so they are dropped too.
		// In the input every occurrence of a set key goes (later duplicates
		// are dropped); in out the set keys occur once.
		inDrop := map[string]bool{}
		for k := range first {
			inDrop[k] = true
		}
		for k := range all {
			inDrop[k] = true
		}
		if a, b := withoutKeys(data, nil, inDrop), withoutKeys(out, first, nil); a != b {
			t.Fatalf("foreign bytes changed:\n%q\n%q", a, b)
		}
		// Foreign keys read the same.
		for _, k := range in.Keys {
			if first[k.Name] || all[k.Name] {
				continue
			}
			v1, ok1 := in.Get(k.Name)
			v2, ok2 := fm.Get(k.Name)
			if ok1 != ok2 || !sameValue(v1, v2) {
				t.Fatalf("foreign key %s changed: %+v -> %+v", k.Name, v1, v2)
			}
		}
	})
}
