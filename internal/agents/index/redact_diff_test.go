package index_test

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/agents/index/internal/redactv5"
)

// diffRecord is one generated input: the text and the secrets in it.
type diffRecord struct {
	text, class string
	secrets     []string
}

// The differential corpus crosses key spellings, key forms, separators,
// value wrappings (one-line and multi-line) and contexts, as the WP21
// re-review did on ~983k records; a seeded sample keeps it under a few
// seconds. Secrets are built at runtime and are credential-shaped.
var (
	diffKeys = []string{"DB_PASSWORD", "api_key", "accessToken", "sessionToken", "claude@session", "SESSION_ID",
		"x-api-key", "secretKeyRef", "github.token", "AWS_SECRET_ACCESS_KEY", "password", "passwd", "token", "auth",
		"client_secret", "refresh_token", "private_key", "cookie", "credentials", "apiKey", "GITHUB_TOKEN",
		"auth_token", "session", "pwd", "password_file", "session_id", "token_value"}
	diffForms = []string{"%s", `"%s"`, "'%s'", "--%s", "-%s", "export %s", "- %s", `\"%s\"`}
	diffSeps  = []string{"=", ": ", ":", " = ", " ", "\t"}
	// Each wrapping places the secret s (and a decoy d) in a value.
	diffWraps = []struct{ name, f string }{
		{"bare", "S"}, {"single", "'S'"}, {"double", `"S"`}, {"list", "[S]"}, {"object", "{S}"},
		{"list-dq", `["S"]`}, {"list-sq", "['S']"}, {"list-spaced", `[ "S" ]`}, {"obj-kv", `{"v":"S"}`},
		{"list-obj", `[{"v":"S"}]`}, {"nested-obj", `{"a":{"b":"S"}}`}, {"nested-list", `[["S"]]`},
		{"template", "{{ S }}"}, {"two-items", `["D","S"]`}, {"two-items-spaced", `["D", "S"]`},
		{"three-items", `["D", "D", "S"]`}, {"escaped", `\"S\"`}, {"backtick", "`S`"}, {"paren", "(S)"},
		{"semicolon", "S;"}, {"comma", "S,"}, {"obj-two", `{"u":"D","v":"S"}`},
		{"ml-list", "[\n  \"S\"\n]"}, {"ml-two", "[\n  \"D\",\n  \"S\"\n]"}, {"ml-obj", "{\n  \"v\": \"S\"\n}"},
		{"ml-nested", "{\n  \"a\": {\n    \"b\": \"S\"\n  }\n}"}, {"ml-list-obj", "[\n  {\"v\": \"S\"}\n]"},
		{"ml-toml", "[\n  'D',\n  'S',\n]"}, {"yaml-item", "\n  - S"}, {"yaml-items", "\n  - D\n  - S"},
		{"yaml-map", "\n  v: S"}, {"yaml-map-two", "\n  u: D\n  v: S"},
	}
	diffContexts = []string{"plain", "braces", "command", "toml-argv", "indent"}
	diffSecrets  = []string{"Zq7hunt" + "er9Xk", "P@ssw0" + "rd123x", "s3cr3tT" + "0k3nQ", "Kq7Lm2N" + "p9Rw", "Vv5Ww6X" + "x7Yy"}
)

func diffCorpus(n int) []diffRecord {
	rng := rand.New(rand.NewSource(1))
	out := make([]diffRecord, 0, n)
	for len(out) < n {
		key := fmt.Sprintf(diffForms[rng.Intn(len(diffForms))], diffKeys[rng.Intn(len(diffKeys))])
		sep := diffSeps[rng.Intn(len(diffSeps))]
		w := diffWraps[rng.Intn(len(diffWraps))]
		ctx := diffContexts[rng.Intn(len(diffContexts))]
		s := diffSecrets[rng.Intn(len(diffSecrets))]
		val := strings.NewReplacer("S", s, "D", "plainword").Replace(w.f)
		if strings.HasPrefix(val, "\n") { // a YAML block: the key ends its line
			sep = strings.TrimRight(sep, " \t=")
			if sep == "" {
				sep = ":"
			}
		}
		kv := key + sep + val
		var text string
		switch ctx {
		case "plain":
			text = kv
		case "braces":
			text = "{" + kv + "}"
		case "command":
			text = "cmd " + kv + " && echo ok"
		case "toml-argv":
			text = `+ run = ["sh", "-c", "` + kv + `"]`
		case "indent":
			text = "+    " + strings.ReplaceAll(kv, "\n", "\n+    ")
		}
		out = append(out, diffRecord{text: text, class: w.name, secrets: []string{s}})
	}
	return out
}

// leaks reports whether out shows any 5-character piece of a secret.
func leaks(out string, secrets []string) bool {
	for _, s := range secrets {
		for i := 0; i+5 <= len(s); i++ {
			if strings.Contains(out, s[i:i+5]) {
				return true
			}
		}
	}
	return false
}

// TestRedactDifferentialV5: no record that RedactorVersion 5 masks leaks
// under the current rules, and what still leaks stays under 1% of the
// corpus. The remaining leaks are logged by wrapping.
func TestRedactDifferentialV5(t *testing.T) {
	corpus := diffCorpus(50000)
	var regress, v5Leak, curLeak int
	byClass := map[string]int{}
	var samples []string
	for _, r := range corpus {
		old, cur := redactv5.Redact(r.text), index.Redact(r.text)
		ol, cl := leaks(old, r.secrets), leaks(cur, r.secrets)
		if ol {
			v5Leak++
		}
		if cl {
			curLeak++
			byClass[r.class]++
			if len(samples) < 40 {
				samples = append(samples, fmt.Sprintf("%q -> %q", r.text, cur))
			}
		}
		if !ol && cl {
			if regress++; regress <= 20 {
				t.Errorf("v5 masks, current leaks: %q\n v5 %q\nnow %q", r.text, old, cur)
			}
		}
	}
	classes := make([]string, 0, len(byClass))
	for c := range byClass {
		classes = append(classes, c)
	}
	sort.Slice(classes, func(i, j int) bool { return byClass[classes[i]] > byClass[classes[j]] })
	var b strings.Builder
	for _, c := range classes {
		fmt.Fprintf(&b, " %s=%d", c, byClass[c])
	}
	t.Logf("corpus %d: v5 leaks %d, current leaks %d (%.2f%%), regressions %d; by wrapping:%s",
		len(corpus), v5Leak, curLeak, 100*float64(curLeak)/float64(len(corpus)), regress, b.String())
	if testing.Verbose() {
		for _, s := range samples {
			t.Log(s)
		}
	}
	if regress > 0 {
		t.Errorf("%d records v5 masks leak now", regress)
	}
	if curLeak*100 >= len(corpus) {
		t.Errorf("%d of %d records leak (target under 1%%)", curLeak, len(corpus))
	}
}

// BenchmarkRedactMixed is text as the knowledge index and transcripts
// carry it: prose, code, a settings diff, YAML and env files with secret
// words, so the key rules run (BenchmarkRedact1MiB has none).
func BenchmarkRedactMixed(b *testing.B) {
	chunk := `The session handler refreshes the token when it expires; see auth.go for details.
func (s *Store) Session(id string) (*Session, error) { return s.sessions[id], nil }
+     "SessionEnd": [
+       {"hooks": [{"type": "command", "command": "/usr/bin/cairn system event --from-hook"}]}
+     ],
db:
  password:
    hunter2secret
  host: localhost
api_key: [
  "Kq7Lm2Np9Rw",
  "Zq7hunter9Xk"
]
export GITHUB_TOKEN=ghp_` + strings.Repeat("aB3", 12) + `
max_tokens=4096 session demo_2 created; commit 3f786850e387550fdab836ed7e6dc881de23001b
{"auth_token": "abc123", "n": 1, "secrets": {"a": {"b": "Vv5Ww6Xx7Yy"}}}
`
	in := strings.Repeat(chunk, 1<<20/len(chunk))
	b.Run("v5", func(b *testing.B) {
		b.SetBytes(int64(len(in)))
		for i := 0; i < b.N; i++ {
			redactv5.Redact(in)
		}
	})
	b.Run("current", func(b *testing.B) {
		b.SetBytes(int64(len(in)))
		for i := 0; i < b.N; i++ {
			index.Redact(in)
		}
	})
}
