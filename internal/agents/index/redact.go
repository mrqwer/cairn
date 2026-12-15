// Package index is the redacted, incremental full-text index of agent
// transcripts, the versioned transcript parsers that feed it, and
// `agents import`. Text is redacted before anything is written.
package index

import (
	"math"
	"regexp"
	"strings"
)

// Mask replaces every secret Redact finds.
const Mask = "[redacted]"

// RedactorVersion changes whenever the rules below change, so index
// entries written under older rules are redacted again.
const RedactorVersion = "5"

// Secret patterns. Order matters: whole blocks first, then credentials in
// URLs and command lines, prefixed tokens, assignments, and last anything
// that merely looks random.
var (
	privateKey = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----(?s:.*?)(?:-----END [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----|\z)`)
	// The userinfo runs to the last '@' before the host, so an '@' inside
	// the password is covered.
	urlUser    = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^/\s?#]*@`)
	authScheme = regexp.MustCompile(`(?i)\b(bearer|basic|token)[ \t]+([A-Za-z0-9._~+/=-]{3,})`)
	curlUser   = regexp.MustCompile(`(^|\s)(-u|--user)([ \t]+|=)([^\s:/]+):([^\s@]+)`)
	shortPass  = regexp.MustCompile(`(^|\s)-p([^\s-]\S{5,})`)
	// prefixed: distinctive token formats match even glued to the word
	// before them ("abcghp_..."); a leaked token needs no space in front
	// of it. The short generic prefixes (sk-, pk-, rk-, SK) keep a word
	// boundary, or they would match inside "task-management-plan" and
	// "risk-assessment-framework".
	prefixed = regexp.MustCompile(`(?:` +
		`(?:sk|pk|rk)_(?:live|test)_[A-Za-z0-9]{10,}` +
		`|gh[pousr]_[A-Za-z0-9]{16,}` +
		`|github_pat_[A-Za-z0-9_]{20,}` +
		`|glpat-[A-Za-z0-9_-]{20,}` +
		`|xox[abposr]-[A-Za-z0-9-]{10,}` +
		`|xapp-[A-Za-z0-9-]{10,}` +
		`|hf_[A-Za-z0-9]{20,}` +
		`|npm_[A-Za-z0-9]{20,}` +
		`|shp(?:at|ca|pa|ss)_[A-Fa-f0-9]{20,}` +
		`|dop_v1_[a-f0-9]{20,}` +
		`|ya29\.[A-Za-z0-9_-]{20,}` +
		`|(?:AKIA|ASIA)[0-9A-Z]{16}` +
		`|AIza[0-9A-Za-z_-]{35}` +
		`)|\b(?:` +
		`(?:sk|pk|rk)-[A-Za-z0-9_-]{10,}` +
		`|SK[0-9a-fA-F]{32}` +
		`)`)
	// An assignment, a flag or a "key value" pair whose key mentions a
	// secret. Whether the value is masked is decided by maskKV; the key
	// always stays visible.
	secretKV = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_.\\-])(-{0,2}[A-Za-z0-9_.-]*?(?:secret|passw|pwd|pass|key|token|auth|credential|cookie|session|private)[A-Za-z0-9_.-]*)` + kvTail)
	// A YAML key naming a secret whose value is on the next, deeper line.
	yamlNext = regexp.MustCompile(`(?im)^([ \t]*)(-?[ \t]*["']?[A-Za-z0-9_.-]*(?:secret|passw|pwd|token|api_?key|credential|private_?key)[A-Za-z0-9_.-]*["']?[ \t]*:[ \t]*\n)([ \t]+)([^\s][^\n]*)`)
	// argFlag is a secret flag and its value as two quoted elements of an
	// argv array: on one line (TOML, JSON) or one element per line, as a
	// rendered diff shows it ("+ " or "- " before the value's line).
	argFlag = regexp.MustCompile(`(?i)(["'])(--?[A-Za-z0-9_.-]*(?:secret|passw|pwd|pass|key|token|auth|credential|cookie|session|private)[A-Za-z0-9_.-]*)(["'])([ \t]*,[ \t]*(?:\n[+ -]?[ \t]*)?)("[^"\n]*"|'[^'\n]*')`)
	opaque  = regexp.MustCompile(`[A-Za-z0-9+/_-]{32,}={0,2}`)
	// sessionName is a tmux session name as cairn makes them: a project
	// slug: words of letters with at most one number inside (e2e, demo2),
	// or numbers (demo_2, cairn-e2e-12345); letters and digits interleaved
	// (s3cr3tt0k3n1234) are not a name.
	sessionName = regexp.MustCompile(`^[a-z]+(?:[0-9]+[a-z]*)?(?:[-_.](?:[a-z]+(?:[0-9]+[a-z]*)?|[0-9]+))*$`)
	// numberedName is a temporary directory's name: a name then a number
	// (TestFoo2160995846, go-build123…), kept only directly under /tmp.
	numberedName = regexp.MustCompile(`^[A-Za-z][A-Za-z_.-]{0,40}[A-Za-z_.-][0-9]{4,}$`)
	hexOrID      = regexp.MustCompile(`^(?:[0-9a-fA-F]{32,}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)
)

// kvTail is the closing quote of a (possibly escaped) JSON key, the
// separator ('=', ':' or blanks) and the value: already masked, quoted,
// escaped-quoted, a one-line object, an opener and the quoted string after
// it ("password": ["x"]), or bare. maskKV keeps a bare run of openers
// that is only structure (see structural).
const kvTail = `(\\?["']?)([ \t]*[:=][ \t]*|[ \t]+)(\[redacted\]|\\"(?:[^"\\\n]|\\[^"\n])*\\"|"[^"\n]*"|'[^'\n]*'|\{[^{}\n]*\}|[\[{][ \t]*(?:"[^"\n]*"|'[^'\n]*')|[^\s"',;}\]\\]+)`

// Redact masks secrets in s and keeps the names around them:
//   - private key blocks, URL credentials (to the last '@'), bearer, basic
//     and token credentials, curl -u and mysql -p passwords;
//   - well-known token formats (sk-, sk_live_, ghp_, AKIA, ASIA, xoxb-,
//     hf_, npm_, ya29. ...);
//   - the values of assignments, flags and JSON or YAML members whose key
//     names a secret (password, secret, token, auth, session, cookie,
//     api key ...), the key itself kept; a key that only contains such a
//     word (monkey, keyboard) needs a credential-like value, and a short
//     number is kept (max_tokens=4096);
//   - long strings that look random (at least 32 characters, letters and
//     digits, entropy over 4 bits), or the random segments of a path.
//
// Hex digests (git SHAs), UUIDs, paths, identifiers and prose are kept.
// Redact is idempotent.
func Redact(s string) string { return RedactFields(s, nil) }

// RedactFields is Redact that also masks the values of the given field
// names (an adapter's history.secret_fields, validated as [A-Za-z0-9_.-]).
func RedactFields(s string, fields []string) string {
	// Each pattern runs only when the text holds a literal it needs: most
	// text (diffs, prose, file bodies) holds none, and the regexps cost
	// about half a second per MiB. Masking only removes text and adds
	// "[redacted]", so what the original lacks the masked text lacks too.
	// The (?i) patterns fold U+017F (ſ) to s; ToLower already maps the
	// Kelvin sign to k.
	lower := strings.ReplaceAll(strings.ToLower(s), "ſ", "s")
	has := func(t string, subs ...string) bool {
		for _, sub := range subs {
			if strings.Contains(t, sub) {
				return true
			}
		}
		return false
	}
	if strings.Contains(s, "PRIVATE KEY") {
		s = privateKey.ReplaceAllString(s, Mask)
	}
	if strings.Contains(s, "://") {
		s = urlUser.ReplaceAllString(s, "${1}"+Mask+"@")
	}
	if has(lower, "bearer", "basic", "token") {
		s = authScheme.ReplaceAllStringFunc(s, func(m string) string {
			sub := authScheme.FindStringSubmatch(m)
			scheme, cred := sub[1], sub[2]
			if !credentialLike(cred) && (!strings.EqualFold(scheme, "bearer") || len(cred) < 6) {
				return m // "basic stuff", "token budget": prose
			}
			return scheme + " " + Mask
		})
	}
	if strings.Contains(s, "-u") {
		s = curlUser.ReplaceAllString(s, "${1}${2}${3}${4}:"+Mask)
	}
	if strings.Contains(s, "-p") {
		s = shortPass.ReplaceAllStringFunc(s, func(m string) string {
			sub := shortPass.FindStringSubmatch(m)
			if v := sub[2]; v != Mask && hasLetter(v) && (hasDigit(v) || hasSymbol(v)) {
				return sub[1] + "-p" + Mask
			}
			return m
		})
	}
	if has(s, prefixedLiterals...) {
		s = prefixed.ReplaceAllString(s, Mask)
	}
	if has(lower, secretWords...) {
		s = yamlNext.ReplaceAllStringFunc(s, func(m string) string {
			sub := yamlNext.FindStringSubmatch(m)
			indent, next, val := sub[1], sub[3], sub[4]
			if len(next) <= len(indent) || strings.Contains(val, ": ") || val == Mask {
				return m
			}
			return indent + sub[2] + next + Mask
		})
		s = replaceKVTail(secretKV, s, maskKVTail)
		s = replaceKV(argFlag, s, func(key, _, v, _ string) bool {
			v = unquote(v)
			return v != "" && v != Mask && classify(key) != keyWeak
		})
	}
	if re := fieldsPattern(fields); re != nil {
		s = replaceKV(re, s, func(_, _, v, _ string) bool { return unquote(v) != Mask })
	}
	if !hasTokenRun(s, 32) {
		return s
	}
	return opaque.ReplaceAllStringFunc(s, maskRandom)
}

// prefixedLiterals are the literals one of which every match of prefixed
// holds (case as written there).
var prefixedLiterals = []string{"_live_", "_test_", "gh", "github_pat_", "glpat-", "xox", "xapp-", "hf_", "npm_", "shp",
	"dop_v1_", "ya29.", "AKIA", "ASIA", "AIza", "sk-", "pk-", "rk-", "SK"}

// secretWords are the lowercase words one of which every key matched by
// secretKV, yamlNext and argFlag holds.
var secretWords = []string{"secret", "pwd", "pass", "key", "token", "auth", "credential", "cookie", "session", "private"}

// hasTokenRun reports whether s holds n characters of opaque's class in
// a row.
func hasTokenRun(s string, n int) bool {
	run := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '_' || c == '-' {
			if run++; run >= n {
				return true
			}
			continue
		}
		run = 0
	}
	return false
}

// replaceKV replaces the value of each match of re (groups: prefix, key,
// quote, separator, value) for which mask(key, separator, value, rest)
// holds; rest is the text after the value.
func replaceKV(re *regexp.Regexp, s string, mask func(key, sep, val, rest string) bool) string {
	return replaceKVTail(re, s, func(key, sep, val, rest string) int {
		if mask(key, sep, val, rest) {
			return 0
		}
		return -1
	})
}

// replaceKVTail is replaceKV where mask also says how much of rest to
// mask with the value: -1 keeps the value, 0 masks the value only, n > 0
// masks the value and the first n bytes of rest.
func replaceKVTail(re *regexp.Regexp, s string, mask func(key, sep, val, rest string) int) string {
	idx := re.FindAllStringSubmatchIndex(s, -1)
	if idx == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		g := func(i int) string { return s[m[2*i]:m[2*i+1]] }
		if m[10] < last {
			continue // inside a tail already masked
		}
		n := mask(g(2), g(4), g(5), s[m[11]:])
		if n < 0 {
			continue
		}
		b.WriteString(s[last:m[10]])
		b.WriteString(Mask)
		last = m[11] + n
	}
	b.WriteString(s[last:])
	return b.String()
}

type keyClass int

const (
	keyWeak   keyClass = iota // contains a secret word: monkey, keyboard, passage
	keyMedium                 // is one: key, pass, db_pass, key_id
	keyStrong                 // names a secret: password, secret, token, api_key, auth, session
)

var strongWords = []string{"secret", "passw", "pwd", "credential", "private", "cookie", "session",
	"apikey", "api_key", "api-key", "accesskey", "access_key", "access-key", "token"}

func classify(key string) keyClass {
	k := strings.ToLower(strings.TrimLeft(key, "-"))
	for _, w := range strongWords {
		if strings.Contains(k, w) {
			return keyStrong
		}
	}
	// auth, oauth, x-auth, authorization; not author.
	for rest := k; ; {
		i := strings.Index(rest, "auth")
		if i < 0 {
			break
		}
		rest = rest[i+4:]
		if !strings.HasPrefix(rest, "or") || strings.HasPrefix(rest, "oriz") {
			return keyStrong
		}
	}
	for _, w := range []string{"pass", "key"} {
		if k == w || strings.HasPrefix(k, w+"_") || strings.HasPrefix(k, w+"-") || strings.HasPrefix(k, w+".") ||
			strings.HasSuffix(k, "_"+w) || strings.HasSuffix(k, "-"+w) || strings.HasSuffix(k, "."+w) {
			return keyMedium
		}
	}
	return keyWeak
}

// maskKVTail is maskKV, except that error prose after a key ("token: not
// set") is kept only when nothing credential-like follows it on the line
// and the key is not one that only ever names a credential (api_key,
// auth); otherwise the value and the rest of its line are masked, since
// a secret may follow the prose word ("api_key: failed: hunter2").
func maskKVTail(key, sep, val, rest string) int {
	if strings.HasPrefix(val, "[") || strings.HasPrefix(val, "{") {
		if secretName(key) {
			return closerAt(val, rest)
		}
		if structural(val, rest) {
			return -1
		}
	}
	v := unquote(val)
	if strings.Trim(sep, " \t") != ":" || v == "" || v == Mask || !errorChain(v, rest) {
		if maskKV(key, sep, val, rest) {
			return 0
		}
		return -1
	}
	line, _, _ := strings.Cut(rest, "\n")
	k := strings.ToLower(key)
	strict := strings.Contains(k, "api") || strings.Contains(k, "auth") || classify(key) == keyMedium
	if !strict && !credentialLikeIn(line) {
		if maskKV(key, sep, val, rest) {
			return 0
		}
		return -1
	}
	return len(line)
}

// credentialLikeIn reports whether any word of line looks like a credential.
func credentialLikeIn(line string) bool {
	for _, w := range strings.Fields(line) {
		if strings.HasPrefix(w, "/") || strings.HasPrefix(w, "~/") || strings.HasPrefix(w, "./") {
			continue // a path in an error message
		}
		if credentialLike(strings.Trim(w, ":,;.()\"'")) {
			return true
		}
	}
	return false
}

// maskKV decides whether the value of a secret-sounding key is masked;
// rest is the text after the value.
func maskKV(key, sep, val, rest string) bool {
	v := unquote(val)
	if v == "" || v == Mask {
		return false
	}
	switch strings.ToLower(v) {
	case "bearer", "basic", "token": // the credential after it is masked on its own
		return false
	}
	class := classify(key)
	k := strings.ToLower(key)
	alwaysSecret := strings.Contains(k, "passw") || strings.Contains(k, "pwd") || strings.Contains(k, "secret")
	if allDigits(v) && len(v) <= 6 && !alwaysSecret {
		return false // max_tokens=4096, session 3
	}
	switch {
	case strings.Trim(sep, " \t") == "" && strings.HasPrefix(key, "-"): // --password v
		return class != keyWeak
	case strings.Trim(sep, " \t") == "" && k == "session" && len(v) <= 31 && sessionName.MatchString(v):
		return false // "session demo_2 created": a tmux session's name
	case strings.Trim(sep, " \t") == "": // "password hunter2", not "password is wrong"
		return class == keyStrong && credentialLike(v) && !hexOrID.MatchString(v)
	case strings.Contains(sep, "="):
		return class != keyWeak || credentialLike(v)
	default: // ':'
		if !alwaysSecret && errorChain(v, rest) {
			return false // "tmux list-sessions: signal: interrupt"
		}
		return class == keyStrong || credentialLike(v)
	}
}

// secretName reports whether key names a secret by its last word (split
// at case changes and _ - . @): DB_PASSWORD, api_key, sessionToken,
// claude@session, not SessionEnd. A list or object under such a key is
// masked whole.
func secretName(key string) bool {
	k := strings.TrimLeft(key, "-")
	i := strings.LastIndexAny(k, "_-.@")
	w := k[i+1:]
	for j := len(w) - 1; j > 0; j-- {
		if w[j] >= 'A' && w[j] <= 'Z' && w[j-1] >= 'a' && w[j-1] <= 'z' {
			w = w[j:]
			break
		}
	}
	switch strings.ToLower(w) {
	case "secret", "secrets", "password", "passwd", "pass", "pwd", "token", "tokens", "key", "keys", "apikey",
		"auth", "authorization", "cookie", "cookies", "credential", "credentials", "session", "private", "privatekey":
		return true
	}
	return false
}

// closerAt is how much of rest a list or object value ends in: through
// the closer matching its opener (quoted strings skipped), else the end
// of the line.
func closerAt(val, rest string) int {
	line, _, _ := strings.Cut(rest, "\n")
	v := val + line
	depth, quote := 0, byte(0)
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case quote != 0:
			switch c {
			case '\\':
				i++
			case quote:
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			if depth--; depth == 0 {
				return max(0, i+1-len(val))
			}
		}
	}
	return len(line)
}

// structural reports whether a bare value is only JSON structure (under a
// key that does not name a secret), kept so a diff of a settings file
// stays readable: one opener ([ or {) ending its
// line ("SessionEnd": [), or a run of openers followed by a quote
// ("SessionEnd":[{"hooks"). Anything else after an opener is masked.
func structural(val, rest string) bool {
	if val == "" || strings.Trim(val, "[{") != "" {
		return false
	}
	line, _, _ := strings.Cut(rest, "\n")
	if strings.TrimRight(line, " \t\r") == "" {
		return true
	}
	return len(val) >= 2 && strings.HasPrefix(rest, `"`)
}

// errorChain reports whether a value after ':' is a word of error prose
// rather than a credential, from a fixed list only (any other word, prose
// after it or not, may be a password): an error-prose word ("needs a
// session: check inside ...", "token: not set"), or an error verb that
// Go's error wrapping follows with ':' ("tmux list-sessions: signal:
// interrupt", "read session: context canceled").
func errorChain(v, rest string) bool {
	w, colon := strings.CutSuffix(v, ":")
	if proseWords[w] {
		return colon || rest == "" || rest[0] == ' ' || rest[0] == '\n'
	}
	return errorVerbs[w] && colon
}

// proseWords are words an error or hint puts after "key:".
var proseWords = map[string]bool{"check": true, "not": true, "no": true, "none": true, "failed": true, "is": true,
	"missing": true, "unknown": true, "invalid": true, "empty": true, "unset": true, "required": true, "expired": true,
	"denied": true, "refused": true, "unavailable": true, "context": true, "exit": true, "see": true, "run": true}

// errorVerbs are the operations Go errors name before ':'.
var errorVerbs = map[string]bool{"signal": true, "exit": true, "read": true, "write": true, "open": true, "dial": true,
	"exec": true, "fork": true, "wait": true, "kill": true, "stat": true, "context": true}

func unquote(v string) string {
	if len(v) >= 4 && strings.HasPrefix(v, `\"`) && strings.HasSuffix(v, `\"`) {
		return v[2 : len(v)-2]
	}
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return v[1 : len(v)-1]
	}
	return v
}

// credentialLike reports whether a word looks like a password or token
// rather than prose: letters with digits or symbols, or random-looking.
func credentialLike(v string) bool {
	if strings.ContainsAny(v, " \t") {
		return false
	}
	if len(v) >= 6 && hasLetter(v) && (hasDigit(v) || hasSymbol(v)) {
		return true
	}
	return len(v) >= 16 && entropy(v) > 3.5
}

// fieldsPattern matches an assignment to one of fields; nil when none.
func fieldsPattern(fields []string) *regexp.Regexp {
	quoted := make([]string, 0, len(fields))
	for _, f := range fields {
		if f != "" {
			quoted = append(quoted, regexp.QuoteMeta(f))
		}
	}
	if len(quoted) == 0 {
		return nil
	}
	return regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_.-])(` + strings.Join(quoted, "|") + `)` + kvTail)
}

// maskRandom masks a long run of token characters that looks random. A
// run with slashes is a path unless it is random as a whole; then only its
// random segments are masked.
func maskRandom(m string) string {
	if !strings.Contains(m, "/") {
		if len(m) >= 32 && randomRun(m, 4.0) {
			return Mask
		}
		return m
	}
	segs := strings.Split(m, "/")
	wordy := false
	for _, seg := range segs {
		if len(seg) >= 3 && allLower(seg) {
			wordy = true
		}
	}
	if whole := strings.ReplaceAll(m, "/", ""); !wordy && len(m) >= 32 && mixedCase(whole) && entropy(m) > 4.0 && !identifierLike(whole) {
		return Mask
	}
	changed := false
	for i, seg := range segs {
		tmpDir := i > 0 && segs[i-1] == "tmp" && numberedName.MatchString(seg)
		if len(seg) >= 16 && !tmpDir && randomRun(seg, 3.5) {
			segs[i], changed = Mask, true
		}
	}
	if !changed {
		return m
	}
	return strings.Join(segs, "/")
}

// randomRun reports whether s (no slashes) looks like a key: not a digest
// or UUID, letters and digits, not an identifier, entropy over min bits.
func randomRun(s string, min float64) bool {
	core := strings.TrimRight(s, "=")
	if hexOrID.MatchString(core) || !hasDigit(core) || !hasLetter(core) || identifierLike(core) {
		return false
	}
	return entropy(core) > min
}

// identifierLike reports whether s reads as words: CamelCase (most letters
// in lowercase runs of three or more, with capitals between) or words
// joined by '_' or '-'.
func identifierLike(s string) bool {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '_' || r == '-' })
	if len(parts) >= 3 {
		alpha := 0
		for _, p := range parts {
			if isAlpha(p) {
				alpha++
			}
		}
		if alpha*4 >= len(parts)*3 {
			return true
		}
	}
	if !hasUpper(s) {
		return false
	}
	inRuns, run := 0, 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) && s[i] >= 'a' && s[i] <= 'z' {
			run++
			continue
		}
		if run >= 3 {
			inRuns += run
		}
		run = 0
	}
	return inRuns*2 >= len(s)
}

// mixedCase reports whether at least 15% of s is upper and 15% lower case.
func mixedCase(s string) bool {
	var up, low int
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= 'A' && c <= 'Z':
			up++
		case c >= 'a' && c <= 'z':
			low++
		}
	}
	return up*100 >= len(s)*15 && low*100 >= len(s)*15
}

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }

func hasUpper(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r >= 'A' && r <= 'Z' }) >= 0
}

func hasLetter(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) >= 0
}

func hasSymbol(s string) bool { return strings.ContainsAny(s, "!#$%&*+-./:;<=>?@^_~|") }

func allDigits(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) < 0
}

func allLower(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 'a' || r > 'z' }) < 0
}

func isAlpha(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') }) < 0
}

// entropy is the Shannon entropy of s in bits per byte.
func entropy(s string) float64 {
	if s == "" {
		return 0
	}
	var n [256]int
	for i := 0; i < len(s); i++ {
		n[s[i]]++
	}
	var h float64
	for _, c := range n {
		if c > 0 {
			p := float64(c) / float64(len(s))
			h -= p * math.Log2(p)
		}
	}
	return h
}

// SecretName reports whether name is an assignment, flag or header name
// that holds a credential (GITHUB_TOKEN, API_KEY, Authorization, db_pass),
// by the same rules Redact applies to keys. A name that only contains such a
// word (KEYBOARD, author) is not one.
func SecretName(name string) bool { return classify(name) >= keyMedium }

// RedactArgv is argv with every argument redacted (Redact) and the
// argument after a secret flag ("--password", "x" as two elements)
// masked whole, as Redact masks "--password x". nil stays nil.
func RedactArgv(argv []string) []string {
	if argv == nil {
		return nil
	}
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = Redact(a)
		if i > 0 && a != "" && secretFlag(argv[i-1]) {
			out[i] = Mask
		}
	}
	return out
}

// secretFlag reports whether a is a flag whose value Redact masks: it
// would mask a credential after it.
func secretFlag(a string) bool {
	return strings.HasPrefix(a, "-") && !strings.ContainsAny(a, " \t\n=") &&
		strings.HasSuffix(Redact(a+" Zx9Qw7Er5"), " "+Mask)
}
