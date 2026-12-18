package index_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/agents/index/internal/redactv5"
)

// mustMaskV6 are the leak classes the WP21 re-review found (R1): a value
// that spans lines, a list with more than one item, a nested object, a key
// that only mentions a secret holding a secret-shaped value, and the -p
// rule taking -password first. The value is the secret that must not show.
var mustMaskV6 = map[string]string{
	// 1. A multi-line list or object under a secret-named key.
	"\"api_key\": [\n  \"hunt3r2xyz\"\n]":                             "hunt3r2xyz",
	"\"api_key\": [\n  \"plain\",\n  \"hunt3r2xyz\"\n]":               "hunt3r2xyz",
	"\"password\": {\n  \"value\": \"Pa55w0rdQ\"\n}":                  "Pa55w0rdQ",
	"+    \"token\": [\n+      \"Tt3Uu4Vv5\"\n+    ],\n+    \"x\": 1": "Tt3Uu4Vv5",
	"api_key = [\n  'plain',\n  'Kq7Lm2Np9R',\n]":                     "Kq7Lm2Np9R",
	"export SECRET={\n  \"a\": {\n    \"b\": \"Ss1Rr2Qq3\"\n  }\n}":   "Ss1Rr2Qq3",
	"api_key:\n  - plain\n  - Zq7hunt3r":                              "Zq7hunt3r",
	"credentials:\n  user: me\n  pass: Vv5Ww6Xx7":                     "Vv5Ww6Xx7",
	"- password:\n  v: P@ssw0rd1":                                     "P@ssw0rd1",
	"db:\n  password: |\n    line0ne\n    Secr3tLine":                 "Secr3tLine",
	"+    apiKey:\n+      u: plain\n+      v: Kq7Lm2Np9R":             "Kq7Lm2Np9R",
	"api_key:\n- plain\n- Zq7hunt3r":                                  "Zq7hunt3r",
	// 2. More than one item, one line.
	`"api_key": ["plain", "Zq7hunt3r"]`:   "Zq7hunt3r",
	`secretKeyRef=["plain","Zq7hunt3r"]`:  "Zq7hunt3r",
	`--session_id ["plain", "Zq7hunt3r"]`: "Zq7hunt3r",
	// 3. Nested objects.
	`"password_file": {"a":{"b":"Vv5Ww6Xx7"}}`: "Vv5Ww6Xx7",
	`"secret": {"a":{"b":{"c":"Ss1Rr2Qq3"}}}`:  "Ss1Rr2Qq3",
	// 4. A key that only mentions a secret, a secret-shaped value.
	`SESSION_ID=[{"v":"Zq7hunt3r"}]`:                 "Zq7hunt3r",
	`"session_id": [{"v": "Zq7hunt3r"}]`:             "Zq7hunt3r",
	"\"SESSION_ID\": [\n  {\"v\": \"Zq7hunt3r\"}\n]": "Zq7hunt3r",
	"session_id:\n  - Zq7hunt3r":                     "Zq7hunt3r",
	// 5. -password=[…] is a key, not mysql -p.
	`-password=["x","Zq7hunt3r"]`:            "Zq7hunt3r",
	`-password=["x", "Zq7hunt3r"]`:           "Zq7hunt3r",
	`-private_key "Zq7hunt3r"`:               "Zq7hunt3r",
	`-password_file = ["Zq7hunt3r"]`:         "Zq7hunt3r",
	"-password_file\t{\"v\": \"Zq7hunt3r\"}": "Zq7hunt3r",
	// Re-review m1: under a collection key, the items after a secret one.
	"\"keys\": [\n  \"Zq7hunt3r\",\n  \"hunterdragon\"\n]":            "hunterdragon",
	"tokens = [\n  \"Kq7Lm2Np9R\",\n  \"plainsecret\",\n]":            "plainsecret",
	"SESSION_ID: [\n  \"Zq7hunt3r\",\n  {\"v\": \"masterqwerty\"}\n]": "masterqwerty",
	// Review M1: the plural is a secret name too.
	"\"passwords\": [\n  \"abcdefghij\",\n  \"hunterpasswd\"\n]": "hunterpasswd",
	// Review I1: continuation lines get every other rule too.
	"SESSION_ID=[\n  \"gh" + "p_" + "aB3aB3aB3aB3aB3aB3aB3aB3aB3aB3aB3aB3\",\n  \"wJalrXUtnFEMI/K7MDENG/bPxRfiCYzEXAMPLEKEY\"\n]": "aB3aB3aB3aB3",
	"session_id:\n  url: postgres://u:Sup3rS3" + "cret@db/x\n  - curl -H \"Authorization: Bearer abcDEF123ghiJKL\"":               "Sup3rS3cret",
	"session_id:\n  - curl -H \"Authorization: Bearer abcDEF" + "123ghiJKL\" https://x":                                           "abcDEF123ghiJKL",
	"api_key:\n  - curl -H \"Authorization: Bearer abcDEF" + "123ghiJKL\" https://x":                                              "abcDEF123ghiJKL",
	"SESSION_ID=[\n  \"plain\",\n  \"wJalrXUtnFEMI/K7MDENG/bPxRf" + "iCYzEXAMPLEKEY\"\n]":                                         "bPxRfiCYzEXAMPLEKEY",
}

func TestRedactMultiLineAndNestedValues(t *testing.T) {
	for in, secret := range mustMaskV6 {
		got := index.Redact(in)
		if strings.Contains(got, secret) {
			t.Errorf("Redact(%q) = %q: %s shows", in, got, secret)
		}
		if strings.Count(got, "\n") != strings.Count(in, "\n") {
			t.Errorf("Redact(%q) = %q: line count changed", in, got)
		}
		if again := index.Redact(got); again != got {
			t.Errorf("not idempotent on %q: %q then %q", in, got, again)
		}
	}
}

// The masked lines keep their indent and diff marker, the key and the
// text after the value stay.
func TestRedactMultiLineShape(t *testing.T) {
	for in, want := range map[string]string{
		"\"api_key\": [\n  \"a1b2c3d4\",\n  \"e5f6g7h8\"\n],\n\"n\": 1": "\"api_key\": [redacted]\n  [redacted]\n  [redacted]\n[redacted],\n\"n\": 1",
		"+  \"token\": {\n+    \"v\": \"Tt3Uu4Vv5\"\n+  }":              "+  \"token\": [redacted]\n+    [redacted]\n+  [redacted]",
		"api_key:\n  - one\n  - Zq7hunt3r\nhost: x":                     "api_key:\n  [redacted]\n  - [redacted]\nhost: x",
		"credentials:\n  user: me\n  pass: Vv5Ww6Xx7\nport: 22":         "credentials:\n  user: [redacted]\n  pass: [redacted]\nport: 22",
		"password: |\n  Secr3tLine\nnext: 1":                            "password: [redacted]\n  [redacted]\nnext: 1",
		"-password=[\"x\", \"Zq7hunt3r\"] ok":                           "-password=[redacted] ok",
	} {
		if got := index.Redact(in); got != want {
			t.Errorf("Redact(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

// Must keep: the hooks install diff, ordinary JSON, TOML, YAML and code,
// paths, git SHAs, ids and prose under keys that are not secrets.
func TestRedactMultiLineKeeps(t *testing.T) {
	for _, in := range []string{
		"+     \"SessionEnd\": [\n+       {\n+         \"hooks\": [\n+           {\"type\": \"command\", \"command\": \"/usr/local/bin/cairn system event --from-hook --agent claude\"}\n+         ]\n+       }\n+     ],",
		`{"SessionEnd":[{"hooks":[{"type":"command","command":"cairn system event --from-hook"}]}]}`,
		"\"SessionStart\": [\n  {\"matcher\": \"startup\", \"hooks\": [{\"type\": \"command\", \"command\": \"/home/u/bin/hook.sh\"}]}\n]",
		"\"session_ids\": [\n  \"0b9e3c1a-5d2f-4e8a-9c71-2f3a4b5c6d7e\",\n  \"3f786850e387550fdab836ed7e6dc881de23001b\"\n]",
		"\"sessionInfo\": {\n  \"id\": \"0b9e3c1a-5d2f-4e8a-9c71-2f3a4b5c6d7e\",\n  \"cwd\": \"/home/u/projects/demo2\",\n  \"count\": 3\n}",
		"\"dependencies\": {\n  \"react\": \"^18.2.0\",\n  \"left-pad\": \"1.3.0\"\n}",
		"[tool.ruff]\nselect = [\n  \"E501\",\n  \"F401\",\n]",
		"services:\n  web:\n    image: nginx:1.25\n    ports:\n      - 8080:80",
		"func (s *Store) Session(id string) (*Session, error) {\n\treturn s.sessions[id], nil\n}",
		"keys := []string{\n\t\"alpha\",\n\t\"beta\",\n}",
		"tokens:\n  input: 1200\n  output: 340",
		"Steps for the token:\n  - run cairn login first\n  - then retry the build",
		"the keys:\n  - ctrl\n  - alt",
		"commit 3f786850e387550fdab836ed7e6dc881de23001b\nsession demo_2 created",
		"edit /home/u/projects/demo/internal/agents/index/redact.go",
		"session_dir:\n  - /tmp/cairn-e2e-12345/sessions\n  - demo-2",
	} {
		if got := index.Redact(in); got != in {
			t.Errorf("Redact(%q)\n changed to %q", in, got)
		}
	}
	// Code whose secret word is no key (review I2): Go range, switch,
	// comparisons, signatures, a hunk header; Python and JS collections;
	// usage counters. Only what v5 masked (the opener on the first line)
	// is masked, and LineRedactor masks no more.
	for _, in := range []string{
		"for _, k := range keys {\n\tfmt.Println(k, \"x2y3z4\")\n}",
		"switch key {\ncase \"a1b2c3\":\n\treturn 1\n}",
		"if a.Key == key {\n\treturn a, \"v2alpha1\"\n}",
		"if a == token {\n\tok = check(\"t0ken9\")\n}",
		"if s.Name == d.Session {\n\treturn s\n}",
		"if marks[i].Scope != \"session\" {\n\tcontinue\n}",
		"for _, g := range ac.Private {\n\tuse(g, \"r2d2c3po\")\n}",
		"func Sessions(snap tmux.Snapshot, id string) []tmux.Session {\n\tvar out []tmux.Session\n\treturn out\n}",
		"@@ -10,3 +10,4 @@ func (m *Model) keyOf(it homeItem) homeKey {\n+\treturn homeKey{kind: it.kind, v: \"k3y0f\"}\n }",
		"class Session:\n    pass\n    name = \"s3ss\"",
		"GENERIC_TITLE_TOKENS = {\n    \"the\",\n    \"a\",\n}",
		"topic_tokens = {\n    \"go\": 3,\n    \"rust\": 1,\n}",
		"stages_by_key = {\n    \"build\": stage_build,\n    \"test\": stage_test,\n}",
		"const GENERATOR_STAGE_KEYS = [\n  \"plan\",\n  \"build\",\n];",
		"const tokens = [\n  \"the\",\n  \"cat\",\n];",
		"\"tokens\": {\n  \"input\": 1200,\n  \"output\": 300\n}",
		"MAX_TOKENS = {\n  \"gpt\": 4096,\n  \"claude\": 8192,\n}",
		"if name == \"GITHUB_TOKEN\" {\n\treturn lookup(\"x2y3z4\")\n}",
		"switch {\ncase k != \"api_key\" {\n\tuse(\"v2alpha1\")\n}",
		"\"session\": {\n  \"id\": \"0b9e3c1a-5d2f-4e8a-9c71-2f3a4b5c6d7e\",\n  \"cwd\": \"/home/u/x\"\n}",
	} {
		want := redactv5.Redact(in)
		if got := index.Redact(in); got != want {
			t.Errorf("Redact(%q)\n got %q\n  v5 %q", in, got, want)
		}
		var r index.LineRedactor
		var ls []string
		for _, l := range strings.Split(in, "\n") {
			ls = append(ls, r.Line(l))
		}
		if got := strings.Join(ls, "\n"); got != want {
			t.Errorf("LineRedactor(%q)\n got %q\n  v5 %q", in, got, want)
		}
	}
}

// A value not closed within maxValueLines lines is masked through the
// 200th line after its key, the lines after it kept; LineRedactor, which
// cannot look ahead, does the same. A closer on line 200 closes it.
func TestRedactMultiLineCap(t *testing.T) {
	for _, items := range []int{199, 250} {
		in := "\"api_key\": [\n" + strings.Repeat("  \"Zq7hunt3r\",\n", items) + "]\nafter"
		var r index.LineRedactor
		var lines []string
		for _, l := range strings.Split(in, "\n") {
			lines = append(lines, r.Line(l))
		}
		for name, got := range map[string]string{"Redact": index.Redact(in), "LineRedactor": strings.Join(lines, "\n")} {
			ls := strings.Split(got, "\n")
			shown := strings.Count(got, "Zq7hunt3r")
			if want := max(0, items-200); shown != want || ls[len(ls)-1] != "after" {
				t.Errorf("%s, %d items: %d shown, want %d; last lines %q", name, items, shown, want, ls[len(ls)-3:])
			}
			if items == 199 && ls[200] != index.Mask {
				t.Errorf("%s: closer line %q", name, ls[200])
			}
		}
	}
	// A text that ends inside the value (a cut transcript) is masked to
	// its end.
	if got := index.Redact("\"api_key\": [\n  \"Zq7hunt3r\","); strings.Contains(got, "Zq7hunt3r") {
		t.Errorf("cut value: %q", got)
	}
}

// LineRedactor masks what Redact masks when the text arrives line by line.
func TestLineRedactor(t *testing.T) {
	for in, secret := range mustMaskV6 {
		var r index.LineRedactor
		var out []string
		for _, l := range strings.Split(in, "\n") {
			out = append(out, r.Line(l))
		}
		if got := strings.Join(out, "\n"); strings.Contains(got, secret) {
			t.Errorf("lines of %q: %q: %s shows", in, got, secret)
		}
	}
	// It ends a value at its closer and a YAML block at the next key; the
	// lines after are redacted on their own again.
	var r index.LineRedactor
	in := []string{`"api_key": [`, `  "Zq7hunt3r"`, `], "n": "keep"`, `"x": [`, `  "plain"`, `]`,
		"api_key:", "  - Zq7hunt3r", "host: keep", `"SessionEnd": [`, `  {"command": "cairn system event"}`, `]`}
	want := []string{`"api_key": [redacted]`, `  [redacted]`, `[redacted], "n": "keep"`, `"x": [`, `  "plain"`, `]`,
		"api_key:", "  - [redacted]", "host: keep", `"SessionEnd": [`, `  {"command": "cairn system event"}`, `]`}
	for i, l := range in {
		if got := r.Line(l); got != want[i] {
			t.Errorf("line %d %q: %q, want %q", i, l, got, want[i])
		}
	}
}
