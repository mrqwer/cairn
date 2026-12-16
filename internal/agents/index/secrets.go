package index

import (
	"regexp"
	"slices"
	"strings"
)

// Secret is one secret FindSecrets found: the rule that matched and the
// secret itself. Callers mask Value (MaskSecret) before showing it and
// never write it anywhere.
type Secret struct {
	Rule  string
	Value string
}

// The rules FindSecrets reports (cairn doctor secrets).
const (
	RuleAnthropicKey = "anthropic-key"
	RuleOpenAIKey    = "openai-key"
	RuleGitHubToken  = "github-token"
	RuleAWSKey       = "aws-key"
	RulePrivateKey   = "private-key"
	RuleJWT          = "jwt"
	RuleOtherToken   = "other-token"
	RuleHighEntropy  = "generic-high-entropy"
)

// SecretsVersion changes whenever FindSecrets' rules change, so cached
// scan results are thrown away.
const SecretsVersion = "1"

var (
	jwtToken = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{16,}`)
	// digestPrefix: a checksum (go.sum h1:, an SRI integrity hash) is not
	// a secret even after a key word.
	digestPrefix = regexp.MustCompile(`(?:h1:|sha(?:1|256|384|512)[-:])$`)
)

// maxGeneric is the longest generic high-entropy string reported: longer
// runs are data (images, encrypted blobs, signatures), not keys.
const maxGeneric = 256

// FindSecrets finds the secrets in s with the redactor's patterns, each
// classified by rule: private key blocks, JWTs, well-known token formats
// (Anthropic, OpenAI, GitHub, AWS, others) and, after a word naming a
// secret, long strings that look random. Publishable keys (pk_live_),
// placeholders (…EXAMPLE, 0123456789…) and word-like sk- names are skipped.
// Overlapping matches are reported once, by the first rule above.
func FindSecrets(s string) []Secret {
	var out []Secret
	var spans [][2]int
	add := func(rule string, at [2]int) {
		for _, sp := range spans {
			if at[0] < sp[1] && sp[0] < at[1] {
				return
			}
		}
		spans = append(spans, at)
		out = append(out, Secret{Rule: rule, Value: s[at[0]:at[1]]})
	}
	if strings.Contains(s, "PRIVATE KEY") {
		for _, m := range privateKey.FindAllStringIndex(s, -1) {
			add(RulePrivateKey, [2]int{m[0], m[1]})
		}
	}
	if strings.Contains(s, "eyJ") {
		for _, m := range jwtToken.FindAllStringIndex(s, -1) {
			if !placeholder(s[m[0]:m[1]]) {
				add(RuleJWT, [2]int{m[0], m[1]})
			}
		}
	}
	if slices.ContainsFunc(prefixedLiterals, func(l string) bool { return strings.Contains(s, l) }) {
		for _, m := range prefixed.FindAllStringIndex(s, -1) {
			if rule := tokenRule(s[m[0]:m[1]]); rule != "" {
				add(rule, [2]int{m[0], m[1]})
			}
		}
	}
	for _, m := range tokenRuns(s, 32) {
		v := s[m[0]:m[1]]
		before := s[max(0, m[0]-40):m[0]]
		if len(v) > maxGeneric || strings.Contains(v, "/") || isHex(v) || !secretContext(before) ||
			digestPrefix.MatchString(before) || placeholder(v) || !randomRun(v, 4.0) {
			continue
		}
		add(RuleHighEntropy, m)
	}
	return out
}

// placeholder reports whether v is a made-up value: a documentation
// example (AKIA…EXAMPLE) or a test fixture typed in sequence
// (ghp_0123456789abcdef…).
func placeholder(v string) bool {
	l := strings.ToLower(v)
	for _, w := range []string{"example", "0123456789", "1234567890", "abcdefghij", "xxxxxxxx"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// secretContext reports whether the text just before a generic
// high-entropy string names a secret (API_KEY=…, "token": "…"): only then
// does the string count.
func secretContext(before string) bool {
	l := strings.ToLower(before)
	for _, w := range []string{"secret", "passw", "pwd", "token", "key", "auth", "credential", "private"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// tokenRuns are the matches of opaque in s (runs of at least n of its
// characters, then up to two '='), found without the regexp: it is the
// one pattern every long line runs, and a scan is several times faster.
func tokenRuns(s string, n int) [][2]int {
	var out [][2]int
	for i := 0; i < len(s); {
		if !opaqueByte(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && opaqueByte(s[j]) {
			j++
		}
		if j-i >= n {
			end := j
			for k := 0; k < 2 && end < len(s) && s[end] == '='; k++ {
				end++
			}
			out = append(out, [2]int{i, end})
		}
		i = j
	}
	return out
}

func opaqueByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '_' || c == '-'
}

// isHex reports whether s is only hex digits (a digest, never a key here).
func isHex(s string) bool { return strings.Trim(s, "0123456789abcdefABCDEF") == "" }

// tokenRule is the rule of a match of prefixed, or "" when it is not a
// secret: a publishable key, a placeholder, or an sk- name made
// of words (sk-learn-model-selection).
func tokenRule(v string) string {
	switch {
	case strings.HasPrefix(v, "pk"), placeholder(v):
		return ""
	case strings.HasPrefix(v, "sk-") || strings.HasPrefix(v, "rk-"):
		tail := v[3:]
		if len(tail) < 20 || !hasDigit(tail) || !hasLetter(tail) || identifierLike(tail) {
			return ""
		}
		switch {
		case strings.HasPrefix(v, "sk-ant-"):
			return RuleAnthropicKey
		case strings.HasPrefix(v, "sk-"):
			return RuleOpenAIKey
		}
		return RuleOtherToken
	case strings.HasPrefix(v, "gh") || strings.HasPrefix(v, "github_pat_"):
		return RuleGitHubToken
	case strings.HasPrefix(v, "AKIA") || strings.HasPrefix(v, "ASIA"):
		return RuleAWSKey
	}
	return RuleOtherToken
}

// MaskSecret is v safe to show: its first and last four characters (a
// private key: its BEGIN line), the rest replaced by "…". A short value
// keeps at most its first two.
func MaskSecret(v string) string {
	if strings.HasPrefix(v, "-----BEGIN") {
		if i := strings.Index(v[5:], "-----"); i >= 0 {
			return v[:i+10] + "…"
		}
	}
	r := []rune(v)
	switch {
	case len(r) >= 16:
		return string(r[:4]) + "…" + string(r[len(r)-4:])
	case len(r) >= 8:
		return string(r[:2]) + "…"
	}
	return "…"
}
