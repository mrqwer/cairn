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
const RedactorVersion = "6"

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
//   - a list, object or YAML block under a key that names a secret, whole,
//     to its closer or the end of its block on later lines too (each line
//     masked keeps its indent); under a key that only mentions a secret
//     (SESSION_ID, password_file), when it holds a secret-shaped value;
//   - long strings that look random (at least 32 characters, letters and
//     digits, entropy over 4 bits), or the random segments of a path.
//
// Hex digests (git SHAs), UUIDs, paths, identifiers and prose are kept.
// Redact is idempotent.
func Redact(s string) string { return RedactFields(s, nil) }

// A list, object or YAML block under a secret-named key may span lines;
// it is masked to its closer (or the end of its block) over at most
// maxValueLines lines, each masked line keeping its indent and line break.
const maxValueLines = 200

// RedactFields is Redact that also masks the values of the given field
// names (an adapter's history.secret_fields, validated as [A-Za-z0-9_.-]).
func RedactFields(s string, fields []string) string {
	out, _ := redact(s, fields)
	return out
}

// openValue is where a text ended inside a multi-line secret value: the
// depth of open brackets, or the indent width of a YAML block (yaml), so
// the next line of a stream continues it (LineRedactor).
type openValue struct {
	depth  int
	yaml   bool
	width  int  // the YAML key line's indent (yamlIndent)
	dash   bool // the YAML key is a list item (- key:)
	strict bool // the YAML key names a secret: every value in it is masked
	digits bool // a short number in the YAML block is kept (tokens: input: 1200), as maskKV keeps one
	leaves bool // brackets under a key that only mentions a secret: lines with a secret-shaped value are masked
	scalar bool // a YAML block scalar (key: |): whole lines are masked
}

func redact(s string, fields []string) (string, openValue) {
	var open openValue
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
			if k := flagKey.FindString(sub[2]); k != "" && classify("p"+k[:len(k)-1]) != keyWeak || flagKey.MatchString(sub[2]+"=") && secretFlagName("p"+sub[2]) {
				return m // -password=[…], -private_key "…": a secret key; secretKV masks its value
			}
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
		s = yamlBlocks(s, &open)
		s = replaceKVTail(secretKV, s, func(key, sep, val, rest string) int { return maskKVTail(key, sep, val, rest, &open) })
		s = replaceKV(argFlag, s, func(key, _, v, _ string) bool {
			v = unquote(v)
			return v != "" && v != Mask && classify(key) != keyWeak
		})
	}
	if re := fieldsPattern(fields); re != nil {
		s = replaceKV(re, s, func(_, _, v, _ string) bool { return unquote(v) != Mask })
	}
	if !hasTokenRun(s, 32) {
		return s, open
	}
	return opaque.ReplaceAllStringFunc(s, maskRandom), open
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
		maskLines(&b, s[m[10]:m[11]+n])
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

// maskLines writes Mask for v; when v spans lines, each later non-blank
// line keeps its indent (and a diff marker) and is masked, so the line
// count of the text stays.
func maskLines(b *strings.Builder, v string) {
	_, more, multi := strings.Cut(v, "\n")
	b.WriteString(Mask)
	for multi {
		var l string
		l, more, multi = strings.Cut(more, "\n")
		b.WriteByte('\n')
		b.WriteString(maskLine(l))
	}
}

// maskLine is l masked whole: its indent (and diff or list marker) kept.
func maskLine(l string) string {
	w := lineWidth(l)
	if strings.TrimSpace(l[w:]) == "" {
		return l
	}
	return l[:w] + Mask
}

// yamlIndent is the length of l's indent for YAML nesting: blanks and
// tabs after a diff's '+' (a marker, not indent; the next line may lack
// it), not a list's '-'. The '+' itself is not counted.
func yamlIndent(l string) int {
	i := 0
	if strings.HasPrefix(l, "+") {
		i = 1
	}
	for i < len(l) && (l[i] == ' ' || l[i] == '\t') {
		i++
	}
	return i
}

// lineWidth is the length of l's indent: blanks, tabs and the markers of a
// diff or a YAML list (+ -).
func lineWidth(l string) int {
	i := 0
	for i < len(l) && (l[i] == ' ' || l[i] == '\t' || l[i] == '+' || l[i] == '-') {
		i++
	}
	return i
}

// secretFlagName reports whether k, a flag's name after its '-', names a
// secret rather than being a mysql -p password: by its last word
// (private_key), or a secret word, a separator and more (password_file).
func secretFlagName(k string) bool {
	if secretName(k) {
		return true
	}
	l := strings.ToLower(k)
	for _, w := range []string{"password", "passwd", "pass", "pwd", "private", "secret", "token"} {
		if strings.HasPrefix(l, w) && len(l) > len(w)+1 && strings.IndexByte("_.-", l[len(w)]) >= 0 {
			return true
		}
	}
	return false
}

// flagKey is a key and '=' or ':' at the start of what follows "-p" in an
// argv flag (-password=…).
var flagKey = regexp.MustCompile(`^[A-Za-z0-9_.-]+[=:]`)

// scanValue scans a then b (one text in two parts, so neither is
// copied), d brackets deep, for the closer that brings the depth to 0;
// quoted strings are skipped within a line. It stops after maxValueLines
// lines. It returns the index after the closer, else -1 with the depth
// reached and whether the text ended (not the line cap).
func scanValue(a, b string, d int) (end, depth int, eof bool) {
	quote, lines, n := byte(0), 0, len(a)+len(b)
	at := func(i int) byte {
		if i < len(a) {
			return a[i]
		}
		return b[i-len(a)]
	}
	for i := 0; i < n; i++ {
		c := at(i)
		switch {
		case c == '\n':
			if lines++; lines > maxValueLines {
				return -1, d, false
			}
			quote = 0
		case quote != 0:
			if c == '\\' && i+1 < n && at(i+1) != '\n' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[' || c == '{':
			d++
		case c == ']' || c == '}':
			if d--; d <= 0 {
				return i + 1, 0, false
			}
		}
	}
	return -1, d, true
}

// secretLeaf reports whether a list or object holds a secret-shaped value
// (secretShaped), its keys skipped.
func secretLeaf(v string) bool {
	for i := 0; i < len(v); {
		c := v[i]
		var leaf string
		switch {
		case c == '"' || c == '\'':
			j := strings.IndexAny(v[i+1:], string(c)+"\n")
			if j < 0 {
				j = len(v) - i - 1
			}
			leaf, i = v[i+1:i+1+j], i+2+j
		case strings.IndexByte(" \t\r\n[]{}(),;:=", c) >= 0:
			i++
			continue
		default:
			j := i
			for j < len(v) && strings.IndexByte(" \t\r\n[]{}(),;:=\"'", v[j]) < 0 {
				j++
			}
			leaf, i = v[i:j], j
		}
		rest := strings.TrimLeft(v[min(i, len(v)):], " \t")
		if strings.HasPrefix(rest, ":") || strings.HasPrefix(rest, "=") {
			continue // a key
		}
		if secretShaped(leaf) {
			return true
		}
	}
	return false
}

// secretShaped reports whether a value inside a list or object reads as a
// credential rather than a word, path, command, digest or id: one word of
// at least six characters with letters and digits, not a path, not a hex
// digest or UUID, not a lowercase slug (demo2, cairn-e2e-1); or a long
// random-looking run.
func secretShaped(v string) bool {
	if len(v) < 6 || v == Mask || strings.ContainsAny(v, " \t/") || hexOrID.MatchString(v) {
		return false
	}
	if hasLetter(v) && hasDigit(v) && !sessionName.MatchString(v) {
		return true
	}
	return len(v) >= 16 && entropy(v) > 3.5 && !identifierLike(v)
}

// yamlBlocks masks the values of a YAML block under a secret key ("key:"
// or "key: |" ending its line, then the deeper lines): under a key that
// names a secret (secretName) every one-word or quoted value, under a key
// that only mentions one (session_id) a secret-shaped value; prose stays.
// A block scalar's lines are masked whole. A key on the last line sets
// open, so a stream continues the block on its next line.
func yamlBlocks(s string, open *openValue) string {
	if !strings.Contains(s, ":\n") && !strings.Contains(s, ":\r\n") && !strings.Contains(s, ": |") &&
		!strings.Contains(s, ": >") && !strings.HasSuffix(strings.TrimRight(s, " \t\r"), ":") {
		return s
	}
	lines := strings.Split(s, "\n")
	changed := false
	for i := 0; i < len(lines); i++ {
		ov, ok := yamlKey(lines[i])
		if !ok {
			continue
		}
		if i == len(lines)-1 {
			*open = ov
			break
		}
		for j, n := i+1, 0; j < len(lines) && n < maxValueLines; j, n = j+1, n+1 {
			l, inside := maskYAMLLine(lines[j], ov)
			if !inside {
				break
			}
			if l != lines[j] {
				lines[j], changed = l, true
			}
			i = j
		}
	}
	if !changed {
		return s
	}
	return strings.Join(lines, "\n")
}

// yamlKey reports whether line is a YAML key naming a secret whose value
// is a block below it.
func yamlKey(line string) (openValue, bool) {
	t := strings.TrimRight(line, " \t\r")
	body, plain := strings.CutSuffix(t, ":")
	if !plain {
		i := strings.LastIndex(t, ": ")
		if i < 0 {
			return openValue{}, false
		}
		switch strings.TrimSpace(t[i+2:]) {
		case "|", "|-", "|+", ">", ">-", ">+":
		default:
			return openValue{}, false
		}
		body = t[:i]
	}
	w := lineWidth(body)
	// The key is the last word: after the indent, or after a command or
	// an opener before it ("cmd GITHUB_TOKEN:", "{token:"). After words
	// (prose, a command) only a key spelled as one (API_KEY, apiKey,
	// "token") counts, not a plain word ending a sentence ("the keys:").
	pre := body[:w+strings.LastIndexAny(body[w:], " \t{[(,")+1]
	quoted := strings.ContainsAny(body[len(pre):], "\"'")
	key := strings.Trim(body[len(pre):], "\"'\\")
	if key == "" || strings.Trim(key, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.@-") != "" {
		return openValue{}, false
	}
	if words := strings.Fields(strings.Trim(pre, "{[(,\"' \t+-")); len(words) > 0 && (len(words) > 1 || words[0] != "export") &&
		!quoted && !strings.ContainsAny(key, "_.@-") && !hasUpper(key) {
		return openValue{}, false
	}
	strict := secretName(key)
	if !strict && classify(key) == keyWeak {
		return openValue{}, false
	}
	in := yamlIndent(line)
	k := strings.ToLower(key)
	digits := !strings.Contains(k, "passw") && !strings.Contains(k, "pwd") && !strings.Contains(k, "secret")
	return openValue{yaml: true, width: in - strings.Count(line[:min(in, 1)], "+"), dash: line[in] == '-', strict: strict,
		scalar: !plain, digits: digits}, true
}

// maskYAMLLine masks l as a line of the YAML block ov; inside is false
// once l is not deeper than the key (a blank line stays inside).
func maskYAMLLine(l string, ov openValue) (string, bool) {
	if strings.TrimSpace(l) == "" {
		return l, true
	}
	// Deeper than the key, or a list at the key's indent ("key:\n- a")
	// unless the key is itself a list item.
	in := yamlIndent(l)
	if in = in - strings.Count(l[:min(in, 1)], "+"); in < ov.width || in == ov.width && (ov.dash || !strings.HasPrefix(l[yamlIndent(l):], "- ")) {
		return l, false
	}
	w := lineWidth(l)
	if ov.scalar {
		return l[:w] + Mask, true
	}
	r := strings.TrimRight(l[w:], " \t\r")
	head := ""
	if i := strings.Index(r, ": "); i > 0 && !strings.ContainsAny(r[:i], " \t") {
		head, r = r[:i+2], strings.TrimLeft(r[i+2:], " \t")
	}
	if r == "" || r == Mask || strings.HasSuffix(r, ":") || ov.digits && allDigits(r) && len(r) <= 6 {
		return l, true
	}
	quoted := len(r) >= 2 && (r[0] == '"' || r[0] == '\'') && r[len(r)-1] == r[0]
	if ov.strict && (quoted || !strings.ContainsAny(r, " \t")) {
		return l[:w] + head + Mask, true
	}
	// Words: only a secret-shaped first word is masked ("- s3cr3t && x").
	first := r
	if i := strings.IndexAny(r, " \t"); i >= 0 {
		first = r[:i]
	}
	if !secretShaped(strings.Trim(first, "\"'`()[]{},;")) {
		return l, true
	}
	return l[:w] + head + Mask + r[len(first):], true
}

// maskKVTail is maskKV, except that error prose after a key ("token: not
// set") is kept only when nothing credential-like follows it on the line
// and the key is not one that only ever names a credential (api_key,
// auth); otherwise the value and the rest of its line are masked, since
// a secret may follow the prose word ("api_key: failed: hunter2").
//
// A list or object under a key that names a secret is masked whole, to its
// matching closer on a later line too; under a key that only mentions a
// secret (SESSION_ID, password_file) it is masked whole when it holds a
// secret-shaped value. A value still open when s ends sets open.
func maskKVTail(key, sep, val, rest string, open *openValue) int {
	if strings.HasPrefix(val, "[") || strings.HasPrefix(val, "{") {
		end, depth, eof := scanValue(val, rest, 0)
		if secretName(key) {
			switch {
			case end >= 0:
				return max(0, end-len(val))
			case eof:
				*open = openValue{depth: depth}
				return len(rest)
			}
			line, _, _ := strings.Cut(rest, "\n")
			return len(line)
		}
		if classify(key) != keyWeak {
			if end >= 0 && secretLeaf(val+rest[:max(0, end-len(val))]) {
				return max(0, end-len(val))
			}
			if eof {
				*open = openValue{depth: depth, leaves: true}
			}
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

// LineRedactor redacts a text that arrives one line at a time (a command's
// output) as Redact redacts it whole: a list, object or YAML block under
// a secret key that a line leaves open is masked on the lines after it,
// to its closer or the end of its block, over at most maxValueLines lines.
// Under a key that only mentions a secret (SESSION_ID: [) the lines that
// hold a secret-shaped value are masked, since the whole value is not seen
// at once. The zero value is ready to use; it is not safe for concurrent
// use.
type LineRedactor struct {
	open  openValue
	lines int
}

// Line redacts the next line l (without its newline).
func (r *LineRedactor) Line(l string) string {
	switch {
	case r.open.depth > 0:
		r.lines++
		end, depth, _ := scanValue(l, "", r.open.depth)
		part := l
		if end >= 0 {
			part = l[:end]
		}
		masked := part
		if !r.open.leaves || secretLeaf(part) {
			masked = maskLine(part)
		}
		if end < 0 {
			if r.open.depth = depth; r.lines >= maxValueLines {
				r.open = openValue{}
			}
			return masked
		}
		r.open = openValue{}
		return masked + r.Line(l[end:])
	case r.open.yaml:
		r.lines++
		if m, inside := maskYAMLLine(l, r.open); inside {
			if r.lines >= maxValueLines {
				r.open = openValue{}
			}
			return m
		}
	}
	out, open := redact(l, nil)
	r.open, r.lines = open, 0
	return out
}
