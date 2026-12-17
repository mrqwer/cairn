package index

import (
	"regexp"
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
const SecretsVersion = "2"

var (
	jwtAt = regexp.MustCompile(`^eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{16,}`)
	// gluedAt and wordAt are prefixed's two halves anchored at the start:
	// prefixedMatches runs them only where a token's literal begins, on a
	// short window, never over a whole multi-megabyte line.
	gluedAt = regexp.MustCompile(`^(?:` + prefixedGlued + `)`)
	wordAt  = regexp.MustCompile(`^(?:` + prefixedWord + `)`)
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
	for _, m := range jwtMatches(s) {
		if !placeholder(s[m[0]:m[1]]) {
			add(RuleJWT, m)
		}
	}
	for _, m := range prefixedMatches(s) {
		if rule := tokenRule(s[m[0]:m[1]]); rule != "" {
			add(rule, m)
		}
	}
	for _, m := range tokenRuns(s, 32) {
		v := s[m[0]:m[1]]
		before := s[max(0, m[0]-40):m[0]]
		if len(v) > maxGeneric || isHex(v) || !secretContext(before) || digestPrefix.MatchString(before) ||
			pathLike(v, before) || knownNonSecret(v, before) || placeholder(v) {
			continue
		}
		if core := strings.ReplaceAll(v, "/", ""); !randomRun(core, 4.0) {
			continue
		}
		add(RuleHighEntropy, m)
	}
	return out
}

// tokenLit is a literal that begins a match of prefixed (word: of
// prefixedWord, at a word boundary) and the shortest match it begins.
type tokenLit struct {
	lit  string
	min  int
	word bool
}

// tokenLits begin every match of prefixed that FindSecrets reports
// (publishable pk_ keys never are), the glued formats first as in
// prefixed; byFirst indexes them by their first byte.
var (
	tokenLits = []tokenLit{
		{"sk_live_", 18, false}, {"rk_live_", 18, false}, {"sk_test_", 18, false}, {"rk_test_", 18, false},
		{"ghp_", 20, false}, {"gho_", 20, false}, {"ghu_", 20, false}, {"ghs_", 20, false}, {"ghr_", 20, false},
		{"github_pat_", 31, false}, {"glpat-", 26, false}, {"xox", 15, false}, {"xapp-", 15, false},
		{"hf_", 23, false}, {"npm_", 24, false}, {"shp", 26, false}, {"dop_v1_", 27, false}, {"ya29.", 25, false},
		{"AKIA", 20, false}, {"ASIA", 20, false}, {"AIza", 39, false},
		{"sk-", 13, true}, {"rk-", 13, true}, {"SK", 34, true},
	}
	byFirst = func() (t [256][]tokenLit) {
		for _, l := range tokenLits {
			t[l.lit[0]] = append(t[l.lit[0]], l)
		}
		return t
	}()
)

// maxWindow is the most bytes an anchored pattern reads from a candidate:
// longer tokens are cut there (they are still reported).
const maxWindow = 1024

// prefixedMatches are the matches of prefixed in s that can be secrets,
// left to right and without overlaps as FindAllStringIndex gives them,
// found without running the regexp over the line: one pass finds where a
// token's literal begins, and the anchored pattern runs only on the token
// that starts there. Go's regexp over a multi-megabyte line is what made
// the scan slow.
func prefixedMatches(s string) [][2]int {
	var out [][2]int
	for i := 0; i < len(s); i++ {
		ls := byFirst[s[i]]
		if ls == nil {
			continue
		}
		end := -1
		for _, l := range ls {
			if !strings.HasPrefix(s[i:], l.lit) || l.word && i > 0 && wordByte(s[i-1]) {
				continue
			}
			if end < 0 {
				end = tokenEnd(s, i)
			}
			if end-i < l.min {
				continue
			}
			re := gluedAt
			if l.word {
				re = wordAt
			}
			if m := re.FindStringIndex(s[i:end]); m != nil {
				out = append(out, [2]int{i, i + m[1]})
				i += m[1] - 1
				break
			}
		}
	}
	return out
}

// jwtMatches are the matches of jwtAt at each "eyJ" in s, left to right
// and without overlaps.
func jwtMatches(s string) [][2]int {
	var out [][2]int
	for i := 0; ; {
		j := strings.Index(s[i:], "eyJ")
		if j < 0 {
			return out
		}
		at := i + j
		if m := jwtAt.FindStringIndex(s[at:tokenEnd(s, at)]); m != nil {
			out = append(out, [2]int{at, at + m[1]})
			i = at + m[1]
			continue
		}
		i = at + 1
	}
}

// tokenEnd is where the token starting at i ends (at most maxWindow on).
func tokenEnd(s string, i int) int {
	end := i
	for end < len(s) && end-i < maxWindow && tokenByte(s[end]) {
		end++
	}
	return end
}

// wordByte is a byte of \w: what a word boundary is between.
func wordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// tokenByte is a byte any token pattern can hold.
func tokenByte(c byte) bool { return wordByte(c) || c == '-' || c == '.' }

// nixBase32 is the alphabet of nix store hashes (no e, o, t, u).
const nixBase32 = "0123456789abcdfghijklmnpqrsvwxyz"

// sshKeyTypes begin the base64 of an SSH public key (ssh-rsa, ssh-dss,
// ssh-ed25519, ecdsa-sha2-…, sk-…@openssh.com).
var sshKeyTypes = []string{"AAAAB3Nza", "AAAAC3Nza", "AAAAE2VjZHNh", "AAAAGnNr"}

// knownNonSecret reports whether the run v (with the text before it)
// is a known random-looking value that is not a secret: a digest with
// its algorithm (sha256-…, SRI and nix), a nix store hash before a
// name, an SSH public key, a claude subagent id, a mktemp or go-build
// temporary name.
func knownNonSecret(v, before string) bool {
	for _, p := range []string{"sha1-", "sha256-", "sha384-", "sha512-", "agent-", "go-build"} {
		if strings.HasPrefix(v, p) {
			return true
		}
	}
	for _, p := range sshKeyTypes {
		if strings.HasPrefix(v, p) {
			return true
		}
	}
	if len(v) > 32 && v[32] == '-' && strings.Trim(v[:32], nixBase32) == "" {
		return true
	}
	return strings.HasSuffix(before, "tmp.") || strings.HasSuffix(before, "ssh-ed25519 ") || strings.HasSuffix(before, "ssh-rsa ")
}

// pathLike reports whether the run v, which may hold '/', is part of a
// path rather than one opaque token (base64 keys hold '/' too): it
// starts or ends with '/', continues a path ('/', '.' or '~' just
// before it), or has two segments that read as lowercase words.
func pathLike(v, before string) bool {
	if !strings.Contains(v, "/") {
		return false
	}
	if strings.HasPrefix(v, "/") || strings.HasSuffix(strings.TrimRight(v, "="), "/") || strings.Contains(v, "//") {
		return true
	}
	if b := before; b != "" && strings.ContainsRune("/.~", rune(b[len(b)-1])) {
		return true
	}
	words := 0
	for _, seg := range strings.Split(v, "/") {
		if len(seg) >= 2 && strings.Trim(seg, "abcdefghijklmnopqrstuvwxyz_-") == "" {
			words++
		}
	}
	return words >= 2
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
