// Package approval reads a tool's permission prompt off its pane and
// answers it (spec §8.1). Nothing is sent unless the pane shows, twice in a
// row, exactly the prompt the user saw: the same fingerprint, the approve
// option that grants this one call only, and (when the tool's hooks
// recorded it) the same command. Every refusal is ErrChanged and sends
// zero keys.
package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/index"
)

// CaptureStart is the first line read: 40 lines of scrollback above the
// visible screen (capture-pane -p -J -S -40).
const CaptureStart = -40

// tailLines bounds how far above the last non-empty line a prompt may end
// (and the input line may sit): a prompt scrolled further up is history,
// not a question waiting now.
const tailLines = 6

// ErrChanged: the pane no longer shows what was approved; nothing was
// sent. The CLI exits 3.
var ErrChanged = errors.New("prompt changed — open it")

// Prompt is a permission prompt found on a pane.
type Prompt struct {
	// Block is the matched prompt, normalized (see Normalize).
	Block string `json:"-"`
	// Command is the command or path the prompt asks about ("" when no
	// command_regex matched), redacted, its lines joined with " · ".
	Command string `json:"command"`
	// FP is the fingerprint of Block, passed back as --prompt.
	FP string `json:"fp"`
	// Option is the label of the option the approve keys press.
	Option string `json:"option"`
	raw    string // Command as on screen, for SummaryMatches
}

// Normalize makes a capture comparable: each line loses trailing and
// leading blanks and box borders (│ ┃), so a boxed and an unboxed prompt
// read the same and a resize that only moves borders keeps the
// fingerprint. Trailing empty lines are dropped.
func Normalize(capture string) string {
	lines := strings.Split(strings.ReplaceAll(capture, "\r", ""), "\n")
	for i, l := range lines {
		l = strings.TrimSpace(l)
		l = strings.TrimSpace(strings.TrimRight(strings.TrimLeft(l, "│┃"), "│┃"))
		lines[i] = l
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// Fingerprint is the hash of a normalized prompt block.
func Fingerprint(block string) string {
	h := sha256.Sum256([]byte(block))
	return hex.EncodeToString(h[:8])
}

// nonEmptyAfter counts the non-empty lines of s after byte offset end.
func nonEmptyAfter(s string, end int) int {
	n := 0
	for _, l := range strings.Split(s[end:], "\n")[1:] {
		if l != "" {
			n++
		}
	}
	return n
}

// Find returns the last permission prompt of the capture, if it ends in
// the capture's last lines.
func Find(ap adapter.Approval, capture string) (Prompt, bool) {
	if ap.PromptRegex == "" {
		return Prompt{}, false
	}
	re, err := regexp.Compile(ap.PromptRegex)
	if err != nil {
		return Prompt{}, false
	}
	s := Normalize(capture)
	locs := re.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return Prompt{}, false
	}
	loc := locs[len(locs)-1]
	end := loc[1]
	if end > loc[0] && s[end-1] == '\n' {
		end--
	}
	if nonEmptyAfter(s, end) > tailLines {
		return Prompt{}, false
	}
	block := strings.TrimRight(s[loc[0]:end], "\n")
	p := Prompt{Block: block, FP: Fingerprint(block)}
	for _, cr := range ap.CommandRegex {
		r, err := regexp.Compile(cr)
		if err != nil {
			continue
		}
		if m := r.FindStringSubmatch(block); m != nil {
			p.raw = strings.TrimSpace(m[r.SubexpIndex("cmd")])
			p.Command = index.Redact(oneLine(p.raw))
			break
		}
	}
	if len(ap.ApproveKeys) > 0 {
		p.Option, _ = OptionLabel(block, ap.ApproveKeys[0])
	}
	return p, true
}

// oneLine joins the non-empty lines of s with " · " (a wrapped command and
// its description, shown on one line).
func oneLine(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, " · ")
}

// OptionLabel is the label of numbered option digit in a prompt block
// (the line "N. label", with or without a cursor mark before it).
func OptionLabel(block, digit string) (string, bool) {
	re := regexp.MustCompile(`(?m)^(?:[❯›>▶]\s*)?` + regexp.QuoteMeta(digit) + `\.\s+(.*)$`)
	m := re.FindStringSubmatch(block)
	if m == nil {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}

// squash drops all white space: a command wrapped over lines on screen
// compares equal to the one the hook recorded.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// SummaryMatches reports whether the command read off the screen is the
// one the hook recorded (summary, redacted, at most 200 runes, ending in
// "…" when cut). The screen text may hold more lines after the command (a
// description): the summary must equal its first k lines for some k,
// white space ignored, so a longer command on screen never matches a
// shorter recorded one. A screen showing only a file name matches a
// recorded path ending in it.
func SummaryMatches(screen, summary string) bool {
	summary = strings.TrimSpace(summary)
	if summary == "" || strings.TrimSpace(screen) == "" {
		return false
	}
	cut := strings.HasSuffix(summary, "…")
	want := squash(strings.TrimSuffix(summary, "…"))
	if want == "" {
		return false
	}
	var acc strings.Builder
	for _, l := range strings.Split(screen, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if acc.Len() > 0 {
			acc.WriteString(" ")
		}
		acc.WriteString(l)
		got := squash(index.Redact(acc.String()))
		if got == want || (cut && strings.HasPrefix(got, want)) {
			return true
		}
		if len(got) > len(want)+len("…") && !cut {
			break
		}
	}
	one := strings.TrimSpace(screen)
	if !strings.ContainsAny(one, " \t\n") && strings.HasSuffix(summary, "/"+one) {
		return true
	}
	return false
}

// Check is what the user saw and the record says.
type Check struct {
	// FP is the fingerprint the user approved (--prompt).
	FP string
	// Summary is the command the tool's hook recorded; NeedSummary makes
	// it required (a tool whose hooks report tool calls).
	Summary     string
	NeedSummary bool
}

// Verify checks one capture against c, for approve and deny.
func Verify(ap adapter.Approval, capture string, c Check) (Prompt, error) {
	p, ok := Find(ap, capture)
	switch {
	case !ok:
		return Prompt{}, fmt.Errorf("%w (no permission prompt on screen)", ErrChanged)
	case c.FP == "" || p.FP != c.FP:
		return p, fmt.Errorf("%w (the prompt on screen is not the one approved)", ErrChanged)
	case !onceOption(ap, p.Option):
		return p, fmt.Errorf("%w (the option the approve keys press is not a one-time yes)", ErrChanged)
	case c.NeedSummary && !SummaryMatches(p.raw, c.Summary):
		return p, fmt.Errorf("%w (the command on screen is not the one the tool asked about)", ErrChanged)
	}
	return p, nil
}

// onceOption reports whether label, the on-screen option the approve keys
// press, grants this one call only.
func onceOption(ap adapter.Approval, label string) bool {
	re, err := regexp.Compile(ap.ApproveOption)
	return err == nil && ap.ApproveOption != "" && label != "" && !adapter.AlwaysAllowLabel(label) && re.MatchString(label)
}

// Pane is the live pane of a conversation.
type Pane interface {
	// Capture returns the pane's text from CaptureStart, wrapped lines
	// joined.
	Capture(ctx context.Context) (string, error)
	// Keys sends tmux key names, all in one tmux command.
	Keys(ctx context.Context, keys ...string) error
	// Line types text literally and then Enter, in one tmux command.
	Line(ctx context.Context, text string) error
}

// stable captures twice and verifies both with check; the second capture
// must give the same fingerprint, so a screen mid-redraw sends nothing.
func stable(ctx context.Context, pane Pane, check func(string) (Prompt, error)) (Prompt, error) {
	var first Prompt
	for i := 0; i < 2; i++ {
		s, err := pane.Capture(ctx)
		if err != nil {
			return Prompt{}, err
		}
		p, err := check(s)
		if err != nil {
			return p, err
		}
		if i == 1 && p.FP != first.FP {
			return p, fmt.Errorf("%w (the screen is changing)", ErrChanged)
		}
		first = p
	}
	return first, nil
}

// Approve presses the approve keys when the pane passes Verify twice,
// under g (one answer per conversation at a time; see Guard).
func Approve(ctx context.Context, g Guard, ap adapter.Approval, pane Pane, c Check) (Prompt, error) {
	return g.answer(ctx, ap, pane, c, ap.ApproveKeys)
}

// Deny presses the deny keys (Escape) under the same checks as Approve.
func Deny(ctx context.Context, g Guard, ap adapter.Approval, pane Pane, c Check) (Prompt, error) {
	return g.answer(ctx, ap, pane, c, ap.DenyKeys)
}

// menuLine is a selected option of any numbered menu: text typed into a
// menu could choose an option, so a reply is never typed while one shows.
var menuLine = regexp.MustCompile(`(?m)^[❯›>▶]\s*[0-9]+[.)]\s`)

// tail is the last n non-empty lines of a normalized capture.
func tail(s string, n int) string {
	lines := strings.Split(s, "\n")
	var out []string
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if lines[i] != "" {
			out = append([]string{lines[i]}, out...)
		}
	}
	return strings.Join(out, "\n")
}

// InputReady checks one capture for agent send: the input prompt shows in
// the last lines, and no permission prompt or numbered menu does.
func InputReady(ap adapter.Approval, capture string) error {
	if ap.InputPrompt == "" {
		return fmt.Errorf("%w (the tool declares no input prompt)", ErrChanged)
	}
	re, err := regexp.Compile(ap.InputPrompt)
	if err != nil {
		return err
	}
	if _, ok := Find(ap, capture); ok {
		return fmt.Errorf("%w (a permission prompt is on screen)", ErrChanged)
	}
	t := tail(Normalize(capture), tailLines+2)
	if menuLine.MatchString(t) {
		return fmt.Errorf("%w (a menu is on screen)", ErrChanged)
	}
	if !re.MatchString(t) {
		return fmt.Errorf("%w (the tool is not waiting for input)", ErrChanged)
	}
	return nil
}

// MaxLine bounds one reply, in bytes.
const MaxLine = 4096

// CheckLine refuses a reply that is not one printable line.
func CheckLine(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("nothing to send")
	}
	if len(text) > MaxLine {
		return fmt.Errorf("the reply is longer than %d bytes", MaxLine)
	}
	for _, r := range text {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return errors.New("the reply must be one line of printable text")
		}
	}
	return nil
}

// Send types text and Enter when the pane passes InputReady twice, under
// g's lock.
func Send(ctx context.Context, g Guard, ap adapter.Approval, pane Pane, text string) error {
	if err := CheckLine(text); err != nil {
		return err
	}
	release, err := g.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	if _, err := stable(ctx, pane, func(s string) (Prompt, error) {
		return Prompt{FP: Fingerprint(tail(Normalize(s), tailLines+2))}, InputReady(ap, s)
	}); err != nil {
		return err
	}
	return pane.Line(ctx, text)
}
