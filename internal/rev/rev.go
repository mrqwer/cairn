// Package rev computes the revisions a UI passes back with --expect-rev
// (spec §5, conflicts): a short hash of the content the UI showed. A
// revision is derived from the data on disk, so it survives a reboot and
// sees every writer (a cairn command, undo, a hand edit) without any
// bookkeeping; equal content is the same revision, which is what the UI
// saw.
package rev

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Of is the revision of content: 16 hex digits of its SHA-256.
func Of(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:8])
}

// Valid reports whether s has the form of a revision (1 to 64 lowercase
// hex digits), so it can never be read as a flag or hold a separator.
func Valid(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}
