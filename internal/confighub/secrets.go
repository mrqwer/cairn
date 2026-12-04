package confighub

import (
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/ui"
)

// CheckLiteralSecrets refuses a literal that holds a credential:
//   - in env and headers: the key names a secret (index.SecretName, or
//     Authorization) or index.Redact would mask the value;
//   - in a reference: a prefix or a secret_cmd argument that index.Redact
//     would mask ("Bearer " alone is fine);
//   - in mcp args, command and hook argv: index.Redact would mask the value;
//   - in an mcp url: userinfo, or a query parameter named like a secret.
//
// A problem names the item, the place and the key, never the value.
func CheckLiteralSecrets(it Item) []Problem {
	var ps []Problem
	add := func(format string, a ...any) {
		ps = append(ps, Problem{File: it.File, Line: it.Line, Msg: ui.SafeLine(fmt.Sprintf(format, a...))})
	}
	for _, field := range []struct {
		name string
		m    map[string]Value
	}{{"env", it.Env}, {"headers", it.Headers}} {
		keys := make([]string, 0, len(field.m))
		for k := range field.m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := field.m[k]
			switch {
			case v.IsRef():
				if v.Prefix != "" && index.Redact(v.Prefix) != v.Prefix {
					add("%s %s %s prefix holds a literal secret; keep only the scheme (such as \"Bearer \") in prefix", it.Ref, field.name, k)
				}
				for _, a := range v.SecretCmd {
					if index.Redact(a) != a {
						add("%s %s %s secret_cmd holds a literal secret; keep credentials out of the command line", it.Ref, field.name, k)
						break
					}
				}
			case v.Literal != "" && literalIsSecret(k, v.Literal):
				add("%s %s %s holds a literal secret; use { env = %q } and export it", it.Ref, field.name, k, envName(k))
			}
		}
	}
	if it.Command != "" && index.Redact(it.Command) != it.Command {
		add("%s command holds a literal secret; pass it through env = { NAME = { env = \"NAME\" } }", it.Ref)
	}
	for _, list := range []struct {
		name string
		v    []string
	}{{"args", it.Args}, {"command", it.Argv}} {
		for i, a := range list.v {
			if index.Redact(a) != a {
				add("%s %s[%d] holds a literal secret; pass it through env = { NAME = { env = \"NAME\" } }", it.Ref, list.name, i)
			}
		}
	}
	if it.URL != "" {
		for _, msg := range urlSecrets(it.URL) {
			add("%s url %s", it.Ref, msg)
		}
	}
	return ps
}

// urlSecrets lists what in raw looks like a credential (names only).
func urlSecrets(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil {
		if index.Redact(raw) != raw {
			return []string{"holds a literal secret"}
		}
		return nil
	}
	var out []string
	if u.User != nil {
		out = append(out, "has credentials in its userinfo; use headers with a reference")
	}
	q := u.Query()
	names := make([]string, 0, len(q))
	for k := range q {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		for _, v := range q[k] {
			if v != "" && (index.SecretName(k) && !countLike(k, v) || index.Redact(v) != v) {
				out = append(out, fmt.Sprintf("query parameter %s holds a literal secret; use headers with a reference", k))
				break
			}
		}
	}
	if len(out) == 0 && index.Redact(raw) != raw {
		out = append(out, "holds a literal secret")
	}
	return out
}

func literalIsSecret(key, val string) bool {
	if (index.SecretName(key) || strings.EqualFold(key, "Authorization")) && !countLike(key, val) {
		return true
	}
	return index.Redact(val) != val
}

// countLike reports whether val is a plain number under a key that counts
// something (max_tokens, retry_limit, cache_size): such a value is not a
// credential although the key contains a secret word. A number under any
// other key (API_KEY, PASSWORD) still is.
func countLike(key, val string) bool {
	if val == "" {
		return false
	}
	for _, r := range val {
		if r < '0' || r > '9' {
			return false
		}
	}
	k := strings.ToLower(key)
	if k == "max_tokens" {
		return true
	}
	for _, suf := range []string{"_tokens", "_limit", "_count", "_max", "_size", "_ttl", "_timeout"} {
		if strings.HasSuffix(k, suf) {
			return true
		}
	}
	return false
}

// envName turns a key into an environment variable name for the fix hint.
func envName(key string) string {
	b := []byte(strings.ToUpper(key))
	for i, c := range b {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			b[i] = '_'
		}
	}
	if len(b) > 0 && b[0] >= '0' && b[0] <= '9' {
		return "_" + string(b)
	}
	return string(b)
}
