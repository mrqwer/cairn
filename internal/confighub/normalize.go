package confighub

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"

	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
)

// Normalize removes a leading UTF-8 BOM and turns CRLF into LF. A lone \r
// stays: an editor's line-ending churn is not a change of meaning, a bare
// carriage return may be. It is mdblock.Normalize, so block hashes and the
// block editor agree.
func Normalize(b []byte) []byte { return mdblock.Normalize(b) }

// ContentHash is the sha256 (hex) of Normalize(b).
func ContentHash(b []byte) string {
	sum := sha256.Sum256(Normalize(b))
	return hex.EncodeToString(sum[:])
}

// CanonicalJSON encodes v compactly with object keys sorted and numbers in
// one form, so a value parsed from JSON (json.Number) and the same value
// decoded from TOML (int64, float64) encode alike. HTML characters are not
// escaped. It is jsonedit.CanonicalJSON, so plan hashes and the JSON
// editor's element hashes agree.
func CanonicalJSON(v any) ([]byte, error) { return jsonedit.CanonicalJSON(v) }

// ValueHash is the sha256 (hex) of CanonicalJSON(v); a value that cannot
// be encoded hashes to "" and so never equals another.
func ValueHash(v any) string { return jsonedit.ValueHash(v) }

// DirHash identifies a rendered directory: the hash over its sorted file
// names and the sha256 of each file's raw bytes. Unlike ContentHash it does
// not normalise line endings: skill files are owned byte for byte and may
// be binary.
func DirHash(files map[string][]byte) string {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, n := range names {
		h.Write([]byte(n))
		h.Write([]byte{0})
		sum := sha256.Sum256(files[n])
		h.Write([]byte(hex.EncodeToString(sum[:])))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}
