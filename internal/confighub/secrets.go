package confighub

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/internal/agents/index"
)

// CheckLiteralSecrets refuses a literal in env or headers that holds a
// credential: its key names a secret (index.SecretName, or Authorization),
// or index.Redact would mask the value. The problem names the key and the
// fix, never the value.
func CheckLiteralSecrets(it Item) []Problem {
	var ps []Problem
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
			if v.IsRef() || v.Literal == "" || !literalIsSecret(k, v.Literal) {
				continue
			}
			ps = append(ps, Problem{
				File: it.File, Line: it.Line,
				Msg: fmt.Sprintf("%s %s %s holds a literal secret; use { env = %q } and export it",
					it.Ref, field.name, k, envName(k)),
			})
		}
	}
	return ps
}

func literalIsSecret(key, val string) bool {
	if (index.SecretName(key) || strings.EqualFold(key, "Authorization")) && !allDigits(val) {
		return true
	}
	return index.Redact(val) != val
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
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
