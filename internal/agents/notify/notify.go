// Package notify decides when a conversation's live state change deserves
// a desktop notification and sends it with notify-send, or on macOS with
// terminal-notifier or osascript (spec §9.4). The
// decision is pure: a ledger of the last state seen per conversation makes
// notifications fire on transitions only, de-duplicated and rate-limited.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/ui"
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
	// URL is notify.url: each notification is also pushed there ("" none),
	// whether or not the desktop ones are enabled.
	URL string
	// Context is notify.context: one notification when a conversation's
	// context use crosses CtxPct (DecideCtx).
	Context bool
	// Origin is ui.web.origin: with it each notice links to its
	// conversation in the web app (Notice.URL); "" leaves them without.
	Origin string
}

// Entry is what the ledger knows of one conversation.
type Entry struct {
	State      string    `json:"state"`
	Notified   string    `json:"notified,omitempty"`
	NotifiedAt time.Time `json:"notified_at,omitzero"`
	// CtxHigh: the context use was at CtxPct or more at the last look.
	CtxHigh bool `json:"ctx_high,omitempty"`
}

// Ledger is the watcher's memory, kept across restarts.
type Ledger struct {
	// Seeded is false until the first Decide; that one only records the
	// states, so a watcher started after a reboot does not replay them.
	Seeded bool             `json:"seeded"`
	Seen   map[string]Entry `json:"seen"`
	// Sent are the times of recent notifications (the global cap).
	Sent []time.Time `json:"sent,omitempty"`
	// CtxSeeded is false until the first DecideCtx, which only records
	// the context uses.
	CtxSeeded bool `json:"ctx_seeded,omitempty"`
}

// Notice is one notification to send.
type Notice struct {
	ID, Name, Project, State, Reason string
	// URL opens the conversation in the web app ("" none); a push carries
	// it as the Click header.
	URL string
}

// OpenURL is the link that opens conversation id in the web app at
// origin, or "" when there is no origin.
func OpenURL(origin, id string) string {
	if origin == "" {
		return ""
	}
	return strings.TrimRight(origin, "/") + "/#/c/" + url.PathEscape(id)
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
		out = append(out, Notice{ID: c.ID, Name: c.Name, Project: c.Project, State: s, Reason: reason, URL: OpenURL(cfg.Origin, c.ID)})
	}
	for id := range l.Seen {
		if !live[id] {
			delete(l.Seen, id)
		}
	}
	return out, suppressed
}

// StateContext is the state word of a context notification.
const StateContext = "context"

// CtxPct is the context use (percent) whose crossing notifies.
const CtxPct = 90

// DecideCtx returns a notification for each conversation of pct (its
// context use in percent, known ones only) that crossed CtxPct since the
// last look, and updates the ledger: once per crossing (a compaction that
// brings it under CtxPct lets the next crossing notify again), within
// the MaxPerMinute cap shared with Decide. The first call only records.
// Run it after Decide, which forgets conversations no longer listed.
func DecideCtx(l *Ledger, convs []conv.Conversation, pct map[string]int, cfg Config, now time.Time) (out []Notice, suppressed int) {
	if l.Seen == nil {
		l.Seen = map[string]Entry{}
	}
	first := !l.CtxSeeded
	l.CtxSeeded = true
	for _, c := range convs {
		p, ok := pct[c.ID]
		if !ok {
			continue
		}
		e := l.Seen[c.ID]
		high := p >= CtxPct
		crossed := high && !e.CtxHigh
		e.CtxHigh = high
		l.Seen[c.ID] = e
		if first || !crossed || !cfg.Enabled || !cfg.Context {
			continue
		}
		if cfg.MaxPerMinute > 0 && len(l.Sent) >= cfg.MaxPerMinute {
			suppressed++
			continue
		}
		l.Sent = append(l.Sent, now)
		out = append(out, Notice{ID: c.ID, Name: c.Name, Project: c.Project, State: StateContext, URL: OpenURL(cfg.Origin, c.ID),
			Reason: fmt.Sprintf("context %d%% used: compact it, or cairn agent fork %s", p, c.ID)})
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
func Message(n Notice) (summary, text string) { return message(n, body) }

// message is Message with esc making each free-text piece of the body
// safe (markup-escaped for notify-send, plain for macOS).
func message(n Notice, esc func(string, int) string) (summary, text string) {
	name := n.Name
	if name == "" {
		name = n.ID
	}
	verb := map[string]string{conv.StateWaiting: "is waiting for you", conv.StateDone: "finished", conv.StateFailed: "failed",
		StateContext: "is running out of context"}[n.State]
	if verb == "" {
		verb = n.State
	}
	summary = "cairn: " + plain(name, 80) + " " + verb
	var parts []string
	if n.Project != "" {
		parts = append(parts, esc(n.Project, 60))
	}
	if n.Reason != "" {
		parts = append(parts, esc(n.Reason, 200))
	}
	if len(parts) > 0 {
		text = strings.Join(parts, " · ") + "\n"
	}
	text += "cairn agent open " + esc(n.ID, 64)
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

// The programs that show a notification.
const (
	NotifySend       = "notify-send"
	TerminalNotifier = "terminal-notifier"
	Osascript        = "osascript"
)

// Notifier is the program that shows notifications on this system.
type Notifier struct {
	// Kind is NotifySend, TerminalNotifier or Osascript; Bin its path.
	Kind, Bin string
}

// FindNotifier picks the program for goos with look (exec.LookPath):
// notify-send off macOS; on macOS terminal-notifier when installed, else
// osascript (part of macOS). The error is a line saying what is missing.
func FindNotifier(goos string, look func(string) (string, error)) (Notifier, error) {
	if goos != "darwin" {
		if bin, err := look(NotifySend); err == nil && bin != "" {
			return Notifier{NotifySend, bin}, nil
		}
		return Notifier{}, errors.New("notify-send is not installed (package libnotify); no desktop notifications are shown")
	}
	for _, k := range []string{TerminalNotifier, Osascript} {
		if bin, err := look(k); err == nil && bin != "" {
			return Notifier{k, bin}, nil
		}
	}
	return Notifier{}, errors.New("osascript is not found; no desktop notifications are shown")
}

// osaScript shows the notification from the script's arguments, so no
// text ever becomes AppleScript source; failed plays a sound (the
// critical urgency of notify-send).
func osaScript(failed bool) []string {
	show := "display notification (item 2 of argv) with title (item 1 of argv)"
	if failed {
		show += ` sound name "Basso"`
	}
	return []string{"-e", "on run argv", "-e", show, "-e", "end run"}
}

// tnSafe keeps a terminal-notifier value from being read as an option or
// a property list (it parses its arguments as user defaults): one that
// starts with such a character gets an invisible word joiner first.
func tnSafe(s string) string {
	if s != "" && strings.IndexByte("-[({<\"'\\", s[0]) >= 0 {
		return "\u2060" + s
	}
	return s
}

// Argv is the program's argv after the binary.
func (nf Notifier) Argv(n Notice) []string {
	switch nf.Kind {
	case TerminalNotifier, Osascript:
		summary, text := message(n, plain)
		failed := n.State == conv.StateFailed
		if nf.Kind == Osascript {
			// No "--": the first argument always starts with "cairn: ",
			// so osascript reads every argument as one, never an option.
			return append(osaScript(failed), summary, text)
		}
		args := []string{"-title", tnSafe(summary), "-message", tnSafe(text), "-group", tnSafe("cairn-" + plain(n.ID, 64))}
		if failed {
			args = append(args, "-sound", "Basso")
		}
		return args
	}
	return Args(n)
}

// Send runs the notifier once for n.
func Send(ctx context.Context, run execx.Runner, nf Notifier, n Notice) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if out, err := run.Run(ctx, nf.Bin, nf.Argv(n)...); err != nil {
		return fmt.Errorf("%s: %v: %s", nf.Kind, err, ui.SafeLine(string(out)))
	}
	return nil
}

// PushText is the push of n to notify.url: a title and a plain-text body
// of labels only (the name, the state, the project and the command that
// opens it), never the tool's reason, transcript text or the command a
// prompt asks about.
func PushText(n Notice) (title, text string) {
	title, _ = Message(Notice{ID: n.ID, Name: n.Name, State: n.State})
	if n.Project != "" {
		text = plain(n.Project, 60) + "\n"
	}
	return title, text + "cairn agent open " + plain(n.ID, 64)
}

// Push POSTs n to target (notify.url): the body is PushText's text, the
// title goes in the Title header (ntfy shows it; any webhook gets the
// text). An error never holds the URL, which may carry a token.
func Push(ctx context.Context, client *http.Client, target string, n Notice) error {
	title, text := PushText(n)
	return post(ctx, client, target, title, text, n.URL)
}

// PushPlain POSTs a notification that is not about a conversation (the
// team hub's) to target: title and text are made plain here; click, when
// set, is opened when it is tapped.
func PushPlain(ctx context.Context, client *http.Client, target, title, text, click string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return post(ctx, client, target, plain(title, 120), plainLines(text), click)
}

// plainLines is plain per line, at most 10 lines.
func plainLines(s string) string {
	ls := strings.Split(s, "\n")
	if len(ls) > 10 {
		ls = ls[:10]
	}
	for i, l := range ls {
		ls[i] = plain(l, 200)
	}
	return strings.Join(ls, "\n")
}

// SendText shows a notification that is not about a conversation (the
// team hub's) with nf: plain title and text, normal urgency.
func SendText(ctx context.Context, run execx.Runner, nf Notifier, title, text string) error {
	title = plain(title, 120)
	if !strings.HasPrefix(title, "cairn") {
		title = "cairn: " + title // osascript: never read as an option
	}
	text = plainLines(text)
	var args []string
	switch nf.Kind {
	case Osascript:
		args = append(osaScript(false), title, text)
	case TerminalNotifier:
		args = []string{"-title", tnSafe(title), "-message", tnSafe(text), "-group", "cairn-hub"}
	default:
		args = []string{"--app-name=cairn", "--urgency=normal", "--", title, markup.Replace(text)}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if out, err := run.Run(ctx, nf.Bin, args...); err != nil {
		return fmt.Errorf("%s: %v: %s", nf.Kind, err, ui.SafeLine(string(out)))
	}
	return nil
}

func post(ctx context.Context, client *http.Client, target, title, text, click string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(text))
	if err != nil {
		return errors.New("notify.url: not a URL cairn can send to")
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("Title", mime.QEncoding.Encode("utf-8", title)) // RFC 2047, as ntfy reads it
	if click != "" {
		req.Header.Set("Click", click) // ntfy opens it when the notification is tapped
	}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("notify.url: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("notify.url answered %s", resp.Status)
	}
	return nil
}

// PushAll sends ns to target at once, all within 5 s in total, so a watch
// tick never waits longer on a host that does not answer. It returns the
// errors.
func PushAll(ctx context.Context, client *http.Client, target string, ns []Notice) []error {
	return pushAll(ctx, client, target, ns, 5*time.Second)
}

func pushAll(ctx context.Context, client *http.Client, target string, ns []Notice, limit time.Duration) []error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	errs := make([]error, len(ns))
	var wg sync.WaitGroup
	for i, n := range ns {
		wg.Go(func() { errs[i] = Push(ctx, client, target, n) })
	}
	wg.Wait()
	var out []error
	for _, err := range errs {
		if err != nil {
			out = append(out, err)
		}
	}
	return out
}

// Take counts one notification sent at now outside Decide against the
// per-minute cap limit (0: none): false, and nothing counted, when limit were
// already sent in the last minute.
func (l *Ledger) Take(limit int, now time.Time) bool {
	kept := l.Sent[:0]
	for _, t := range l.Sent {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	l.Sent = kept
	if limit > 0 && len(l.Sent) >= limit {
		return false
	}
	l.Sent = append(l.Sent, now)
	return true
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
