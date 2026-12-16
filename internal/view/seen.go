package view

import (
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// The read marks of Needs you (spec v3 §3.2 "done-unread"): when the user
// last resumed or previewed each conversation. A finished turn is unread
// while its last activity is newer than its mark.

// seenKeep is how long a read mark is kept; older ones are dropped on the
// next write (Needs you looks back DoneFresh only).
const seenKeep = 7 * 24 * time.Hour

// SeenPath is the read marks' file: conversation id → time, JSON.
func SeenPath(d xdg.Dirs) string { return filepath.Join(d.State, "agents", "seen.json") }

// ReadSeen reads the read marks; a missing or broken file is none.
func ReadSeen(root fsx.Root, d xdg.Dirs) map[string]time.Time {
	m := map[string]time.Time{}
	if b, err := root.ReadFile(SeenPath(d)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// MarkSeen records that conversation id was resumed or previewed at t.
// Two writers at once may lose one mark (it only shows a row again).
func MarkSeen(root fsx.Root, d xdg.Dirs, id string, t time.Time) error {
	m := ReadSeen(root, d)
	for k, v := range m {
		if t.Sub(v) > seenKeep {
			delete(m, k)
		}
	}
	m[id] = t.UTC()
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(SeenPath(d)), 0o700); err != nil {
		return err
	}
	return root.WriteAtomic(SeenPath(d), b, 0o600)
}
