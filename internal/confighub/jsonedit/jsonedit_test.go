package jsonedit_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

// decode is the independent oracle: encoding/json with numbers kept.
func decode(t testing.TB, b []byte) any {
	t.Helper()
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(b)) == 0 {
		return map[string]any{}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("output does not decode: %v\n%s", err, b)
	}
	return v
}

func valueOf(t testing.TB, raw string) any {
	return decode(t, []byte(`{"v":`+raw+`}`)).(map[string]any)["v"]
}

func TestSetReplaceInsertCreateTable(t *testing.T) {
	two := fixture(t, "two-space.json")
	four := fixture(t, "four-space.json")
	tab := fixture(t, "tab.json")
	mini := fixture(t, "minified.json")
	cases := []struct {
		name, doc, ptr, value, want string
	}{
		{"2-space replace keeps order", two, "/mcpServers/alpha", `{"command":"new","args":["-y"]}`,
			strings.Replace(two, "{\n      \"command\": \"old\"\n    }",
				"{\n      \"command\": \"new\",\n      \"args\": [\n        \"-y\"\n      ]\n    }", 1)},
		{"2-space insert last", two, "/mcpServers/beta", `{"url":"https://x"}`,
			strings.Replace(two, "\"old\"\n    }\n  },",
				"\"old\"\n    },\n    \"beta\": {\n      \"url\": \"https://x\"\n    }\n  },", 1)},
		{"2-space into empty object", two, "/env/LOG", `"warn"`,
			strings.Replace(two, `"env": {},`, "\"env\": {\n    \"LOG\": \"warn\"\n  },", 1)},
		{"2-space unicode key replace", two, "/ключ", `"новое"`,
			strings.Replace(two, `"значение"`, `"новое"`, 1)},
		{"4-space create intermediate", four, "/mcpServers/beta", `{"command":"c"}`,
			strings.TrimSuffix(four, "    }\n}\n") +
				"    },\n    \"mcpServers\": {\n        \"beta\": {\n            \"command\": \"c\"\n        }\n    }\n}\n"},
		{"tab insert", tab, "/nested/c", `{"d":[1]}`,
			strings.Replace(tab, "[3, 4]]\n\t}", "[3, 4]],\n\t\t\"c\": {\n\t\t\t\"d\": [\n\t\t\t\t1\n\t\t\t]\n\t\t}\n\t}", 1)},
		{"CRLF insert", crlf(two), "/new", `{"a":1}`,
			crlf(strings.Replace(two, "\"z\": true\n}", "\"z\": true,\n  \"new\": {\n    \"a\": 1\n  }\n}", 1))},
		{"CRLF replace", crlf(two), "/z", `false`, crlf(strings.Replace(two, `"z": true`, `"z": false`, 1))},
		{"minified insert nested", mini, "/mcpServers/beta", `{ "url" : "u" }`,
			strings.Replace(mini, `["-y"]}}`, `["-y"]},"beta":{"url":"u"}}`, 1)},
		{"minified create intermediate", mini, "/a/b/c", `[1, {"x": 2}]`,
			strings.TrimSuffix(mini, "}") + `,"a":{"b":{"c":[1,{"x":2}]}}}`},
		{"minified unicode key", mini, "/日本語", `2`, strings.Replace(mini, `1.50`, `2`, 1)},
		{"spaced compact style", `{"a": 1, "b": 2}`, "/c", `3`, `{"a": 1, "b": 2, "c": 3}`},
		{"escaped key", `{"a": 1}`, "/x~1y~0z", `true`, `{"a": 1, "x/y~z": true}`},
		{"empty doc", "", "/a/b", `1`, "{\n  \"a\": {\n    \"b\": 1\n  }\n}\n"},
		{"blank CRLF doc", "\r\n", "/a", `1`, "{\r\n  \"a\": 1\r\n}\r\n"},
		{"BOM kept", "\xef\xbb\xbf{\"a\":1}", "/b", `2`, "\xef\xbb\xbf{\"a\":1,\"b\":2}"},
		{"BOM CRLF", "\xef\xbb\xbf" + crlf("{\n  \"a\": 1\n}\n"), "/b", `"x"`,
			"\xef\xbb\xbf" + crlf("{\n  \"a\": 1,\n  \"b\": \"x\"\n}\n")},
		{"empty root multi-line", "{\n}\n", "/a", `1`, "{\n  \"a\": 1\n}\n"},
		{"empty root two spaces", "{}", "/a", `[]`, "{\n  \"a\": []\n}"},
		{"empty nested one line", `{"x":{}}`, "/x/a", `[]`, `{"x":{"a":[]}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, err := jsonedit.SetEdit([]byte(c.doc), c.ptr, []byte(c.value))
			if err != nil {
				t.Fatalf("Set: %v", err)
			}
			if string(e.Out) != c.want {
				t.Fatalf("got\n%q\nwant\n%q", e.Out, c.want)
			}
			if !bytes.Equal(e.Out[:e.Start], []byte(c.doc)[:e.Start]) ||
				!bytes.Equal(e.Out[e.NewEnd:], []byte(c.doc)[e.OldEnd:]) {
				t.Fatalf("span %d %d %d does not hold the change", e.Start, e.OldEnd, e.NewEnd)
			}
			if err := jsonedit.Check([]byte(c.doc), e.Out, []string{c.ptr}); err != nil {
				t.Fatalf("Check: %v", err)
			}
			raw, ok, err := jsonedit.Get(e.Out, c.ptr)
			if err != nil || !ok || !reflect.DeepEqual(valueOf(t, string(raw)), valueOf(t, c.value)) {
				t.Fatalf("Get %q %v %v", raw, ok, err)
			}
			out, err := jsonedit.Set([]byte(c.doc), c.ptr, []byte(c.value))
			if err != nil || !bytes.Equal(out, e.Out) {
				t.Fatalf("Set and SetEdit disagree: %v", err)
			}
		})
	}
}

func TestSetCreatedAndUnchanged(t *testing.T) {
	doc := []byte(`{"a": {"x": 1}}`)
	e, err := jsonedit.SetEdit(doc, "/a/b/c", []byte(`1`))
	if err != nil || e.Created != "/a/b" {
		t.Fatalf("Created %q, %v", e.Created, err)
	}
	if e, _ := jsonedit.SetEdit(doc, "/a/y", []byte(`2`)); e.Created != "/a/y" {
		t.Fatalf("leaf insert Created %q", e.Created)
	}
	if e, _ := jsonedit.SetEdit(doc, "/a/x", []byte(`2`)); e.Created != "" {
		t.Fatalf("replace Created %q", e.Created)
	}
	out, err := jsonedit.Set(doc, "/a/x", []byte(` 1.0 `))
	if !errors.Is(err, jsonedit.ErrUnchanged) || !bytes.Equal(out, doc) {
		t.Fatalf("equal value: %v %q", err, out)
	}
	if _, err := jsonedit.Set([]byte(`{"a": "s"}`), "/a/b", []byte(`1`)); !errors.Is(err, jsonedit.ErrType) {
		t.Fatalf("through a scalar: %v", err)
	}
	for _, bad := range []string{``, `{`, `1 2`, `{"a":1,}`, "\"\xff\"", `{"a":1,"a":1}`, `[{"b":{"c":1,"c":2}}]`} {
		if _, err := jsonedit.Set(doc, "/v", []byte(bad)); !errors.Is(err, jsonedit.ErrValue) {
			t.Fatalf("value %q: %v", bad, err)
		}
	}
	for _, bad := range []string{"", "a", "/a~2"} {
		if _, err := jsonedit.Set(doc, bad, []byte(`1`)); !errors.Is(err, jsonedit.ErrPointer) {
			t.Fatalf("pointer %q: %v", bad, err)
		}
	}
}

func TestDeleteMemberCommaHandled(t *testing.T) {
	pretty := "{\n  \"a\": 1,\n  \"b\": {\n    \"x\": [1]\n  },\n  \"c\": 3\n}\n"
	cases := []struct{ name, doc, ptr, want string }{
		{"first", pretty, "/a", "{\n  \"b\": {\n    \"x\": [1]\n  },\n  \"c\": 3\n}\n"},
		{"middle multi-line value", pretty, "/b", "{\n  \"a\": 1,\n  \"c\": 3\n}\n"},
		{"last", pretty, "/c", "{\n  \"a\": 1,\n  \"b\": {\n    \"x\": [1]\n  }\n}\n"},
		{"only", "{\n  \"a\": 1\n}\n", "/a", "{\n}\n"},
		{"nested only", pretty, "/b/x", "{\n  \"a\": 1,\n  \"b\": {\n  },\n  \"c\": 3\n}\n"},
		{"CRLF middle", crlf(pretty), "/b", crlf("{\n  \"a\": 1,\n  \"c\": 3\n}\n")},
		{"CRLF last", crlf(pretty), "/c", crlf("{\n  \"a\": 1,\n  \"b\": {\n    \"x\": [1]\n  }\n}\n")},
		{"minified first", `{"a":1,"b":2,"c":3}`, "/a", `{"b":2,"c":3}`},
		{"minified middle", `{"a":1,"b":2,"c":3}`, "/b", `{"a":1,"c":3}`},
		{"minified last", `{"a":1,"b":2,"c":3}`, "/c", `{"a":1,"b":2}`},
		{"minified only", `{"a":1}`, "/a", `{}`},
		{"spaced", `{"a": 1, "b": 2}`, "/a", `{"b": 2}`},
		{"unicode", "{\n  \"ключ\": 1,\n  \"日本\": 2\n}", "/ключ", "{\n  \"日本\": 2\n}"},
		{"BOM", "\xef\xbb\xbf{\"a\":1,\"b\":2}", "/a", "\xef\xbb\xbf{\"b\":2}"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, err := jsonedit.DeleteEdit([]byte(c.doc), c.ptr)
			if err != nil {
				t.Fatalf("Delete: %v", err)
			}
			if string(e.Out) != c.want {
				t.Fatalf("got\n%q\nwant\n%q", e.Out, c.want)
			}
			if err := jsonedit.Check([]byte(c.doc), e.Out, []string{c.ptr}); err != nil {
				t.Fatalf("Check: %v", err)
			}
			if _, ok, _ := jsonedit.Get(e.Out, c.ptr); ok {
				t.Fatal("member still there")
			}
		})
	}
	if _, err := jsonedit.Delete([]byte(pretty), "/nope"); !errors.Is(err, jsonedit.ErrNotFound) {
		t.Fatalf("absent: %v", err)
	}
	if _, err := jsonedit.Delete([]byte(pretty), "/a/deeper"); !errors.Is(err, jsonedit.ErrNotFound) {
		t.Fatalf("through scalar: %v", err)
	}
}

func TestInsertThenDeleteRestoresBytes(t *testing.T) {
	for _, doc := range []string{
		fixture(t, "two-space.json"), fixture(t, "four-space.json"), fixture(t, "tab.json"),
		fixture(t, "minified.json"), crlf(fixture(t, "two-space.json")),
	} {
		e, err := jsonedit.SetEdit([]byte(doc), "/added/deep", []byte(`{"k":[1,2]}`))
		if err != nil {
			t.Fatal(err)
		}
		back, err := jsonedit.Delete(e.Out, e.Created)
		if err != nil || string(back) != doc {
			t.Fatalf("round trip %v:\n%q\n%q", err, back, doc)
		}
		// Deleting the leaf leaves the created parent empty: PruneEmpty
		// removes it, and refuses a parent that holds anything else.
		leaf, _ := jsonedit.Delete(e.Out, "/added/deep")
		if back, err := jsonedit.PruneEmpty(leaf, e.Created, "/added/deep"); err != nil || string(back) != doc {
			t.Fatalf("prune %v", err)
		}
		if _, err := jsonedit.PruneEmpty(e.Out, e.Created, "/added/deep"); !errors.Is(err, jsonedit.ErrUnchanged) {
			t.Fatalf("prune non-empty: %v", err)
		}
	}
}

// hookDoc is a Claude-shaped settings file whose Notification array holds
// the user's handlers around cairn's.
func hookDoc(elems ...string) string {
	return "{\n  \"hooks\": {\n    \"Notification\": [\n      " + strings.Join(elems, ",\n      ") + "\n    ]\n  }\n}\n"
}

func TestElemByValueHash(t *testing.T) {
	ours := `{"hooks":[{"type":"command","command":"notify-send done"}],"matcher":""}`
	user1 := `{"matcher": "a", "hooks": []}`
	user2 := `{"matcher": "b", "hooks": [{"type": "command", "command": "x"}]}`
	hash := jsonedit.ValueHash(valueOf(t, ours))

	// Appended into an existing array, then the user adds elements before
	// and after ours.
	start := []byte(hookDoc(user1))
	e, err := jsonedit.AppendElemEdit(start, "/hooks/Notification", []byte(ours))
	if err != nil || e.Created != "" {
		t.Fatalf("append: %v %q", err, e.Created)
	}
	if err := jsonedit.Check(start, e.Out, []string{jsonedit.ElemPointer("/hooks/Notification", hash)}); err != nil {
		t.Fatal(err)
	}
	edited := []byte(strings.Replace(string(e.Out), "\n      "+user1, "\n      "+user2+",\n      "+user1, 1))
	edited = []byte(strings.Replace(string(edited), "\n    ]\n", ",\n      "+user2+"\n    ]\n", 1))
	i, ok, err := jsonedit.FindElem(edited, "/hooks/Notification", hash)
	if err != nil || !ok || i != 2 {
		t.Fatalf("FindElem %d %v %v", i, ok, err)
	}
	out, err := jsonedit.DeleteElem(edited, "/hooks/Notification", hash)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != hookDoc(user2, user1, user2) {
		t.Fatalf("got\n%s", out)
	}
	if err := jsonedit.Check(edited, out, []string{jsonedit.ElemPointer("/hooks/Notification", hash)}); err != nil {
		t.Fatal(err)
	}
	if _, err := jsonedit.DeleteElem(out, "/hooks/Notification", hash); !errors.Is(err, jsonedit.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if _, ok, err := jsonedit.FindElem(out, "/hooks/Missing", hash); ok || err != nil {
		t.Fatalf("missing array: %v %v", ok, err)
	}
	if _, _, err := jsonedit.FindElem(out, "/hooks", hash); !errors.Is(err, jsonedit.ErrType) {
		t.Fatalf("object as array: %v", err)
	}

	// An absent array is created, and its removal restores the bytes.
	base := []byte("{\n  \"hooks\": {\n    \"Stop\": []\n  }\n}\n")
	e, err = jsonedit.AppendElemEdit(base, "/hooks/Notification", []byte(ours))
	if err != nil || e.Created != "/hooks/Notification" {
		t.Fatalf("create: %v %q", err, e.Created)
	}
	if err := jsonedit.Check(base, e.Out, []string{jsonedit.ElemPointer("/hooks/Notification", hash)}); err != nil {
		t.Fatal(err)
	}
	gone, err := jsonedit.DeleteElem(e.Out, "/hooks/Notification", hash)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := jsonedit.PruneEmpty(gone, e.Created, "/hooks/Notification"); err != nil || !bytes.Equal(back, base) {
		t.Fatalf("restore %v\n%s", err, back)
	}
	// Into an empty compact array, and back.
	small := []byte(`{"h":[]}`)
	out, err = jsonedit.AppendElem(small, "/h", []byte(`{ "a" : 1 }`))
	if err != nil || string(out) != `{"h":[{"a":1}]}` {
		t.Fatalf("%s %v", out, err)
	}
	if back, err := jsonedit.DeleteElem(out, "/h", jsonedit.ValueHash(valueOf(t, `{"a":1}`))); err != nil || !bytes.Equal(back, small) {
		t.Fatalf("%s %v", back, err)
	}
}

func TestJSONRefusesJSONCAndDuplicateKeys(t *testing.T) {
	for name, doc := range map[string]string{
		"line comment":         "{\n  // c\n  \"a\": 1\n}\n",
		"block comment":        "{ /* c */ \"a\": 1 }",
		"comment after":        "{\"a\": 1}\n// c\n",
		"trailing comma":       "{\"a\": 1,}",
		"trailing comma array": "{\"a\": [1,]}",
		"duplicate key":        "{\"a\": 1, \"a\": 2}",
		"duplicate nested":     "{\"x\": {\"y\": [{\"k\": 1, \"k\": 1}]}}",
		"duplicate escaped":    "{\"a\": 1, \"\\u0061\": 2}",
		"not an object":        "[1]",
		"string root":          "\"s\"",
		"two values":           "{} {}",
		"invalid UTF-8":        "{\"a\": \"\xff\"}",
		"invalid UTF-8 key":    "{\"\xc3\": 1}",
		"unterminated":         "{\"a\": 1",
		"NUL":                  "{\"a\": 1}\x00",
		"single quotes":        "{'a': 1}",
		"BOM twice":            "\xef\xbb\xbf\xef\xbb\xbf{}",
	} {
		t.Run(name, func(t *testing.T) {
			d := []byte(doc)
			check := func(what string, out []byte, err error) {
				t.Helper()
				if !errors.Is(err, jsonedit.ErrMalformed) || out != nil {
					t.Fatalf("%s: %v, wrote %q", what, err, out)
				}
			}
			out, err := jsonedit.Set(d, "/a", []byte(`1`))
			check("Set", out, err)
			out, err = jsonedit.Delete(d, "/a")
			check("Delete", out, err)
			out, err = jsonedit.AppendElem(d, "/a", []byte(`1`))
			check("AppendElem", out, err)
			out, err = jsonedit.DeleteElem(d, "/a", "h")
			check("DeleteElem", out, err)
			out, _, err = jsonedit.Get(d, "/a")
			check("Get", out, err)
			_, _, err = jsonedit.FindElem(d, "/a", "h")
			check("FindElem", nil, err)
			check("Check before", nil, jsonedit.Check(d, []byte(`{}`), nil))
			check("Check after", nil, jsonedit.Check([]byte(`{}`), d, nil))
			var me *jsonedit.MalformedError
			if !errors.As(err, &me) || me.Line < 1 {
				t.Fatalf("no line: %v", err)
			}
		})
	}
	// The error names the line and never quotes a value.
	_, err := jsonedit.Set([]byte("{\n  \"tok\": \"s3cr\",\n  \"tok\": \"x\"\n}"), "/a", []byte(`1`))
	if err == nil || !strings.Contains(err.Error(), "line 3") || strings.Contains(err.Error(), "s3cr") {
		t.Fatalf("error %v", err)
	}
}

func TestCheckCatchesForeignChange(t *testing.T) {
	before := []byte("{\n  \"keep\": {\"c\": 2},\n  \"own\": 3,\n  \"arr\": [1, 2]\n}\n")
	ok := func(after string, owned ...string) {
		t.Helper()
		if err := jsonedit.Check(before, []byte(after), owned); err != nil {
			t.Fatalf("Check refused %q: %v", after, err)
		}
	}
	bad := func(after string, owned ...string) {
		t.Helper()
		if err := jsonedit.Check(before, []byte(after), owned); !errors.Is(err, jsonedit.ErrInvariant) {
			t.Fatalf("Check accepted %q: %v", after, err)
		}
	}
	ok(string(before))
	ok("{\n  \"keep\": {\"c\": 2},\n  \"own\": [4],\n  \"arr\": [1, 2]\n}\n", "/own")
	ok("{\n  \"keep\": {\"c\": 2},\n  \"arr\": [1, 2]\n}\n", "/own")
	bad("{\n  \"keep\": {\"c\": 9},\n  \"own\": 4,\n  \"arr\": [1, 2]\n}\n", "/own")             // foreign value
	bad("{\n  \"own\": 3,\n  \"keep\": {\"c\": 2},\n  \"arr\": [1, 2]\n}\n", "/own")             // order
	bad("{\n  \"keep\": {\"c\":2},\n  \"own\": 4,\n  \"arr\": [1, 2]\n}\n", "/own")              // bytes outside, same value
	bad("{\n  \"keep\": {\"c\": 2},\n  \"own\": 3,\n  \"arr\": [1, 2]\n}\n\n", "/own")           // trailing bytes
	bad("\xef\xbb\xbf{\n  \"keep\": {\"c\": 2},\n  \"own\": 3,\n  \"arr\": [1, 2]\n}\n", "/own") // BOM added
	bad("{\n  \"keep\": {\"c\": 2},\n  \"own\": 3,\n  \"arr\": [1, 2],\n  \"x\": 1\n}\n", "/own")
	bad("{\n  \"keep\": {\"c\": 2},\n  \"own\": 3,\n  \"arr\": [1, 2, 3]\n}\n", "/own")
	ok("{\n  \"keep\": {\"c\": 2},\n  \"own\": 3,\n  \"arr\": [1, 2, 3]\n}\n",
		jsonedit.ElemPointer("/arr", jsonedit.ValueHash(json.Number("3"))))
	bad("{\n  \"keep\": {\"c\": 2},\n  \"own\": 3,\n  \"arr\": [1, 3]\n}\n",
		jsonedit.ElemPointer("/arr", jsonedit.ValueHash(json.Number("3"))))
	for _, after := range []string{`{"a":1,`, string(before) + "// c\n"} {
		if err := jsonedit.Check(before, []byte(after), []string{"/own"}); !errors.Is(err, jsonedit.ErrMalformed) {
			t.Fatalf("malformed after: %v", err)
		}
	}
}

func FuzzJSONEditInvariant(f *testing.F) {
	for _, name := range []string{"two-space.json", "four-space.json", "tab.json", "minified.json"} {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b, []byte(`{"command":"x","args":["-y"]}`), uint8(0))
		f.Add([]byte(crlf(string(b))), []byte(`[1,{"a":null}]`), uint8(1))
		f.Add(append([]byte("\xef\xbb\xbf"), b...), []byte(`"v"`), uint8(2))
	}
	for _, s := range []string{
		"", "{}", "{\n}", " {\"a\":[[1,[2]],{}]} ", "{\"ü\":{\"日本\":[]}}", "{\"a\":1}\r",
		"{\r\"a\"\r:\r1\r}", "{\"\":{\"\":0}}", "{\"a/b\":{\"~\":1e999}}", "\t{\"x\" :  [ ] , \"y\":{ } }\n\n",
		"{\"a\":1,\"a\":2}", "{\"a\":1,}", "{//\n}", "[1]",
		"{\"n\":[12345678901234567890,1.0,\"\\u00e9\\u2028\",{\"b\":1,\"a\":2}],\"x\":{\"y\":[[]]}}",
	} {
		f.Add([]byte(s), []byte(`{"k":[true]}`), uint8(3))
	}
	f.Fuzz(func(t *testing.T, doc, value []byte, pick uint8) {
		if len(doc) > 1<<16 {
			return
		}
		ptrs, err := pointers(doc)
		if err != nil {
			// The editors refuse what encoding/json's strict reading or
			// our duplicate/root rules refuse; nothing is written.
			if out, err := jsonedit.Set(doc, "/k", []byte(`1`)); !errors.Is(err, jsonedit.ErrMalformed) || out != nil {
				t.Fatalf("Set on malformed doc: %v", err)
			}
			if out, err := jsonedit.Delete(doc, "/k"); !errors.Is(err, jsonedit.ErrMalformed) || out != nil {
				t.Fatalf("Delete on malformed doc: %v", err)
			}
			return
		}
		if _, err := pointers([]byte(`{"v":` + string(value) + "\n}")); err != nil || !json.Valid(value) {
			value = []byte(`{"k":[true]}`)
		}
		before := decode(t, doc)
		want := valueOf(t, string(value))
		// Every member pointer, a fresh key under every object, and a
		// missing intermediate.
		targets := append([]string(nil), ptrs.members...)
		for _, p := range ptrs.objects {
			targets = append(targets, p+"/new~1key"+strconv.Itoa(int(pick)), p+"/n1/n2")
		}
		for i, ptr := range targets {
			if i > 40 {
				break
			}
			e, err := jsonedit.SetEdit(doc, ptr, value)
			if errors.Is(err, jsonedit.ErrUnchanged) {
				// Equal by ValueHash (1.0 == 1): the user's spelling stays.
				if raw, _, _ := jsonedit.Get(doc, ptr); jsonedit.ValueHash(valueOf(t, string(raw))) != jsonedit.ValueHash(want) {
					t.Fatalf("ErrUnchanged but different value at %s", ptr)
				}
				continue
			}
			if err != nil {
				t.Fatalf("Set %s: %v", ptr, err)
			}
			if err := jsonedit.Check(doc, e.Out, []string{ptr}); err != nil {
				t.Fatalf("Set %s output fails Check: %v", ptr, err)
			}
			checkSpan(t, doc, e)
			keptOutside(t, doc, e.Out, ptr, ptrs)
			mutated(t, doc, e.Out, ptr, e.Start, e.NewEnd)
			foreign(t, doc, e.Out, ptr, ptrs)
			// Independent oracle: decode, apply, compare.
			exp := deepCopy(before)
			setPath(exp, ptr, want)
			if got := decode(t, e.Out); !reflect.DeepEqual(got, exp) {
				t.Fatalf("Set %s: decoded %v, want %v", ptr, got, exp)
			}
			if e.Created != "" {
				back, err := jsonedit.Delete(e.Out, e.Created)
				if err != nil {
					t.Fatalf("Delete created %s: %v", e.Created, err)
				}
				if parentNonEmpty(doc, e.Created) && !bytes.Equal(back, doc) {
					t.Fatalf("insert+delete not exact:\n%q\n%q", doc, back)
				}
				if !reflect.DeepEqual(decode(t, back), before) {
					t.Fatal("insert+delete changed the value")
				}
			}
		}
		for i, ptr := range ptrs.members {
			if i > 40 {
				break
			}
			e, err := jsonedit.DeleteEdit(doc, ptr)
			if err != nil {
				t.Fatalf("Delete %s: %v", ptr, err)
			}
			if err := jsonedit.Check(doc, e.Out, []string{ptr}); err != nil {
				t.Fatalf("Delete %s output fails Check: %v", ptr, err)
			}
			checkSpan(t, doc, e)
			keptOutside(t, doc, e.Out, ptr, ptrs)
			exp := deepCopy(before)
			deletePath(exp, ptr)
			if got := decode(t, e.Out); !reflect.DeepEqual(got, exp) {
				t.Fatalf("Delete %s: decoded %v, want %v", ptr, got, exp)
			}
		}
		for i, ptr := range ptrs.arrays {
			if i > 20 {
				break
			}
			// The editor's tree hash agrees with ValueHash of each element.
			var elems []json.RawMessage
			if err := json.Unmarshal(rawAt(t, doc, ptr), &elems); err != nil {
				t.Fatal(err)
			}
			for k, el := range elems {
				if k > 10 {
					break
				}
				if _, ok, err := jsonedit.FindElem(doc, ptr, jsonedit.ValueHash(el)); !ok || err != nil {
					t.Fatalf("element %q of %s not found by ValueHash: %v", el, ptr, err)
				}
			}
			e, err := jsonedit.AppendElemEdit(doc, ptr, value)
			if err != nil {
				t.Fatalf("AppendElem %s: %v", ptr, err)
			}
			h := jsonedit.ValueHash(want)
			if err := jsonedit.Check(doc, e.Out, []string{jsonedit.ElemPointer(ptr, h)}); err != nil {
				t.Fatalf("AppendElem %s fails Check: %v", ptr, err)
			}
			checkSpan(t, doc, e)
			de, err := jsonedit.DeleteElemWrittenEdit(e.Out, ptr, h, e.Wrote)
			if err != nil {
				t.Fatalf("DeleteElem %s: %v", ptr, err)
			}
			back := de.Out
			if err := jsonedit.Check(e.Out, back, []string{jsonedit.ElemPointer(ptr, h)}); err != nil {
				t.Fatalf("DeleteElem %s fails Check: %v", ptr, err)
			}
			checkSpan(t, e.Out, de)
			mutated(t, e.Out, back, jsonedit.ElemPointer(ptr, h), de.Start, de.NewEnd)
			if !reflect.DeepEqual(decode(t, back), before) {
				t.Fatalf("append+delete changed the value at %s", ptr)
			}
			// Replace in place: the appended element becomes [value],
			// every other element and byte outside it stays.
			wrapped := append(append([]byte("["), value...), ']')
			re, err := jsonedit.ReplaceElemEdit(e.Out, ptr, h, e.Wrote, wrapped)
			if err != nil {
				t.Fatalf("ReplaceElem %s: %v", ptr, err)
			}
			h2 := jsonedit.ValueHash(valueOf(t, string(wrapped)))
			if err := jsonedit.Check(e.Out, re.Out, []string{jsonedit.ElemPointer(ptr, h), jsonedit.ElemPointer(ptr, h2)}); err != nil {
				t.Fatalf("ReplaceElem %s fails Check: %v", ptr, err)
			}
			checkSpan(t, e.Out, re)
			if err := jsonedit.Check(e.Out, re.Out, []string{jsonedit.ElemPointer(ptr, h)}); err == nil {
				t.Fatalf("ReplaceElem %s passes Check owning only the old element", ptr)
			}
			if i, ok, err := jsonedit.FindElemWritten(re.Out, ptr, h2, re.Wrote); !ok || err != nil {
				t.Fatalf("replaced element of %s not found: %d %v", ptr, i, err)
			}
		}
	})
}

// mutated is the refusal side of the invariant: one space inserted outside
// the edited span (before the root or after it, where it keeps the
// document valid) must make Check fail.
func mutated(t *testing.T, before, after []byte, owned string, start, newEnd int) {
	t.Helper()
	i := bytes.IndexByte(after, '{')
	j := bytes.LastIndexByte(after, '}')
	if i < 0 {
		return
	}
	for _, at := range []int{i, j + 1} {
		if at >= start && at <= newEnd {
			continue // inside the edit (a created root)
		}
		m := append(append(append([]byte(nil), after[:at]...), ' '), after[at:]...)
		if err := jsonedit.Check(before, m, []string{owned}); !errors.Is(err, jsonedit.ErrInvariant) {
			t.Fatalf("Check accepted a space at %d outside the edit: %v", at, err)
		}
	}
}

// foreign changes one member unrelated to ptr after the edit: Check must
// refuse the result.
func foreign(t *testing.T, before, after []byte, ptr string, ps ptrSet) {
	t.Helper()
	for _, q := range ps.members {
		if q == ptr || strings.HasPrefix(ptr, q+"/") || strings.HasPrefix(q, ptr+"/") {
			continue
		}
		m, err := jsonedit.Set(after, q, []byte(`["mutated",0.5]`))
		if errors.Is(err, jsonedit.ErrUnchanged) {
			m, err = jsonedit.Set(after, q, []byte(`"other"`))
		}
		if err != nil {
			t.Fatalf("mutating %s: %v", q, err)
		}
		if err := jsonedit.Check(before, m, []string{ptr}); !errors.Is(err, jsonedit.ErrInvariant) {
			t.Fatalf("Check accepted a change of %s while owning %s: %v", q, ptr, err)
		}
		return
	}
}

// keptOutside is a byte oracle independent of the editor: every member
// not on ptr's path keeps its exact value bytes (json.RawMessage holds
// them verbatim) and its place in the key order, and the bytes around the
// root object are unchanged.
func keptOutside(t *testing.T, doc, out []byte, ptr string, before ptrSet) {
	t.Helper()
	related := func(q string) bool {
		return q == ptr || strings.HasPrefix(ptr, q+"/") || strings.HasPrefix(q, ptr+"/")
	}
	after, err := pointers(out)
	if err != nil {
		t.Fatalf("output: %v", err)
	}
	var ob, oa []string
	for _, q := range before.members {
		if !related(q) {
			ob = append(ob, q)
		}
	}
	for _, q := range after.members {
		if !related(q) {
			oa = append(oa, q)
		}
	}
	if !reflect.DeepEqual(ob, oa) {
		t.Fatalf("members or their order changed: %q -> %q", ob, oa)
	}
	for i, q := range ob {
		if i > 40 {
			break
		}
		if rb, ra := rawAt(t, doc, q), rawAt(t, out, q); !bytes.Equal(rb, ra) {
			t.Fatalf("bytes of %s changed: %q -> %q", q, rb, ra)
		}
	}
	if i := bytes.IndexByte(doc, '{'); i >= 0 {
		j := bytes.LastIndexByte(doc, '}')
		if !bytes.HasPrefix(out, doc[:i+1]) || !bytes.HasSuffix(out, doc[j:]) {
			t.Fatal("bytes around the root changed")
		}
	}
}

// rawAt returns the exact bytes of the member at ptr via json.RawMessage.
func rawAt(t *testing.T, doc []byte, ptr string) []byte {
	t.Helper()
	raw := json.RawMessage(bytes.TrimPrefix(doc, []byte("\xef\xbb\xbf")))
	for _, k := range tokens(ptr) {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("rawAt %s: %v", ptr, err)
		}
		raw = m[k]
	}
	return raw
}

func utfOK(b []byte) bool { return strings.ToValidUTF8(string(b), "\x00") == string(b) }

func checkSpan(t *testing.T, doc []byte, e jsonedit.Edit) {
	t.Helper()
	if e.Start < 0 || e.Start > e.OldEnd || e.OldEnd > len(doc) || e.NewEnd < e.Start || e.NewEnd > len(e.Out) ||
		len(doc)-e.OldEnd != len(e.Out)-e.NewEnd ||
		!bytes.Equal(e.Out[:e.Start], doc[:e.Start]) || !bytes.Equal(e.Out[e.NewEnd:], doc[e.OldEnd:]) {
		t.Fatalf("bad span %d %d %d", e.Start, e.OldEnd, e.NewEnd)
	}
}

// ptrSet lists the pointers of a document, found with encoding/json only.
type ptrSet struct{ members, objects, arrays []string }

// pointers walks doc with the standard decoder (not the editor) and
// refuses what the editor must refuse: a non-object root, duplicate keys,
// invalid UTF-8, anything encoding/json rejects.
func pointers(doc []byte) (ptrSet, error) {
	var ps ptrSet
	body := bytes.TrimPrefix(doc, []byte("\xef\xbb\xbf"))
	if !utfOK(body) {
		return ps, errors.New("utf8")
	}
	if len(bytes.Trim(body, " \t\r\n")) == 0 {
		ps.objects = []string{""}
		return ps, nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var walk func(ptr string, depth int) error
	walk = func(ptr string, depth int) error {
		if depth > 200 {
			return errors.New("deep")
		}
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch d {
		case '{':
			ps.objects = append(ps.objects, ptr)
			seen := map[string]bool{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return err
				}
				k := kt.(string)
				if seen[k] {
					return errors.New("dup")
				}
				seen[k] = true
				p := ptr + "/" + strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
				ps.members = append(ps.members, p)
				if err := walk(p, depth+1); err != nil {
					return err
				}
			}
		case '[':
			ps.arrays = append(ps.arrays, ptr)
			for dec.More() {
				if err := walk(ptr+"/-", depth+1); err != nil {
					return err
				}
			}
		}
		_, err = dec.Token()
		return err
	}
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return ps, errors.New("root")
	}
	ps.objects = append(ps.objects, "")
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return ps, err
		}
		k := kt.(string)
		if seen[k] {
			return ps, errors.New("dup")
		}
		seen[k] = true
		p := "/" + strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
		ps.members = append(ps.members, p)
		if err := walk(p, 1); err != nil {
			return ps, err
		}
	}
	if _, err := dec.Token(); err != nil {
		return ps, err
	}
	if _, err := dec.Token(); err == nil || dec.InputOffset() != int64(len(body)) && len(bytes.Trim(body[dec.InputOffset():], " \t\r\n")) > 0 {
		return ps, errors.New("trailing")
	}
	// Pointers through arrays ("/-") are not editable member paths.
	keep := func(in []string) []string {
		var out []string
		for _, p := range in {
			if !strings.Contains(p+"/", "/-/") {
				out = append(out, p)
			}
		}
		return out
	}
	ps.members, ps.objects, ps.arrays = keep(ps.members), keep(ps.objects), keep(ps.arrays)
	return ps, nil
}

func tokens(ptr string) []string {
	if ptr == "" {
		return nil
	}
	parts := strings.Split(ptr[1:], "/")
	for i, p := range parts {
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
	}
	return parts
}

func setPath(root any, ptr string, v any) {
	m := root.(map[string]any)
	toks := tokens(ptr)
	for _, k := range toks[:len(toks)-1] {
		next, ok := m[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[k] = next
		}
		m = next
	}
	m[toks[len(toks)-1]] = v
}

func deletePath(root any, ptr string) {
	m := root.(map[string]any)
	toks := tokens(ptr)
	for _, k := range toks[:len(toks)-1] {
		m = m[k].(map[string]any)
	}
	delete(m, toks[len(toks)-1])
}

// parentNonEmpty reports whether the object that receives ptr's first
// missing member already had members in doc (an insert into an empty
// object may reformat its inside, so only then is the round trip exact).
func parentNonEmpty(doc []byte, ptr string) bool {
	toks := tokens(ptr)
	var v map[string]any
	ok := true
	if body := bytes.TrimPrefix(doc, []byte("\xef\xbb\xbf")); len(bytes.TrimSpace(body)) > 0 {
		ok = json.Unmarshal(body, &v) == nil
	}
	for _, k := range toks[:len(toks)-1] {
		if !ok {
			return false
		}
		v, ok = v[k].(map[string]any)
	}
	return ok && len(v) > 0
}

func deepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = deepCopy(e)
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, e := range x {
			s[i] = deepCopy(e)
		}
		return s
	}
	return v
}

func TestLargeDocLinear(t *testing.T) {
	if os.Getenv("CAIRN_PERF") != "1" {
		t.Skip("set CAIRN_PERF=1 to run timed tests")
	}
	if raceEnabled {
		t.Skip("timed test skipped under -race")
	}
	var b strings.Builder
	b.WriteString("{\n  \"projects\": {\n")
	for i := 0; b.Len() < 8<<20-4096; i++ {
		if i > 0 {
			b.WriteString(",\n")
		}
		b.WriteString(`    "/p/` + strconv.Itoa(i) + `": {"history": [{"display": "some text here", "pastedContents": {}}], "allowedTools": [], "n": ` + strconv.Itoa(i) + `}`)
	}
	b.WriteString("\n  },\n  \"mcpServers\": {}\n}\n")
	doc := []byte(b.String())
	start := time.Now()
	out, err := jsonedit.Set(doc, "/mcpServers/beta", []byte(`{"type":"stdio","command":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	set := time.Since(start)
	start = time.Now()
	if _, err := jsonedit.Delete(out, "/mcpServers/beta"); err != nil {
		t.Fatal(err)
	}
	del := time.Since(start)
	if set > time.Second || del > time.Second {
		t.Fatalf("8 MiB edit too slow: set %v, delete %v (limit 1 s)", set, del)
	}
	t.Logf("%d bytes: set %v, delete %v", len(doc), set, del)
}

// Review F1: PruneEmpty removes only the chain the insert created.
func TestPruneEmptyKeepsUserSiblings(t *testing.T) {
	doc := []byte("{\n  \"model\": \"x\"\n}\n")
	ours := []byte(`{"hooks":[{"type":"command","command":"true"}]}`)
	h := jsonedit.ValueHash(valueOf(t, string(ours)))
	e, err := jsonedit.AppendElemEdit(doc, "/hooks/Stop", ours)
	if err != nil || e.Created != "/hooks" {
		t.Fatalf("%v %q", err, e.Created)
	}
	// The user adds an empty PreToolUse list beside ours.
	user, err := jsonedit.Set(e.Out, "/hooks/PreToolUse", []byte(`[]`))
	if err != nil {
		t.Fatal(err)
	}
	gone, err := jsonedit.DeleteElem(user, "/hooks/Stop", h)
	if err != nil {
		t.Fatal(err)
	}
	out, err := jsonedit.PruneEmpty(gone, e.Created, "/hooks/Stop")
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"model\": \"x\",\n  \"hooks\": {\n    \"PreToolUse\": []\n  }\n}\n"
	if string(out) != want {
		t.Fatalf("got\n%s", out)
	}
	// Nothing of ours left: unchanged.
	if _, err := jsonedit.PruneEmpty(out, e.Created, "/hooks/Stop"); !errors.Is(err, jsonedit.ErrUnchanged) {
		t.Fatalf("second prune: %v", err)
	}
	// Without the user's sibling the whole created chain goes.
	plain, _ := jsonedit.DeleteElem(e.Out, "/hooks/Stop", h)
	if back, err := jsonedit.PruneEmpty(plain, e.Created, "/hooks/Stop"); err != nil || !bytes.Equal(back, doc) {
		t.Fatalf("%v\n%s", err, back)
	}
	// A user value inside the leaf keeps everything.
	other, _ := jsonedit.AppendElem(plain, "/hooks/Stop", []byte(`{"user":1}`))
	if _, err := jsonedit.PruneEmpty(other, e.Created, "/hooks/Stop"); !errors.Is(err, jsonedit.ErrUnchanged) {
		t.Fatalf("user element: %v", err)
	}
	if _, err := jsonedit.PruneEmpty(plain, "/hooks", "/other"); !errors.Is(err, jsonedit.ErrPointer) {
		t.Fatalf("leaf not below created: %v", err)
	}
}

// Review F2: hashes of ordinary values are what Task 3 recorded; numbers
// beyond float64 precision hash by exact value.
func TestValueHashStableAndExact(t *testing.T) {
	for i, c := range []struct {
		v    any
		want string
	}{
		{map[string]any{"type": "stdio", "command": "npx", "args": []any{"-y", "srv"}, "env": map[string]any{"A": "1"}},
			"83a7b129da47085f4d606d91396e6b015c6eb2ce93235699a50e3cf72ff6f1a3"},
		{json.RawMessage(`{"n":1e2,"f":1.5,"g":0.1,"i":-7,"s":"é<&>","z":1.0,"big":1e21,"neg":-0.0,"e":2.5e-8}`),
			"bcbd8a84ecc141a3d875a29adb5eb5bf788deb1335cec8134b3eaf990ec9ae0f"},
		{nil, "74234e98afe7498fb5daf1f36ac2d78acc339464f950703b8c019892f982b90b"},
		{3.25, "930f3f2c94c89e836cd5b64d0f5f8e4979142d8cd768dd5986b161404b2a7c73"},
		{int64(42), "73475cb40a568e8da8a045ced110137e159f890ac4da883b6b17dc651b3a8049"},
		{"<a&b>", "6d85c008467ec95ee7aeaeffdb47286365804935d1113218a712f74946b83a14"},
		{[]any{true, false, nil, 1.0, float64(1e300)}, "1a56be3e4e0e82a09981b54458cf1d91dbea820d1bcbf675359cf379646f11f1"},
		{json.RawMessage(`[9007199254740993, 123456789012345678, 1.7976931348623157e308, 5e-324]`),
			"d4bf12f0aef57a9205f581c29b6d4506b15ed56376129ee823765c42e851ff4d"},
	} {
		if got := jsonedit.ValueHash(c.v); got != c.want {
			t.Errorf("input %d: hash %s, want %s", i, got, c.want)
		}
	}
	h := func(s string) string { return jsonedit.ValueHash(json.RawMessage(s)) }
	for _, same := range [][2]string{{"1", "1.0"}, {"100", "1e2"}, {"12345678901234567890", "1.2345678901234567890e19"},
		{"0.1", "1e-1"}, {"1e999", "10e998"}, {"9007199254740993", "9007199254740993.0"}} {
		if h(same[0]) != h(same[1]) {
			t.Errorf("%s and %s hash differently", same[0], same[1])
		}
	}
	for _, diff := range [][2]string{{"12345678901234567890", "12345678901234567891"},
		{"1.00000000000000000001", "1"}, {"1e999", "1e998"}, {"0.1", "0.10000000000000001"}} {
		if h(diff[0]) == h(diff[1]) {
			t.Errorf("%s and %s share a hash", diff[0], diff[1])
		}
	}

	doc := []byte(`{"id":12345678901234567890,"list":[12345678901234567890]}`)
	out, err := jsonedit.Set(doc, "/id", []byte(`12345678901234567891`))
	if err != nil || string(out) != `{"id":12345678901234567891,"list":[12345678901234567890]}` {
		t.Fatalf("Set big number: %v %s", err, out)
	}
	if _, err := jsonedit.DeleteElem(doc, "/list", h("12345678901234567891")); !errors.Is(err, jsonedit.ErrNotFound) {
		t.Fatalf("wrong hash removed an element: %v", err)
	}
}

// Review F5: the root cannot be owned (an empty inventory key fails closed).
func TestCheckRefusesRootOwner(t *testing.T) {
	if err := jsonedit.Check([]byte(`{"a":1}`), []byte(`{"a":2}`), []string{""}); !errors.Is(err, jsonedit.ErrPointer) {
		t.Fatalf("%v", err)
	}
}

// Review F6: of equal elements, the one with the bytes cairn wrote is ours.
func TestFindElemPrefersWrittenBytes(t *testing.T) {
	doc := []byte(`{"h":[]}`)
	e, err := jsonedit.AppendElemEdit(doc, "/h", []byte(`{"a":1,"b":2}`))
	if err != nil || string(e.Wrote) != `{"a":1,"b":2}` {
		t.Fatalf("%v %q", err, e.Wrote)
	}
	h := jsonedit.ValueHash(valueOf(t, `{"a":1,"b":2}`))
	user, err := jsonedit.AppendElem(e.Out, "/h", []byte(`{"b":2,"a":1}`)) // equal value, the user's copy
	if err != nil {
		t.Fatal(err)
	}
	if i, ok, _ := jsonedit.FindElemWritten(user, "/h", h, e.Wrote); !ok || i != 0 {
		t.Fatalf("FindElemWritten %d %v", i, ok)
	}
	if i, ok, _ := jsonedit.FindElem(user, "/h", h); !ok || i != 1 {
		t.Fatalf("FindElem %d %v", i, ok)
	}
	out, err := jsonedit.DeleteElemWritten(user, "/h", h, e.Wrote)
	if err != nil || string(out) != `{"h":[{"b":2,"a":1}]}` {
		t.Fatalf("%v %s", err, out)
	}
	// Set records the value bytes as written.
	se, _ := jsonedit.SetEdit([]byte("{\n  \"x\": 1\n}"), "/m/k", []byte(`{"c":[1]}`))
	if string(se.Wrote) != "{\n      \"c\": [\n        1\n      ]\n    }" {
		t.Fatalf("Wrote %q", se.Wrote)
	}
}

// Review F7: too deep nesting is reported as such.
func TestDeepNestingMessage(t *testing.T) {
	doc := `{"a":` + strings.Repeat("[", 10001) + strings.Repeat("]", 10001) + `}`
	_, err := jsonedit.Set([]byte(doc), "/b", []byte(`1`))
	if !errors.Is(err, jsonedit.ErrMalformed) || !strings.Contains(err.Error(), "nested too deeply") {
		t.Fatalf("%v", err)
	}
	ok := `{"a":` + strings.Repeat("[", 9990) + strings.Repeat("]", 9990) + `}`
	if _, err := jsonedit.Set([]byte(ok), "/b", []byte(`1`)); err != nil {
		t.Fatalf("9990 levels: %v", err)
	}
}

// Review F4: element edits in a huge array hash each element at most once.
func TestHugeArrayElemEdit(t *testing.T) {
	if os.Getenv("CAIRN_PERF") != "1" {
		t.Skip("set CAIRN_PERF=1 to run timed tests")
	}
	if raceEnabled {
		t.Skip("timed test skipped under -race")
	}
	var b strings.Builder
	b.WriteString(`{"a":[`)
	for i := 0; b.Len() < 8<<20-16; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('1')
	}
	b.WriteString("]}")
	doc := []byte(b.String())
	start := time.Now()
	out, err := jsonedit.AppendElem(doc, "/a", []byte(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	app := time.Since(start)
	start = time.Now()
	if _, err := jsonedit.DeleteElem(out, "/a", jsonedit.ValueHash(valueOf(t, `{"x":1}`))); err != nil {
		t.Fatal(err)
	}
	del := time.Since(start)
	if app > 5*time.Second || del > 5*time.Second {
		t.Fatalf("4M-element array: append %v, delete %v (limit 5 s)", app, del)
	}
	t.Logf("%d bytes: append %v, delete %v", len(doc), app, del)
}

// The tree hash and CanonicalJSON agree on every value of the fixtures.
func TestTreeHashMatchesCanonicalJSON(t *testing.T) {
	for _, s := range []string{`[1, 1.0, 1e2, 12345678901234567890, -0.0, 0.1, "aé\"\\", " ", "<&>", {"b":1,"a":[{}]}, null, true]`} {
		doc := []byte(`{"a":` + s + `}`)
		var elems []json.RawMessage
		_ = json.Unmarshal([]byte(s), &elems)
		for _, el := range elems {
			h := jsonedit.ValueHash(el)
			out, err := jsonedit.AppendElem(doc, "/a", el)
			if err != nil {
				t.Fatal(err)
			}
			if i, ok, _ := jsonedit.FindElem(out, "/a", h); !ok || i < 0 {
				t.Fatalf("element %s not found by its ValueHash", el)
			}
		}
	}
}

func TestReplaceElemInPlace(t *testing.T) {
	doc := []byte("{\n  \"hooks\": {\n    \"Stop\": [\n      {\"a\": 1},\n      {\"mine\": 1},\n      {\"z\": 3}\n    ]\n  },\n  \"x\": 1\n}\n")
	old := jsonedit.ValueHash(json.RawMessage(`{"mine":1}`))
	e, err := jsonedit.ReplaceElemEdit(doc, "/hooks/Stop", old, nil, []byte(`{"mine":2}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"hooks\": {\n    \"Stop\": [\n      {\"a\": 1},\n      {\n        \"mine\": 2\n      },\n      {\"z\": 3}\n    ]\n  },\n  \"x\": 1\n}\n"
	if string(e.Out) != want {
		t.Fatalf("got\n%s", e.Out)
	}
	if string(e.Wrote) != "{\n        \"mine\": 2\n      }" {
		t.Fatalf("wrote %q", e.Wrote)
	}
	if _, err := jsonedit.ReplaceElemEdit(doc, "/hooks/Stop", jsonedit.ValueHash(json.RawMessage(`{"no":1}`)), nil, []byte(`{}`)); !errors.Is(err, jsonedit.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := jsonedit.ReplaceElemEdit(doc, "/hooks/Stop", old, nil, []byte(`{"mine":1}`)); !errors.Is(err, jsonedit.ErrUnchanged) {
		t.Fatalf("same: %v", err)
	}
	// Owning only the old element never licenses another element's change.
	if err := jsonedit.Check(doc, []byte(strings.Replace(string(doc), `{"a": 1}`, `{"a": 9}`, 1)), []string{jsonedit.ElemPointer("/hooks/Stop", old)}); !errors.Is(err, jsonedit.ErrInvariant) {
		t.Fatalf("other element changed: %v", err)
	}
}
