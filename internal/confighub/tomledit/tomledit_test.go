package tomledit_test

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/mrqwer/cairn/internal/confighub/tomledit"
)

func fixture(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

const bomS = "\xef\xbb\xbf"

// decode is the independent oracle: go-toml into a generic map (BOM
// removed, as go-toml does not read one).
func decode(t testing.TB, b []byte) map[string]any {
	t.Helper()
	m, err := decodeErr(b)
	if err != nil {
		t.Fatalf("output does not decode: %v\n%q", err, b)
	}
	return m
}

func decodeErr(b []byte) (map[string]any, error) {
	var m map[string]any
	if err := toml.Unmarshal(bytes.TrimPrefix(b, []byte(bomS)), &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func lookup(m map[string]any, segs []string) (any, bool) {
	var cur any = m
	for _, s := range segs {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = mm[s]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func mustSet(t *testing.T, doc, path, body string) string {
	t.Helper()
	out, err := tomledit.SetTable([]byte(doc), path, []byte(body))
	if err != nil {
		t.Fatalf("SetTable %s: %v", path, err)
	}
	if err := tomledit.Check([]byte(doc), out, []string{path}); err != nil {
		t.Fatalf("Check %s: %v", path, err)
	}
	return string(out)
}

func TestSetTableReplaceAppendKeepsComments(t *testing.T) {
	doc := "# head\nmodel = \"m\" # why\n\n[a]\nx = 1 # keep?\n# inner note\ny = 2\n\n# about b\n[b]\nz = 3\n"
	// Replace: header line kept, body replaced, the comment directly above
	// [b] stays with [b].
	got := mustSet(t, doc, "a", "x = 10\n")
	want := "# head\nmodel = \"m\" # why\n\n[a]\nx = 10\n\n# about b\n[b]\nz = 3\n"
	if got != want {
		t.Fatalf("replace:\n%q\nwant\n%q", got, want)
	}
	// Append at the end after one blank line.
	got = mustSet(t, doc, "c.d", "k = \"v\"\n")
	if got != doc+"\n[c.d]\nk = \"v\"\n" {
		t.Fatalf("append:\n%q", got)
	}
	// A document without a final newline, and one ending in a blank line.
	if got := mustSet(t, "a = 1", "t", "k = 1\n"); got != "a = 1\n\n[t]\nk = 1\n" {
		t.Fatalf("no final newline: %q", got)
	}
	if got := mustSet(t, "a = 1\n\n", "t", "k = 1"); got != "a = 1\n\n[t]\nk = 1\n" {
		t.Fatalf("blank end: %q", got)
	}
	if got := mustSet(t, "", "t", "k = 1\n"); got != "[t]\nk = 1\n" {
		t.Fatalf("empty doc: %q", got)
	}
	// GetTable: the run, without the comment block above the next header.
	span, ok, err := tomledit.GetTable([]byte(doc), "a")
	if err != nil || !ok || string(span) != "[a]\nx = 1 # keep?\n# inner note\ny = 2\n\n" {
		t.Fatalf("GetTable: %q %v %v", span, ok, err)
	}
	// Delete: the comment above [b] and the head comment stay.
	out, err := tomledit.DeleteTable([]byte(doc), "a")
	if err != nil || string(out) != "# head\nmodel = \"m\" # why\n\n# about b\n[b]\nz = 3\n" {
		t.Fatalf("delete: %q %v", out, err)
	}
	// A trailing comment at EOF set apart by a blank line is not the run's.
	tail := "[a]\nx = 1\n\n[t]\ny = 1\n# t's own\n\n# file trailer\n"
	out, err = tomledit.DeleteTable([]byte(tail), "t")
	if err != nil || string(out) != "[a]\nx = 1\n\n# file trailer\n" {
		t.Fatalf("delete before trailer: %q %v", out, err)
	}
	if _, err := tomledit.DeleteTable([]byte(doc), "nope"); !errors.Is(err, tomledit.ErrNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestSetUnchangedAndInsertDeleteExact(t *testing.T) {
	doc := "a = 1\n\n[t]\nk = 1.0 # spelled my way\nl = [1, 2]\n"
	// Equal by value (1.0 == 1 under the shared hash): the user's
	// spelling stays and the edit is a no-op.
	out, err := tomledit.SetTable([]byte(doc), "t", []byte("k = 1\nl = [1,2]\n"))
	if !errors.Is(err, tomledit.ErrUnchanged) || string(out) != doc {
		t.Fatalf("unchanged: %v %q", err, out)
	}
	out, err = tomledit.SetTopKey([]byte(doc), "a", []byte("1"))
	if !errors.Is(err, tomledit.ErrUnchanged) || string(out) != doc {
		t.Fatalf("unchanged key: %v %q", err, out)
	}
	for _, d := range []string{"", "a = 1", "a = 1\n", "a = 1\n\n", "# c", "[x]\ny = 1", bomS + "a = 1\r\n", "\n"} {
		e, err := tomledit.SetTableEdit([]byte(d), "new.t", []byte("k = 1\n"))
		if err != nil || !e.Created {
			t.Fatalf("%q: %v %+v", d, err, e)
		}
		back, err := tomledit.DeleteTableEdit(e.Out, "new.t", e.Sep)
		if err != nil || string(back.Out) != d {
			t.Fatalf("insert+delete table not exact for %q: %q %v", d, back.Out, err)
		}
		k, err := tomledit.SetTopKeyEdit([]byte(d), "nk", []byte(`"v"`))
		if err != nil || !k.Created {
			t.Fatalf("%q key: %v", d, err)
		}
		back, err = tomledit.DeleteTopKeyEdit(k.Out, "nk", k.Sep)
		if err != nil || string(back.Out) != d {
			t.Fatalf("insert+delete key not exact for %q: %q %v", d, back.Out, err)
		}
	}
}

func TestSubTablesMoveWithTable(t *testing.T) {
	doc := fixture(t, "codex.toml")
	span, ok, err := tomledit.GetTable([]byte(doc), "mcp_servers.sample")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if !strings.Contains(string(span), "[mcp_servers.sample.env]\nLOG = \"warn\"\n") || strings.Contains(string(span), "handmade") ||
		strings.Contains(string(span), "user's own server") {
		t.Fatalf("run: %q", span)
	}
	out := mustSet(t, doc, "mcp_servers.sample", "command = \"other\"\nenv = { LOG = \"debug\" }\n")
	if strings.Contains(out, "[mcp_servers.sample.env]") || !strings.Contains(out, "# user's own server, edited by hand\n[mcp_servers.handmade]") {
		t.Fatalf("sub-table not replaced with the table:\n%s", out)
	}
	m := decode(t, []byte(out))
	if v, _ := lookup(m, []string{"mcp_servers", "sample", "env", "LOG"}); v != "debug" {
		t.Fatalf("value: %v", v)
	}
	del, err := tomledit.DeleteTable([]byte(doc), "mcp_servers.sample")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(del), "sample") || !strings.Contains(string(del), "[mcp_servers.handmade]") {
		t.Fatalf("delete:\n%s", del)
	}
	if err := tomledit.Check([]byte(doc), del, []string{"mcp_servers.sample"}); err != nil {
		t.Fatal(err)
	}
}

func TestTopKeyBeforeFirstHeader(t *testing.T) {
	doc := fixture(t, "codex.toml")
	// Inserted after the last top-level key, before the first header.
	out, err := tomledit.SetTopKey([]byte(doc), "sandbox_mode", []byte(`"workspace-write"`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "future_flag = { enabled = true, level = 3 }\nsandbox_mode = \"workspace-write\"\n\n[mcp_servers.sample]") {
		t.Fatalf("insert:\n%s", out)
	}
	// Replaced in place: key spelling and trailing comment kept.
	out, err = tomledit.SetTopKey([]byte(doc), "model_reasoning_effort", []byte(`"high"`))
	if err != nil || !strings.Contains(string(out), "model_reasoning_effort = \"high\" # tuned by hand\n") {
		t.Fatalf("replace: %v\n%s", err, out)
	}
	if err := tomledit.Check([]byte(doc), out, []string{"model_reasoning_effort"}); err != nil {
		t.Fatal(err)
	}
	// No top-level key yet: before the comment block of the first header.
	got, err := tomledit.SetTopKey([]byte("# my hub\n[a]\nx = 1\n"), "version", []byte("1"))
	if err != nil || string(got) != "version = 1\n# my hub\n[a]\nx = 1\n" {
		t.Fatalf("no keys: %q %v", got, err)
	}
	// Deleted with its line only.
	got, err = tomledit.DeleteTopKey([]byte("a = 1 # c\nb = 2\n[t]\n"), "a")
	if err != nil || string(got) != "b = 2\n[t]\n" {
		t.Fatalf("delete: %q %v", got, err)
	}
	// A key inside a table: DeleteKey/SetKey (hub settings).
	hub := fixture(t, "hub.toml")
	got, err = tomledit.DeleteKey([]byte(hub), "setting.codex", "model_reasoning_effort")
	if err != nil || string(got) != strings.Replace(hub, "model_reasoning_effort = \"high\"\n", "", 1) {
		t.Fatalf("DeleteKey: %v\n%s", err, got)
	}
	got, err = tomledit.SetKey([]byte(hub), "setting.codex", "model", []byte(`"x"`))
	if err != nil || !strings.HasSuffix(string(got), "model_reasoning_effort = \"high\"\nmodel = \"x\"\n") {
		t.Fatalf("SetKey: %v\n%s", err, got)
	}
	if err := tomledit.Check([]byte(hub), got, []string{"setting.codex.model"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tomledit.SetTopKey([]byte(doc), "a.b", []byte("1")); !errors.Is(err, tomledit.ErrPath) {
		t.Fatalf("dotted key: %v", err)
	}
	for _, bad := range []string{"", "1 2", "1 # c", "[1", "x", "1\nz = 2"} {
		if _, err := tomledit.SetTopKey([]byte(doc), "k", []byte(bad)); !errors.Is(err, tomledit.ErrValue) {
			t.Fatalf("value %q: %v", bad, err)
		}
	}
}

func TestMultilineValuesSpanned(t *testing.T) {
	doc := fixture(t, "codex.toml")
	out, err := tomledit.DeleteTopKey([]byte(doc), "notify")
	if err != nil || strings.Contains(string(out), "notify") || strings.Contains(string(out), "\"codex\",") {
		t.Fatalf("multi-line array: %v\n%s", err, out)
	}
	out, err = tomledit.DeleteTopKey([]byte(doc), "instructions")
	if err != nil || strings.Contains(string(out), "Be brief") {
		t.Fatalf("multi-line string: %v\n%s", err, out)
	}
	out, err = tomledit.SetTopKey([]byte(doc), "instructions", []byte("'''\nnew [x]\n= text\n'''"))
	if err != nil {
		t.Fatal(err)
	}
	if v := decode(t, out)["instructions"]; v != "new [x]\n= text\n" {
		t.Fatalf("value %q", v)
	}
	// A multi-line string whose lines look like headers and keys is not
	// read as a header.
	tricky := "s = \"\"\"\n[a]\nk = 1\n\"\"\"\n[a]\nk = 2\n"
	span, ok, err := tomledit.GetTable([]byte(tricky), "a")
	if err != nil || !ok || string(span) != "[a]\nk = 2\n" {
		t.Fatalf("tricky: %q %v %v", span, ok, err)
	}
	// A multi-line string in a body keeps its LF in a CRLF document.
	body := "s = \"\"\"\nline\n\"\"\"\n"
	out, err = tomledit.SetTable([]byte(crlf("a = 1\n")), "t", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := lookup(decode(t, out), []string{"t", "s"}); v != "line\n" {
		t.Fatalf("CRLF body value %q in %q", v, out)
	}
}

func TestTOMLInlineOrDottedTableNotSurgical(t *testing.T) {
	cases := []struct {
		name, doc, path string
		line            int
	}{
		{"inline", "a = 1\nmcp_servers = { sample = { command = \"x\" } }\n", "mcp_servers.sample", 2},
		{"inline in table", "[mcp_servers]\nsample = { command = \"x\" }\n", "mcp_servers.sample", 2},
		{"dotted root", "x = 1\nmcp_servers.sample.command = \"x\"\n", "mcp_servers.sample", 2},
		{"dotted in parent", "[mcp_servers]\nsample.command = \"x\"\n", "mcp_servers.sample", 2},
		{"array of tables", "[[mcp_servers]]\nname = \"x\"\n", "mcp_servers.sample", 1},
		{"array of tables itself", "\n[[t]]\nname = \"x\"\n", "t", 2},
		{"split run", "[t]\na = 1\n[o]\nb = 2\n[t.sub]\nc = 3\n", "t", 5},
		{"sub-table before header", "[t.sub]\nc = 3\n[o]\n[t]\na = 1\n", "t", 1},
		{"only sub-tables", "[t.sub]\nc = 3\n", "t", 1},
	}
	for _, c := range cases {
		check := func(op string, err error) {
			var ns *tomledit.NotSurgical
			if !errors.As(err, &ns) || ns.Line != c.line || !errors.Is(err, tomledit.ErrNotSurgical) {
				t.Fatalf("%s %s: %v", c.name, op, err)
			}
			if want := "cannot edit surgically (line " + strconv.Itoa(c.line) + ")"; err.Error() != want {
				t.Fatalf("%s: message %q", c.name, err.Error())
			}
		}
		out, err := tomledit.SetTable([]byte(c.doc), c.path, []byte("k = 1\n"))
		check("set", err)
		if out != nil {
			t.Fatalf("%s: output on refusal", c.name)
		}
		_, err = tomledit.DeleteTable([]byte(c.doc), c.path)
		check("delete", err)
		_, _, err = tomledit.GetTable([]byte(c.doc), c.path)
		check("get", err)
	}
	// A top-level key that is a table, or defined by dotted keys.
	for _, d := range []string{"[k]\nx = 1\n", "k.x = 1\n", "[k.x]\n"} {
		var ns *tomledit.NotSurgical
		if _, err := tomledit.SetTopKey([]byte(d), "k", []byte("1")); !errors.As(err, &ns) {
			t.Fatalf("%q: %v", d, err)
		}
	}
}

func TestCodexUnknownKeysAndTrustTablesUntouched(t *testing.T) {
	doc := fixture(t, "codex.toml")
	keep := []string{
		"[projects.\"/x\"]\ntrust_level = \"trusted\"\n",
		"[projects.'/y/with.dot']\ntrust_level = \"untrusted\"\n",
		"[hooks.state]\nseen = 1700000000\nlast = 1979-05-27T07:32:00Z\n",
		"future_flag = { enabled = true, level = 3 }\n",
		"[[profiles.fast.tools]]\nname = \"a\"\n",
		"url = \"https://mcp.example.com/mcp\"   # keep this comment\n",
	}
	steps := []func(d []byte) ([]byte, error){
		func(d []byte) ([]byte, error) {
			return tomledit.SetTable(d, `mcp_servers."new.server"`, []byte("command = \"n\"\n"))
		},
		func(d []byte) ([]byte, error) {
			return tomledit.SetTable(d, "mcp_servers.sample", []byte("command = \"s2\"\n"))
		},
		func(d []byte) ([]byte, error) { return tomledit.SetTopKey(d, "model", []byte(`"o3"`)) },
		func(d []byte) ([]byte, error) { return tomledit.DeleteTable(d, "mcp_servers.sample") },
		func(d []byte) ([]byte, error) { return tomledit.DeleteTopKey(d, "approval_policy") },
	}
	cur := []byte(doc)
	for i, step := range steps {
		next, err := step(cur)
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		for _, k := range keep {
			if !bytes.Contains(next, []byte(k)) {
				t.Fatalf("step %d lost %q:\n%s", i, k, next)
			}
		}
		cur = next
	}
	m := decode(t, cur)
	if v, _ := lookup(m, []string{"mcp_servers", "new.server", "command"}); v != "n" {
		t.Fatalf("quoted segment: %v\n%s", v, cur)
	}
	if !bytes.Contains(cur, []byte("[mcp_servers.\"new.server\"]\n")) {
		t.Fatalf("header spelling:\n%s", cur)
	}
	// The trust table is found by its quoted path.
	if span, ok, err := tomledit.GetTable(cur, `projects."/y/with.dot"`); err != nil || !ok || !bytes.HasPrefix(span, []byte("[projects.'/y/with.dot']")) {
		t.Fatalf("trust table: %q %v %v", span, ok, err)
	}
}

func TestKeyEscaping(t *testing.T) {
	segs := []string{"plain-key_1", "with.dot", "with \"quote\"", "tab\there", "ü日本", "", "back\\slash", "nl\nx", "del\x7f"}
	for _, s := range segs {
		p := tomledit.Path("t", s)
		out, err := tomledit.SetTable(nil, p, []byte("k = 1\n"))
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if v, _ := lookup(decode(t, out), []string{"t", s, "k"}); v != int64(1) {
			t.Fatalf("%q round trip: %q", s, out)
		}
		if _, ok, err := tomledit.GetTable(out, p); !ok || err != nil {
			t.Fatalf("%q not found by its own path", s)
		}
	}
	if tomledit.Path("a", "b-c") != "a.b-c" || tomledit.Path("a.b") != `"a.b"` {
		t.Fatal("Path spelling")
	}
	for _, bad := range []string{"", "a.", ".a", "a]\n[b", "a] # x", "[a]", "a b", "\"unterminated"} {
		if _, err := tomledit.SetTable(nil, bad, []byte("k = 1\n")); !errors.Is(err, tomledit.ErrPath) {
			t.Fatalf("path %q: %v", bad, err)
		}
	}
	if err := tomledit.Check([]byte("a = 1\n"), []byte("a = 2\n"), []string{""}); !errors.Is(err, tomledit.ErrPath) {
		t.Fatalf("empty owner: %v", err)
	}
}

func TestCRLFAndBOM(t *testing.T) {
	doc := bomS + crlf(fixture(t, "codex.toml"))
	out := mustSet(t, doc, "mcp_servers.n", "command = \"n\"\nargs = [\"a\"]\n")
	if !strings.HasPrefix(out, bomS) || strings.Count(out, "\n") != strings.Count(out, "\r\n") {
		t.Fatalf("line endings or BOM lost:\n%q", out)
	}
	if !strings.HasSuffix(out, "\r\n\r\n[mcp_servers.n]\r\ncommand = \"n\"\r\nargs = [\"a\"]\r\n") {
		t.Fatalf("append: %q", out[len(out)-80:])
	}
	k, err := tomledit.SetTopKey([]byte(doc), "zz", []byte("[\n1,\n2]"))
	if err != nil || strings.Count(string(k), "\n") != strings.Count(string(k), "\r\n") {
		t.Fatalf("key CRLF: %v", err)
	}
	// A lone \r, invalid UTF-8 and junk are refused: nothing written.
	for _, bad := range []string{"a = 1\rb = 2\n", "a = \"\xff\"\n", "a = \n", "a = 1\na = 2\n", "[a]\n[a]\n", bomS + bomS + "a = 1\n"} {
		out, err := tomledit.SetTable([]byte(bad), "t", []byte("k = 1\n"))
		var me *tomledit.MalformedError
		if !errors.Is(err, tomledit.ErrMalformed) || !errors.As(err, &me) || out != nil {
			t.Fatalf("%q: %v", bad, err)
		}
		if strings.Contains(err.Error(), "a = ") {
			t.Fatalf("error quotes the document: %v", err)
		}
	}
}

func TestCheckCatchesForeignChange(t *testing.T) {
	doc := []byte(fixture(t, "codex.toml"))
	out, err := tomledit.SetTable(doc, "mcp_servers.sample", []byte("command = \"x\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string][]byte{
		"comment":      bytes.Replace(out, []byte("# keep this comment"), []byte("# kept this comment"), 1),
		"trust":        bytes.Replace(out, []byte("\"trusted\""), []byte("\"untrusted\""), 1),
		"value spell":  bytes.Replace(out, []byte("seen = 1700000000"), []byte("seen = 1_700_000_000"), 1),
		"other table":  append(append([]byte(nil), out...), "\n[x]\n"...),
		"space before": append([]byte(" "), out...),
	} {
		if bytes.Equal(m, out) {
			t.Fatalf("%s: mutation did not apply", name)
		}
		if err := tomledit.Check(doc, m, []string{"mcp_servers.sample"}); !errors.Is(err, tomledit.ErrInvariant) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := tomledit.Check(doc, []byte("x = "), []string{"a"}); !errors.Is(err, tomledit.ErrMalformed) {
		t.Fatalf("malformed after: %v", err)
	}
	// Owning a table defined inline fails closed.
	if err := tomledit.Check([]byte("a = { b = 1 }\n"), []byte("a = { b = 2 }\n"), []string{"a.b"}); err == nil {
		t.Fatal("inline owner accepted")
	}
	// nan equals nan for the invariant.
	if err := tomledit.Check([]byte("x = nan\n"), []byte("x = nan\n[t]\n"), []string{"t"}); err != nil {
		t.Fatal(err)
	}
}

func TestRenderTable(t *testing.T) {
	v := map[string]any{
		"command": "sample-mcp", "args": []any{"--stdio", "x"},
		"env":     map[string]any{"LOG": "warn", "A B": "1"},
		"timeout": 30, "zeta": true, "alpha": 1.5,
	}
	body, err := tomledit.RenderTable("mcp_servers.sample", v, []string{"command", "args", "missing", "args"})
	if err != nil {
		t.Fatal(err)
	}
	want := "command = 'sample-mcp'\nargs = ['--stdio', 'x']\nalpha = 1.5\nenv = {'A B' = '1', LOG = 'warn'}\ntimeout = 30\nzeta = true\n"
	if string(body) != want {
		t.Fatalf("render:\n%s", body)
	}
	out := mustSet(t, "", "mcp_servers.sample", string(body))
	if got, _ := lookup(decode(t, []byte(out)), []string{"mcp_servers", "sample", "env", "A B"}); got != "1" {
		t.Fatalf("decoded %v", got)
	}
	for _, bad := range []map[string]any{{"n": nil}, {"u": uint64(math.MaxUint64)}, {"f": func() {}}} {
		if _, err := tomledit.RenderTable("t", bad, nil); !errors.Is(err, tomledit.ErrValue) {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}

func TestHashSharedConvention(t *testing.T) {
	doc := []byte("[t]\nk = 1.0\nd = 1979-05-27\nl = [\"a\"]\n")
	h, ok, err := tomledit.Hash(doc, "t")
	if err != nil || !ok || h == "" {
		t.Fatal(h, ok, err)
	}
	h2, _, _ := tomledit.Hash([]byte("[t]\nl = ['a']\nd = 1979-05-27\nk = 1\n"), "t")
	if h != h2 {
		t.Fatal("hash depends on spelling")
	}
	if h3, _, _ := tomledit.Hash([]byte("[t]\nl = ['b']\nd = 1979-05-27\nk = 1\n"), "t"); h3 == h {
		t.Fatal("different values hash alike")
	}
	if _, ok, err := tomledit.Hash(doc, "nope"); ok || err != nil {
		t.Fatal(ok, err)
	}
	if hk, ok, _ := tomledit.Hash([]byte("a = 1\n"), "a"); !ok || hk == "" {
		t.Fatal("key hash")
	}
}

// --- fuzz ---

const defaultBody = "command = \"x\"\nargs = [\"-y\"]\n"

func FuzzTOMLEditInvariant(f *testing.F) {
	for _, name := range []string{"codex.toml", "hub.toml"} {
		b := fixture(f, name)
		f.Add([]byte(b), []byte(defaultBody), []byte(`"v"`), uint8(0))
		f.Add([]byte(crlf(b)), []byte("s = '''\nx\n'''\n"), []byte("[1,\n2]"), uint8(1))
		f.Add([]byte(bomS+b), []byte("t.u = 1\n"), []byte("{ a = 1 }"), uint8(2))
	}
	for _, s := range []string{
		"", "a = 1", "\n\n", "# only\n", "[a]\n[a.b]\n[c]\n[a.d]\n", "a.b.c = 1\n[a.x]\n", "[[x]]\n[x.y]\nk = 1\n",
		"k = \"\"\"\n[t]\n\"\"\"\n[t]\n", "\"q.k\" = { x = 1 }\n['q.k'.y]\n", "x = nan\ny = -inf\n[t]\n",
		"[t]\n# c\n\n# d\n[u]\n", "a = [\n# c\n1,\n]\n", "[ a . \"b\" ] # c\nk=1\n[a.b.c]\n",
	} {
		f.Add([]byte(s), []byte(defaultBody), []byte("1"), uint8(3))
	}
	f.Fuzz(func(t *testing.T, doc, body, value []byte, pick uint8) {
		if len(doc) > 1<<15 || len(body) > 1<<12 || len(value) > 1<<12 {
			return
		}
		before, derr := decodeErr(doc)
		if derr != nil || !utfOK(doc) {
			if out, err := tomledit.SetTable(doc, "t", []byte("k = 1\n")); !errors.Is(err, tomledit.ErrMalformed) || out != nil {
				t.Fatalf("SetTable on malformed doc: %v", err)
			}
			if out, err := tomledit.DeleteTopKey(doc, "k"); !errors.Is(err, tomledit.ErrMalformed) || out != nil {
				t.Fatalf("DeleteTopKey on malformed doc: %v", err)
			}
			return
		}
		if _, err := tomledit.SetTable(nil, "t", body); err != nil {
			body = []byte(defaultBody)
		}
		if _, err := tomledit.SetTopKey(nil, "k", value); err != nil {
			value = []byte(`"v"`)
		}
		wantTable := decode(t, body)
		wantValue := decode(t, append([]byte("k = "), value...))["k"]

		tables, keys := paths(before, nil)
		tables = append(tables, []string{"zz_new", "t" + strconv.Itoa(int(pick))}, []string{"q.k", "n"})
		keys = append(keys, []string{"zz_key"})
		for i, segs := range tables {
			if i > 30 {
				break
			}
			p := tomledit.Path(segs...)
			e, err := tomledit.SetTableEdit(doc, p, body)
			if !accept(t, "SetTable "+p, e, err) {
				continue
			}
			if errors.Is(err, tomledit.ErrUnchanged) {
				cur, _ := lookup(before, segs)
				if h, _, _ := tomledit.Hash(doc, p); h != tomledit.ValueHash(wantTable) && !reflect.DeepEqual(cur, wantTable) {
					t.Fatalf("ErrUnchanged but different value at %s", p)
				}
				continue
			}
			verify(t, doc, e, p)
			keptOutside(t, doc, e.Out, segs, false)
			exp := deepCopy(before)
			if !setPath(exp, segs, wantTable) {
				t.Fatalf("SetTable %s accepted a path through a non-table", p)
			}
			if got := decode(t, e.Out); !equalModuloEmpty(got, exp) {
				t.Fatalf("SetTable %s: decoded %v, want %v", p, got, exp)
			}
			foreign(t, doc, e.Out, segs, keys)
			if e.Created {
				back, err := tomledit.DeleteTableEdit(e.Out, p, e.Sep)
				if err != nil || !bytes.Equal(back.Out, doc) {
					t.Fatalf("insert+delete %s not exact: %v\n%q\n%q", p, err, doc, back.Out)
				}
			}
			de, err := tomledit.DeleteTableEdit(doc, p, "")
			if !accept(t, "DeleteTable "+p, de, err) || errors.Is(err, tomledit.ErrNotFound) {
				continue
			}
			verify(t, doc, de, p)
			keptOutside(t, doc, de.Out, segs, true)
			exp = deepCopy(before)
			deletePath(exp, segs)
			if got := decode(t, de.Out); !equalModuloEmpty(got, exp) {
				t.Fatalf("DeleteTable %s: decoded %v, want %v", p, got, exp)
			}
		}
		for i, segs := range keys {
			if i > 30 {
				break
			}
			p := tomledit.Path(segs...)
			e, err := tomledit.SetTopKeyEdit(doc, p, value)
			if !accept(t, "SetTopKey "+p, e, err) || errors.Is(err, tomledit.ErrUnchanged) {
				continue
			}
			verify(t, doc, e, p)
			keptOutside(t, doc, e.Out, segs, false)
			exp := deepCopy(before)
			exp[segs[0]] = wantValue
			if got := decode(t, e.Out); !equalModuloEmpty(got, exp) {
				t.Fatalf("SetTopKey %s: decoded %v, want %v", p, got, exp)
			}
			if e.Created {
				back, err := tomledit.DeleteTopKeyEdit(e.Out, p, e.Sep)
				if err != nil || !bytes.Equal(back.Out, doc) {
					t.Fatalf("insert+delete key %s not exact: %v\n%q\n%q", p, err, doc, back.Out)
				}
			}
		}
	})
}

// accept reports whether an edit result is to be checked further: a
// refusal (NotSurgical, nothing returned) and ErrNotFound pass, anything
// else unexpected fails.
func accept(t *testing.T, op string, e tomledit.Edit, err error) bool {
	t.Helper()
	var ns *tomledit.NotSurgical
	switch {
	case err == nil, errors.Is(err, tomledit.ErrUnchanged):
		return true
	case errors.As(err, &ns), errors.Is(err, tomledit.ErrNotFound):
		if e.Out != nil {
			t.Fatalf("%s: output on refusal", op)
		}
		return errors.Is(err, tomledit.ErrNotFound)
	}
	t.Fatalf("%s: %v", op, err)
	return false
}

// verify checks one successful edit: the span is consistent, Check
// accepts it, and the refusal side holds (a comment inserted before the
// first statement, outside the owned table or key, is refused).
func verify(t *testing.T, doc []byte, e tomledit.Edit, p string) {
	t.Helper()
	if e.Start < 0 || e.Start > e.OldEnd || e.OldEnd > len(doc) || e.NewEnd < e.Start || e.NewEnd > len(e.Out) ||
		len(doc)-e.OldEnd != len(e.Out)-e.NewEnd ||
		!bytes.Equal(e.Out[:e.Start], doc[:e.Start]) || !bytes.Equal(e.Out[e.NewEnd:], doc[e.OldEnd:]) {
		t.Fatalf("%s: bad span %d %d %d", p, e.Start, e.OldEnd, e.NewEnd)
	}
	if err := tomledit.Check(doc, e.Out, []string{p}); err != nil {
		t.Fatalf("%s: output fails Check: %v\n%q\n%q", p, err, doc, e.Out)
	}
	if _, err := decodeErr(e.Out); err != nil {
		t.Fatalf("%s: output does not parse", p)
	}
	at := 0
	if bytes.HasPrefix(e.Out, []byte(bomS)) {
		at = len(bomS)
	}
	if firstOwned(e.Out, at, p) || firstOwned(doc, at, p) {
		return
	}
	m := append(append(append([]byte(nil), e.Out[:at]...), "#m\n"...), e.Out[at:]...)
	if err := tomledit.Check(doc, m, []string{p}); !errors.Is(err, tomledit.ErrInvariant) {
		t.Fatalf("%s: Check accepted a comment outside the edit: %v", p, err)
	}
}

// firstOwned reports whether the first expression of doc (go-toml's
// parser, not the editor) is the owned table, one below it or the owned
// key, preceded only by white space (its span may then start at the top).
func firstOwned(doc []byte, at int, p string) bool {
	body := doc[at:]
	var ps unstable.Parser
	ps.Reset(body)
	if !ps.NextExpression() {
		return true
	}
	n := ps.Expression()
	var segs []string
	it := n.Key()
	first := -1
	for it.Next() {
		k := it.Node()
		if first < 0 {
			first = int(k.Raw.Offset)
		}
		segs = append(segs, string(k.Data))
	}
	if len(bytes.Trim(body[:max(first, 0)], " \t\r\n[")) > 0 {
		return false
	}
	return strings.HasPrefix(tomledit.Path(segs...)+".", p+".") || strings.HasPrefix(p+".", tomledit.Path(segs...)+".")
}

// tstmt is a top-level statement as go-toml's parser (not the editor)
// sees it: full key, kind and exact bytes.
type tstmt struct {
	key        []string
	id         string
	start, end int
}

type tcomment struct {
	text string
	off  int
}

func scan(t *testing.T, doc []byte) ([]tstmt, []tcomment) {
	t.Helper()
	at := 0
	if bytes.HasPrefix(doc, []byte(bomS)) {
		at = len(bomS)
	}
	body := doc[at:]
	var ps unstable.Parser
	ps.KeepComments = true
	ps.Reset(body)
	var st []tstmt
	var cs []tcomment
	var table []string
	for ps.NextExpression() {
		n := ps.Expression()
		if n.Kind == unstable.Comment {
			cs = append(cs, tcomment{string(ps.Raw(n.Raw)), at + int(n.Raw.Offset)})
			continue
		}
		var segs []string
		first, last := -1, 0
		it := n.Key()
		for it.Next() {
			k := it.Node()
			if first < 0 {
				first = int(k.Raw.Offset)
			}
			last = int(k.Raw.Offset + k.Raw.Length)
			segs = append(segs, string(k.Data))
		}
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			table = segs
			st = append(st, tstmt{segs, n.Kind.String() + tomledit.Path(segs...), at + first, at + last})
		case unstable.KeyValue:
			full := append(append([]string(nil), table...), segs...)
			end := int(n.Raw.Offset + n.Raw.Length)
			st = append(st, tstmt{full, "kv" + tomledit.Path(full...) + "=" + string(ps.Raw(n.Raw)), at + int(n.Raw.Offset), at + end})
		}
	}
	if ps.Error() != nil {
		t.Fatalf("scan: %v", ps.Error())
	}
	return st, cs
}

// related reports whether key a is the owned path p or lies below it.
func related(a, p []string) bool {
	if len(a) < len(p) {
		return false
	}
	for i := range p {
		if a[i] != p[i] {
			return false
		}
	}
	return true
}

// keptOutside is a byte oracle independent of the editor's span logic:
// every statement not at or below the owned path keeps its exact bytes
// and order, and every full-line comment before the owned statements, or
// after them (a removal: from the comment block directly above the next
// statement on), is still there in order.
func keptOutside(t *testing.T, doc, out []byte, p []string, removal bool) {
	t.Helper()
	sb, cb := scan(t, doc)
	sa, ca := scan(t, out)
	var ib, ia []string
	lo, hi, next := -1, -1, len(doc)
	for _, s := range sb {
		if related(s.key, p) {
			if lo < 0 {
				lo = s.start
			}
			hi = s.end
			continue
		}
		if hi >= 0 && next == len(doc) && s.start > hi {
			next = s.start
		}
		ib = append(ib, s.id)
	}
	for _, s := range sa {
		if !related(s.key, p) {
			ia = append(ia, s.id)
		}
	}
	if !reflect.DeepEqual(ib, ia) {
		t.Fatalf("statements outside %v changed:\n%q\n%q", p, ib, ia)
	}
	keepFrom := hi
	if removal && hi >= 0 {
		// The comment lines directly above the next statement (the package
		// doc's rule), and every comment from the first one set apart from
		// the removed statements by a blank line.
		keepFrom = len(doc) + 1
		if next < len(doc) {
			keepFrom = next
			for i := len(cb) - 1; i >= 0; i-- {
				c := cb[i]
				if c.off >= next || c.off < hi {
					continue
				}
				gap := doc[c.off+len(c.text) : keepFrom]
				if bytes.Count(gap, []byte("\n")) > 1 || len(bytes.Trim(gap, " \t\r\n")) > 0 {
					break
				}
				keepFrom = c.off
			}
		}
		prev := hi
		for _, c := range cb {
			if c.off < hi || c.off >= keepFrom {
				continue
			}
			if bytes.Count(doc[prev:c.off], []byte("\n")) > 1 {
				keepFrom = c.off
				break
			}
			prev = c.off + len(c.text)
		}
	}
	var want []string
	for _, c := range cb {
		if lo < 0 || c.off < lo || c.off >= keepFrom {
			want = append(want, c.text)
		}
	}
	j := 0
	for _, c := range ca {
		if j < len(want) && c.text == want[j] {
			j++
		}
	}
	if j < len(want) {
		t.Fatalf("comment %q lost or moved editing %v:\n%q\n%q", want[j], p, doc, out)
	}
}

// foreign changes one top-level key unrelated to the owned path after the
// edit: Check must refuse the result.
func foreign(t *testing.T, before, after []byte, owned []string, keys [][]string) {
	t.Helper()
	for _, k := range keys {
		if k[0] == owned[0] || k[0] == "zz_key" {
			continue
		}
		m, err := tomledit.SetTopKey(after, tomledit.Path(k...), []byte(`["mutated", 0.5]`))
		if errors.Is(err, tomledit.ErrUnchanged) {
			m, err = tomledit.SetTopKey(after, tomledit.Path(k...), []byte(`"other"`))
		}
		if err != nil {
			return // a key the editor refuses to touch
		}
		if err := tomledit.Check(before, m, []string{tomledit.Path(owned...)}); !errors.Is(err, tomledit.ErrInvariant) {
			t.Fatalf("Check accepted a change of %v while owning %v: %v", k, owned, err)
		}
		return
	}
}

// paths lists every table (a map value) and every top-level non-table
// key of a decoded document.
func paths(m map[string]any, prefix []string) (tables, keys [][]string) {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		p := append(append([]string(nil), prefix...), k)
		if sub, ok := m[k].(map[string]any); ok {
			tables = append(tables, p)
			st, _ := paths(sub, p)
			tables = append(tables, st...)
		} else if len(prefix) == 0 {
			keys = append(keys, p)
		}
	}
	return tables, keys
}

func deepCopy(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			v = deepCopy(sub)
		}
		out[k] = v
	}
	return out
}

func setPath(m map[string]any, segs []string, v any) bool {
	for _, s := range segs[:len(segs)-1] {
		next, ok := m[s]
		if !ok {
			n := map[string]any{}
			m[s] = n
			m = n
			continue
		}
		if m, ok = next.(map[string]any); !ok {
			return false
		}
	}
	m[segs[len(segs)-1]] = v
	return true
}

func deletePath(m map[string]any, segs []string) {
	for _, s := range segs[:len(segs)-1] {
		next, ok := m[s].(map[string]any)
		if !ok {
			return
		}
		m = next
	}
	delete(m, segs[len(segs)-1])
}

// equalModuloEmpty compares decoded documents; a table that is empty on
// one side may be missing on the other (an implicit parent table of an
// inserted or removed one), and nan equals nan.
func equalModuloEmpty(a, b any) bool {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		for k, v := range am {
			w, ok := bm[k]
			if !ok {
				if !emptyMap(v) {
					return false
				}
				continue
			}
			if !equalModuloEmpty(v, w) {
				return false
			}
		}
		for k, w := range bm {
			if _, ok := am[k]; !ok && !emptyMap(w) {
				return false
			}
		}
		return true
	}
	if af, ok := a.(float64); ok {
		if bf, ok := b.(float64); ok && math.IsNaN(af) && math.IsNaN(bf) {
			return true
		}
	}
	if at, ok := a.(time.Time); ok {
		bt, ok := b.(time.Time)
		return ok && at.Equal(bt)
	}
	as, aok := a.([]any)
	bs, bok := b.([]any)
	if aok && bok {
		if len(as) != len(bs) {
			return false
		}
		for i := range as {
			if !equalModuloEmpty(as[i], bs[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

func emptyMap(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for _, w := range m {
		if !emptyMap(w) {
			return false
		}
	}
	return true
}

func utfOK(b []byte) bool { return strings.ToValidUTF8(string(b), "\x00") == string(b) }

func TestLargeDocLinear(t *testing.T) {
	if os.Getenv("CAIRN_PERF") != "1" {
		t.Skip("set CAIRN_PERF=1 to run timed tests")
	}
	if raceEnabled {
		t.Skip("timed test skipped under -race")
	}
	var b strings.Builder
	b.WriteString("model = \"m\"\n\n[mcp_servers.sample]\ncommand = \"x\"\n\n")
	for i := 0; b.Len() < 8<<20-4096; i++ {
		b.WriteString("[projects.\"/home/someone/p/" + strconv.Itoa(i) + "\"]\ntrust_level = \"trusted\" # note\n\n")
	}
	doc := []byte(b.String())
	start := time.Now()
	ops := map[string]func() error{
		"append": func() error { _, err := tomledit.SetTable(doc, "mcp_servers.new", []byte(defaultBody)); return err },
		"replace": func() error {
			_, err := tomledit.SetTable(doc, "mcp_servers.sample", []byte(defaultBody))
			return err
		},
		"delete": func() error { _, err := tomledit.DeleteTable(doc, "mcp_servers.sample"); return err },
		"key":    func() error { _, err := tomledit.SetTopKey(doc, "model", []byte(`"n"`)); return err },
	}
	for name, op := range ops {
		s := time.Now()
		if err := op(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if d := time.Since(s); d > time.Second {
			t.Fatalf("%s on 8 MiB took %v", name, d)
		}
	}
	t.Logf("4 edits on %d bytes: %v", len(doc), time.Since(start))
}

// The linear decoder (sections decoded by go-toml, joined by the editor's
// table rules) agrees with go-toml's whole-document decoder on validity
// and values.
func TestDecodeMatchesGoTOML(t *testing.T) {
	for _, d := range []string{
		// valid
		"[a.b.c]\n[a]\nx = 1\n", "[a]\nb.c = 1\n[a.b.d]\n", "[[a]]\n[a.b]\n[[a]]\n[a.b]\nk = 2\n", "[[a.b]]\n[[a.b]]\n[a]\n",
		"a.b = 1\n[a.c]\n", "[x.y.z.w]\n[x]\n", "[a]\n[a.b]\n", "[[a]]\nb.c = 1\n[a.b.d]\n", "[a.b]\n[a.c]\n[a]\nd = 1\n",
		"a = [{b = 1}]\nc = {d = {e = [1, {f = 2}]}}\n", "[t]\nk = 1979-05-27T07:32:00+01:00\nl = 07:32:00\n",
		// invalid
		"[a]\n[a]\n", "a.b = 1\n[a]\n", "[a]\nb.c = 1\n[a.b]\n", "[a.b.c]\nz = 9\n[a]\nb.c.t = 1\n", "a = []\n[[a]]\n",
		"[[a]]\n[a]\n", "[a.b]\n[[a]]\n", "a = {}\n[a.b]\n", "a = 1\n[a.b]\n", "[a]\nb = {}\n[a.b]\n", "[a]\nb = 1\n[a.b]\n",
		"a = [{b = 1}]\n[a.c]\n", "[a.b]\n[a]\nb = 1\n", "[a]\nb = 1\nb = 2\n", "a = {b = 1}\na.c = 2\n", "[a.b]\n[a]\nb.c = 1\n",
		"[[a]]\n[[a.b]]\n[a.b]\n", "[a]\nx = 1\n[a.x]\n", "a = 1\na = 1\n",
	} {
		want, werr := decodeErr([]byte(d))
		_, _, gerr := tomledit.Hash([]byte(d), "zz")
		if (werr != nil) != (gerr != nil) {
			t.Fatalf("%q: go-toml %v, editor %v", d, werr, gerr)
		}
		if werr != nil {
			if !errors.Is(gerr, tomledit.ErrMalformed) {
				t.Fatalf("%q: %v", d, gerr)
			}
			continue
		}
		for k, v := range want {
			h, ok, err := tomledit.Hash([]byte(d), tomledit.Path(k))
			if err != nil || !ok || h != tomledit.ValueHash(v) {
				t.Fatalf("%q: value of %s differs (%v)", d, k, err)
			}
		}
	}
}
