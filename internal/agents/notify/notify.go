// Package notify decides when a conversation's live state change deserves
// a desktop notification and sends it with notify-send (spec §9.4). The
// decision is pure: a ledger of the last state seen per conversation makes
// notifications fire on transitions only, de-duplicated and rate-limited.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/ui"
)

// Config is agents.notify.
type Config struct {
	// Enabled sends notifications; when off the ledger still follows the
	// states, so turning it on does not replay old transitions.
	Enabled bool
	// MinInterval is the shortest time between two notifications of the
	// same state of one conversation (waiting → working → waiting flapping).
	MinInterval time.Duration
	// MaxPerMinute caps notifications over all conversations; 0 is no cap.
	MaxPerMinute int
}

// Entry is what the ledger knows of one conversation.
type Entry struct {
	State      string    `json:"state"`
	Notified   string    `json:"notified,omitempty"`
	NotifiedAt time.Time `json:"notified_at,omitzero"`
}

// Ledger is the watcher's memory, kept across restarts.
type Ledger struct {
	// Seeded is false until the first Decide; that one only records the
	// states, so a watcher started after a reboot does not replay them.
	Seeded bool             `json:"seeded"`
	Seen   map[string]Entry `json:"seen"`
	// Sent are the times of recent notifications (the global cap).
	Sent []time.Time `json:"sent,omitempty"`
}

// Notice is one notification to send.
type Notice struct {
	ID, Name, Project, State, Reason string
}

// States are the states that notify.
var States = []string{conv.StateWaiting, conv.StateDone, conv.StateFailed}

func notifies(s string) bool {
	for _, x := range States {
		if s == x {
			return true
		}
	}
	return false
}

// Decide compares the conversations' states (as state reports them, e.g.
// a dead tool counted as stopped) with the ledger, returns the
// notifications to send and how many the caps held back, and updates the
// ledger. Only a change into waiting, done or failed notifies; the same
// state of one conversation again within MinInterval does not; at most
// MaxPerMinute are sent per minute, the rest are dropped (the transition
// is past, they are not sent later). Conversations no longer listed are
// forgotten.
func Decide(l *Ledger, convs []conv.Conversation, state func(conv.Conversation) string, cfg Config, now time.Time) (out []Notice, suppressed int) {
	if l.Seen == nil {
		l.Seen = map[string]Entry{}
	}
	first := !l.Seeded
	l.Seeded = true
	kept := l.Sent[:0]
	for _, t := range l.Sent {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	l.Sent = kept
	// Oldest change first, so a cap keeps the ones waiting longest.
	cs := append([]conv.Conversation(nil), convs...)
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].LastActivityAt.Before(cs[j].LastActivityAt) })
	live := make(map[string]bool, len(cs))
	for _, c := range cs {
		live[c.ID] = true
		s := state(c)
		prev, known := l.Seen[c.ID]
		e := prev
		e.State = s
		l.Seen[c.ID] = e
		if first || !cfg.Enabled || !notifies(s) || (known && prev.State == s) {
			continue
		}
		if prev.Notified == s && now.Sub(prev.NotifiedAt) < cfg.MinInterval {
			continue
		}
		if cfg.MaxPerMinute > 0 && len(l.Sent) >= cfg.MaxPerMinute {
			suppressed++
			continue
		}
		e.Notified, e.NotifiedAt = s, now
		l.Seen[c.ID] = e
		l.Sent = append(l.Sent, now)
		reason := ""
		if s == conv.StateWaiting {
			reason = c.WaitingReason
		}
		out = append(out, Notice{ID: c.ID, Name: c.Name, Project: c.Project, State: s, Reason: reason})
	}
	for id := range l.Seen {
		if !live[id] {
			delete(l.Seen, id)
		}
	}
	return out, suppressed
}

// markup escapes the characters notification servers read as markup.
var markup = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// plain is free text made safe to show: secrets redacted (as in the search
// index), control characters removed, one line, at most max runes.
func plain(s string, max int) string {
	s = ui.SafeLine(index.Redact(s))
	if r := []rune(s); len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}

// body is plain text escaped for the body, which servers read as markup.
func body(s string, max int) string { return markup.Replace(plain(s, max)) }

// Message is the notification's summary (plain text: servers show it as
// is) and body (markup-escaped).
func Message(n Notice) (summary, text string) {
	name := n.Name
	if name == "" {
		name = n.ID
	}
	verb := map[string]string{conv.StateWaiting: "is waiting for you", conv.StateDone: "finished", conv.StateFailed: "failed"}[n.State]
	if verb == "" {
		verb = n.State
	}
	summary = "cairn: " + plain(name, 80) + " " + verb
	var parts []string
	if n.Project != "" {
		parts = append(parts, body(n.Project, 60))
	}
	if n.Reason != "" {
		parts = append(parts, body(n.Reason, 200))
	}
	if len(parts) > 0 {
		text = strings.Join(parts, " · ") + "\n"
	}
	text += "cairn agents jump " + body(n.ID, 64)
	return summary, text
}

// Args is the notify-send argv after the binary: options, then "--" so a
// name starting with "-" is never an option.
func Args(n Notice) []string {
	urgency := "normal"
	if n.State == conv.StateFailed {
		urgency = "critical"
	}
	summary, body := Message(n)
	return []string{"--app-name=cairn", "--urgency=" + urgency, "--", summary, body}
}

// Send runs notify-send (bin) once for n.
func Send(ctx context.Context, run execx.Runner, bin string, n Notice) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if out, err := run.Run(ctx, bin, Args(n)...); err != nil {
		return fmt.Errorf("notify-send: %v: %s", err, ui.SafeLine(string(out)))
	}
	return nil
}

// LoadLedger reads the ledger; a missing or unreadable one starts over
// (unseeded), so a corrupt file never stops the watcher.
func LoadLedger(root fsx.Root, path string) (Ledger, error) {
	var l Ledger
	b, err := root.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Ledger{}, nil
	}
	if err != nil {
		return Ledger{}, err
	}
	if json.Unmarshal(b, &l) != nil {
		return Ledger{}, nil
	}
	return l, nil
}

// SaveLedger writes the ledger atomically, owner-only.
func SaveLedger(root fsx.Root, path string, l Ledger) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return root.WriteAtomic(path, b, 0o600)
}
