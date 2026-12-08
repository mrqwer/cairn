package jsonedit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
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

// canonNumbers rewrites every json.Number: an integer stays as written, any
// other number becomes its shortest float64 form (1.0 → 1, 1e2 → 100).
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
		if _, err := strconv.ParseInt(string(x), 10, 64); err == nil {
			return x
		}
		if f, err := x.Float64(); err == nil {
			if f == float64(int64(f)) && f >= -1e15 && f <= 1e15 {
				return json.Number(strconv.FormatInt(int64(f), 10))
			}
			return json.Number(strconv.FormatFloat(f, 'g', -1, 64))
		}
		return x
	}
	return v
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
