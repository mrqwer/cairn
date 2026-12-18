package board

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/mrqwer/cairn/v4/internal/history"
)

// The history has no rotation and keeps whole files before and after
// each change, so a long notes file saved many times would make it grow
// fast. A board change is therefore recorded compactly: only the lines
// that changed (the common first and last lines cut), with the cut
// lengths and both sides' hashes in the event's ops. cairn undo rebuilds
// the whole file from the file as it is (Expand, the undo hook the CLI
// registers for "board."); restore of such an event is refused.

// compactMin is the size (before and after together) below which a
// change is kept whole.
const compactMin = 4 << 10

// Ops is how a compacted change was cut: Pre bytes before and Suf bytes
// after the recorded part are the file's own; Before and After are the
// SHA-256 of the whole sides.
type Ops struct {
	Compact int    `json:"compact"`
	Pre     int    `json:"pre"`
	Suf     int    `json:"suf"`
	Before  string `json:"before"`
	After   string `json:"after"`
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Compact is c recorded as its changed lines with the ops that rebuild
// it; a small change, a created or removed file is returned whole (nil
// ops).
func Compact(c history.FileChange) (history.FileChange, json.RawMessage) {
	b, a := c.Before, c.After
	if !c.BeforeExists || !c.AfterExists || len(b)+len(a) < compactMin {
		return c, nil
	}
	lim := min(len(b), len(a))
	pre := 0
	for pre < lim && b[pre] == a[pre] {
		pre++
	}
	pre = bytes.LastIndexByte(b[:pre], '\n') + 1 // whole lines
	suf := 0
	for suf < lim-pre && b[len(b)-1-suf] == a[len(a)-1-suf] {
		suf++
	}
	for suf > 0 && (b[len(b)-suf-1] != '\n' || a[len(a)-suf-1] != '\n') {
		suf--
	}
	if pre+suf < compactMin/2 {
		return c, nil
	}
	ops, err := json.Marshal(Ops{Compact: 1, Pre: pre, Suf: suf, Before: sum(b), After: sum(a)})
	if err != nil {
		return c, nil
	}
	out := c
	out.Before = bytes.Clone(b[pre : len(b)-suf])
	out.After = bytes.Clone(a[pre : len(a)-suf])
	return out, ops
}

// ErrMoved: the file is at neither side of a compacted change.
var ErrMoved = errors.New("the board file changed since (another cairn wrote it)")

// IsCompact reports whether ops are a compacted change's.
func IsCompact(ops json.RawMessage) bool {
	var o Ops
	return len(ops) > 0 && json.Unmarshal(ops, &o) == nil && o.Compact == 1
}

// Expand rebuilds both whole sides of change c (recorded with ops) from
// cur, the file as it is now, which must be at one of them. Without
// compact ops c is whole and returned as it is.
func Expand(c history.FileChange, ops json.RawMessage, cur []byte) (before, after []byte, err error) {
	var o Ops
	if len(ops) == 0 || json.Unmarshal(ops, &o) != nil || o.Compact != 1 {
		return c.Before, c.After, nil
	}
	if o.Pre < 0 || o.Suf < 0 || o.Pre+o.Suf > len(cur) {
		return nil, nil, ErrMoved
	}
	build := func(mid []byte) []byte {
		out := make([]byte, 0, o.Pre+len(mid)+o.Suf)
		out = append(append(append(out, cur[:o.Pre]...), mid...), cur[len(cur)-o.Suf:]...)
		return out
	}
	switch sum(cur) {
	case o.After:
		before, after = build(c.Before), cur
	case o.Before:
		before, after = cur, build(c.After)
	default:
		return nil, nil, ErrMoved
	}
	if sum(before) != o.Before || sum(after) != o.After {
		return nil, nil, ErrMoved
	}
	return before, after, nil
}
