package jsonedit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// CanonicalJSON encodes v compactly with object keys sorted and numbers in
// one form, so a value parsed from JSON (json.Number) and the same value
// decoded from TOML (int64, float64) encode alike. HTML characters are not
// escaped. A json.RawMessage is encoded as the value it holds.
func CanonicalJSON(v any) ([]byte, error) {
	raw, err := marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	return marshal(canonNumbers(generic))
}

func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// canonNumbers rewrites every json.Number with canonNumber.
func canonNumbers(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = canonNumbers(e)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = canonNumbers(e)
		}
		return x
	case json.Number:
		return json.Number(canonNumber(string(x)))
	}
	return v
}

// canonNumber is the one spelling of a number's exact value. An integer
// that fits int64 stays as written; any other number takes its shortest
// float64 form (1.0 → 1, 1e2 → 100) when that form has exactly the
// literal's value, else an exact decimal form (digits, then e<exp> unless
// it is a short integer), so two different values never share a form
// (12345678901234567890 and …891 differ, as float64 would not tell).
func canonNumber(x string) string {
	if _, err := strconv.ParseInt(x, 10, 64); err == nil {
		return x
	}
	if f, err := strconv.ParseFloat(x, 64); err == nil {
		var short string
		if f == float64(int64(f)) && f >= -1e15 && f <= 1e15 {
			short = strconv.FormatInt(int64(f), 10)
		} else {
			short = strconv.FormatFloat(f, 'g', -1, 64)
		}
		if sameValue(short, x) {
			return short
		}
	}
	neg, digits, exp, ok := decimal(x)
	if !ok {
		return x
	}
	if digits == "" {
		return "0"
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteString(digits)
	if exp >= 0 && len(digits)+exp <= 40 {
		b.WriteString(strings.Repeat("0", exp))
	} else if exp != 0 {
		b.WriteString("e" + strconv.Itoa(exp))
	}
	return b.String()
}

// sameValue reports whether two number texts denote the same decimal.
func sameValue(a, b string) bool {
	na, da, ea, oka := decimal(a)
	nb, db, eb, okb := decimal(b)
	if !oka || !okb || da != db {
		return false
	}
	return da == "" || (na == nb && ea == eb)
}

// decimal splits a JSON number into sign, significant digits (no leading
// or trailing zeros; "" for zero) and exponent: value = digits × 10^exp.
// An exponent of more than nine digits is not handled (ok false).
func decimal(s string) (neg bool, digits string, exp int, ok bool) {
	if strings.HasPrefix(s, "-") {
		neg, s = true, s[1:]
	}
	mant, e := s, ""
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		mant, e = s[:i], s[i+1:]
	}
	if e != "" {
		if len(strings.TrimLeft(e, "+-")) > 9 {
			return false, "", 0, false
		}
		n, err := strconv.Atoi(strings.TrimPrefix(e, "+"))
		if err != nil {
			return false, "", 0, false
		}
		exp = n
	}
	intPart, frac := mant, ""
	if i := strings.IndexByte(mant, '.'); i >= 0 {
		intPart, frac = mant[:i], mant[i+1:]
	}
	if intPart == "" && frac == "" {
		return false, "", 0, false
	}
	digits = strings.TrimLeft(intPart+frac, "0")
	exp -= len(frac)
	trimmed := strings.TrimRight(digits, "0")
	exp += len(digits) - len(trimmed)
	return neg, trimmed, exp, true
}

// ValueHash is the sha256 (hex) of CanonicalJSON(v); a value that cannot
// be encoded hashes to "" and so never equals another.
func ValueHash(v any) string {
	c, err := CanonicalJSON(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(c)
	return hex.EncodeToString(sum[:])
}

// rawHash is ValueHash of a raw JSON value as it stands in a document.
func rawHash(raw []byte) string { return ValueHash(json.RawMessage(raw)) }

// hash is ValueHash of a parsed value, computed once per node from the
// tree (canonical bytes written directly, no encode/decode round trip).
func (t *tree) hash(n *node) string {
	if n.hash == "" {
		var b bytes.Buffer
		t.canon(&b, n)
		sum := sha256.Sum256(b.Bytes())
		n.hash = hex.EncodeToString(sum[:])
	}
	return n.hash
}

// canon writes CanonicalJSON of n: keys sorted, compact, numbers by
// canonNumber, strings as encoding/json writes them without HTML escaping.
func (t *tree) canon(b *bytes.Buffer, n *node) {
	switch n.kind {
	case '{':
		kids := append([]*node(nil), n.kids...)
		sort.Slice(kids, func(i, j int) bool { return kids[i].key < kids[j].key })
		b.WriteByte('{')
		for i, k := range kids {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(stringJSON(k.key))
			b.WriteByte(':')
			t.canon(b, k)
		}
		b.WriteByte('}')
	case '[':
		b.WriteByte('[')
		for i, k := range n.kids {
			if i > 0 {
				b.WriteByte(',')
			}
			t.canon(b, k)
		}
		b.WriteByte(']')
	default:
		raw := t.doc[n.start:n.end]
		switch raw[0] {
		case '"':
			if bytes.IndexByte(raw, '\\') < 0 && !bytes.Contains(raw, lineSep) && !bytes.Contains(raw, paraSep) {
				b.Write(raw)
				return
			}
			var s string
			_ = json.Unmarshal(raw, &s)
			b.Write(stringJSON(s))
		case 't', 'f', 'n':
			b.Write(raw)
		default:
			b.WriteString(canonNumber(string(raw)))
		}
	}
}

var lineSep, paraSep = []byte("\u2028"), []byte("\u2029")

// stringJSON encodes s as encoding/json does without HTML escaping.
func stringJSON(s string) []byte {
	plain := !strings.ContainsAny(s, "\"\\\u2028\u2029")
	for i := 0; plain && i < len(s); i++ {
		plain = s[i] >= 0x20
	}
	if plain {
		return []byte(`"` + s + `"`)
	}
	out, _ := marshal(s)
	return out
}
