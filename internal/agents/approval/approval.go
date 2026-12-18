// Package approval reads a tool's permission prompt off its pane and
// answers it (spec §8.1). Nothing is sent unless the pane shows exactly
// the prompt the user saw, bound to the one pending call it was shown
// for: the same fingerprint, a prompt anchored at the bottom with nothing
// option- or question-like inside its command, the approve option that
// grants this one call only, and (when the tool's hooks recorded it) the
// same command. Every refusal is ErrChanged and sends zero keys.
package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
)

// CaptureStart is the first line read: 40 lines of scrollback above the
// visible screen (capture-pane -p -J -S -40).
const CaptureStart = -40

// maxSpan bounds how far above the question the header may be.
const maxSpan = 40

// tailLines bounds how many lines at the bottom the input line is looked
// for in (agent send).
const tailLines = 6

// ErrChanged: the pane no longer shows what was approved; nothing was
// sent. The CLI exits 3.
var ErrChanged = errors.New("prompt changed — open it")

// Prompt is a permission prompt found on a pane.
type Prompt struct {
	// Block is the matched prompt, header to last option, normalized.
	Block string `json:"-"`
	// Command is the command span (the lines between header and
	// question), redacted, joined with " · ".
	Command string `json:"command"`
	// FP is the token of Block bound to the pending call (see Token).
	FP string `json:"fp"`
	// Option is the label of the option the approve keys press.
	Option string `json:"option"`
	// Screen is the token of this prompt instance on screen: the block
	// and every captured line above it, so any output printed since
	// (another prompt answered in the pane) gives another token. A
	// screen-only tool's nonce is bound to it.
	Screen string `json:"-"`
	// Refuse, when set, is why this prompt can be shown but never answered
	// (an option- or question-like line inside its command).
	Refuse string   `json:"refuse,omitempty"`
	span   []string // the command span as on screen
}

// Normalize makes a capture comparable: each line loses trailing and
// leading blanks and box borders (│ ┃), so a boxed and an unboxed prompt
// read the same and a resize that only moves borders keeps the
// fingerprint; a line of box edges or rules only becomes empty. Trailing
// empty lines are dropped.
func Normalize(capture string) string {
	lines := strings.Split(strings.ReplaceAll(capture, "\r", ""), "\n")
	for i, l := range lines {
		lines[i] = normLine(l)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// normLine is one line as Normalize reads it: trimmed, box sides
// dropped, a rule or box edge empty.
func normLine(l string) string {
	l = strings.TrimSpace(l)
	l = strings.TrimSpace(strings.TrimRight(strings.TrimLeft(l, "│┃"), "│┃"))
	if strings.Trim(l, "─━═╭╮╰╯┌┐└┘╔╗╚╝ ") == "" {
		return ""
	}
	return l
}

// Token is the fingerprint of a prompt block bound to call (the pending
// call's identity; "" for a tool without one): the same text shown for
// another call gives another token.
func Token(block, call string) string {
	h := sha256.Sum256([]byte(block + "\x00" + call))
	return hex.EncodeToString(h[:8])
}

// optionRe is a numbered option line, optionally with a cursor mark.
// A no-break space counts as a space (claude draws one after its cursor).
var optionRe = regexp.MustCompile(`^(?:[❯›>▶][\s\x{00A0}]*)?([0-9]+)[.)][\s\x{00A0}]+(.*)$`)

// questionLike is a line that reads as a prompt question; none may sit
// inside a command span.
var questionLike = regexp.MustCompile(`(?i)^(?:do you want|would you like|allow |proceed\?)`)

// lineRes are the adapter's line regexes, compiled.
type lineRes struct {
	header, question *regexp.Regexp
	footer           []*regexp.Regexp
}

func compile(ap adapter.Approval) (lineRes, error) {
	var r lineRes
	var err error
	if r.header, err = adapter.LineRegexp(ap.PromptRegex); err != nil {
		return r, err
	}
	if r.question, err = adapter.LineRegexp(ap.QuestionRegex); err != nil {
		return r, err
	}
	for _, f := range ap.FooterRegex {
		re, err := adapter.LineRegexp(f)
		if err != nil {
			return r, err
		}
		r.footer = append(r.footer, re)
	}
	return r, nil
}

func (r lineRes) isFooter(l string) bool {
	for _, f := range r.footer {
		if f.MatchString(l) {
			return true
		}
	}
	return false
}

// Find reads the permission prompt at the bottom of the capture, from the
// bottom up: blank and footer lines only, then the option block (lines
// "N. label" numbered 1, 2, … without gaps, at least two), then the
// question line (when the adapter has one), then up to the nearest header
// line. Anything else at the bottom means no prompt. The prompt's token
// is bound to call.
func Find(ap adapter.Approval, capture, call string) (Prompt, bool) {
	if ap.PromptRegex == "" {
		return Prompt{}, false
	}
	r, err := compile(ap)
	if err != nil {
		return Prompt{}, false
	}
	L := strings.Split(Normalize(capture), "\n")
	i := len(L) - 1
	for i >= 0 && (L[i] == "" || r.isFooter(L[i])) {
		i--
	}
	last := i
	for i >= 0 && optionRe.MatchString(L[i]) {
		i--
	}
	first := i + 1
	if last-first < 1 {
		return Prompt{}, false
	}
	labels := map[string]string{}
	for n, l := range L[first : last+1] {
		m := optionRe.FindStringSubmatch(l)
		if m[1] != strconv.Itoa(n+1) {
			return Prompt{}, false
		}
		labels[m[1]] = strings.TrimSpace(m[2])
	}
	for i >= 0 && L[i] == "" {
		i--
	}
	end := i + 1 // the span ends before the question (or the options)
	if ap.QuestionRegex != "" {
		if i < 0 || !r.question.MatchString(L[i]) {
			return Prompt{}, false
		}
		end = i
		i--
	}
	h := -1
	for k := i; k >= 0 && k >= end-maxSpan; k-- {
		if r.header.MatchString(L[k]) {
			h = k
			break
		}
	}
	if h < 0 {
		return Prompt{}, false
	}
	span := L[h+1 : end]
	for len(span) > 0 && span[0] == "" {
		span = span[1:]
	}
	for len(span) > 0 && span[len(span)-1] == "" {
		span = span[:len(span)-1]
	}
	block := strings.Join(L[h:last+1], "\n")
	p := Prompt{Block: block, FP: Token(block, call), span: span, Command: index.Redact(oneLine(span)),
		Screen: Token(strings.Join(L[:last+1], "\n"), "")}
	if len(ap.ApproveKeys) > 0 {
		p.Option = labels[ap.ApproveKeys[0]]
	}
	for _, l := range span {
		if optionRe.MatchString(l) || r.question.MatchString(l) || r.header.MatchString(l) || questionLike.MatchString(l) {
			p.Refuse = "the command holds a line that looks like a prompt question or option"
			break
		}
	}
	if masked(span) {
		p.Refuse = MaskedRefusal
	}
	return p, true
}

// MaskedRefusal: redaction would change what is shown, so the user would
// not see what runs (a "secret" can hold a command substitution).
const MaskedRefusal = "the command holds a masked value — open it"

// masked reports whether redaction changes the span: any line, or the
// lines joined as a wrap may have split them (newline, space, nothing).
func masked(span []string) bool {
	for _, l := range span {
		if index.Redact(l) != l || strings.Contains(l, index.Mask) {
			return true
		}
	}
	for _, sep := range []string{"\n", " ", ""} {
		if j := strings.Join(span, sep); index.Redact(j) != j {
			return true
		}
	}
	return false
}

// oneLine joins the non-empty lines of span with " · ".
func oneLine(span []string) string {
	var out []string
	for _, l := range span {
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, " · ")
}

// spells reports whether the first lines of span, each redacted, spell s
// exactly; each boundary between two screen lines stands for nothing (a
// wrap inside a word), one space (a wrap at a space) or a newline of s.
// White space inside a line is compared as is, and s must end exactly at
// the end of a line; the lines after it are the call's description.
func spells(span []string, s string) bool {
	var match func(li int, s string) bool
	match = func(li int, s string) bool {
		if li >= len(span) {
			return false
		}
		l := index.Redact(span[li])
		if !strings.HasPrefix(s, l) {
			return false
		}
		rest := s[len(l):]
		if rest == "" {
			return true
		}
		if (rest[0] == ' ' || rest[0] == '\n') && match(li+1, rest[1:]) {
			return true
		}
		return l != "" && match(li+1, rest)
	}
	return s != "" && match(0, s)
}

// Call is the pending call a prompt must be about (from the tool's hook).
type Call struct {
	Kind, Summary string
	Cut           bool
	// Cwd resolves a relative path shown on screen.
	Cwd string
}

// Matches reports whether the prompt's command span shows the call: a
// command must be spelled exactly by the span's first lines (spells); a
// path or a URL must be the span's first line exactly (a relative path is
// joined to the conversation's directory). A cut summary never matches.
func (p Prompt) Matches(c Call) bool {
	if c.Cut || strings.TrimSpace(c.Summary) == "" || strings.Contains(c.Summary, index.Mask) || len(p.span) == 0 {
		return false
	}
	switch c.Kind {
	case "command":
		return spells(p.span, c.Summary)
	case "path":
		got := p.span[0]
		if !filepath.IsAbs(got) && c.Cwd != "" {
			got = filepath.Join(c.Cwd, got)
		}
		return index.Redact(got) == c.Summary
	case "url":
		return index.Redact(p.span[0]) == c.Summary
	}
	return false
}

// Check is what the user saw and the record says.
type Check struct {
	// FP is the token the user approved (--prompt).
	FP string
	// Call binds the token to one pending call (its identity); "" for a
	// tool without hooks, whose token is a one-time nonce (Nonce).
	Call  string
	Nonce bool
	// Screen: FP is compared with the prompt's Screen token (a resolved
	// nonce), not its FP.
	Screen bool
	// Need makes the pending call's command required on screen.
	Pending Call
	Need    bool
	// Approve: the approve option's label is checked too (set by Approve).
	Approve bool
	// Moved, when set, reports that the record no longer shows the call
	// pending (the tool took the answer).
	Moved func() bool
}

// Verify checks one capture against c (c.FP being the screen token, a
// nonce already resolved).
func Verify(ap adapter.Approval, capture string, c Check) (Prompt, error) {
	p, ok := Find(ap, capture, c.Call)
	switch {
	case !ok:
		return Prompt{}, fmt.Errorf("%w (no permission prompt on screen)", ErrChanged)
	case p.Refuse != "":
		return p, fmt.Errorf("%w (%s)", ErrChanged, p.Refuse)
	case c.FP == "" || (!c.Screen && p.FP != c.FP) || (c.Screen && p.Screen != c.FP):
		return p, fmt.Errorf("%w (the prompt on screen is not the one approved)", ErrChanged)
	case c.Need && strings.Contains(c.Pending.Summary, index.Mask):
		return p, fmt.Errorf("%w (%s)", ErrChanged, MaskedRefusal)
	case c.Approve && !onceOption(ap, p.Option):
		return p, fmt.Errorf("%w (the option the approve keys press is not a one-time yes)", ErrChanged)
	case c.Need && c.Pending.Cut:
		return p, fmt.Errorf("%w (the command is longer than the 200 characters cairn keeps)", ErrChanged)
	case c.Need && !p.Matches(c.Pending):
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
	// Paste pastes text (bracketed when the program asked for it, so a
	// newline inside does not submit), waits a short settle and then
	// presses Enter; the caller holds the guard lock throughout.
	Paste(ctx context.Context, text string) error
}

// ErrApproveOff: the adapter does not turn approve on.
var ErrApproveOff = errors.New("approve is off for this tool")

// Approve presses the approve keys under g (see Guard.answer); load gives
// the check, read under the conversation's lock.
func Approve(ctx context.Context, g Guard, ap adapter.Approval, pane Pane, load func() (Check, error)) (Prompt, error) {
	if !ap.Approve {
		return Prompt{}, ErrApproveOff
	}
	return g.answer(ctx, ap, pane, func() (Check, error) {
		c, err := load()
		c.Approve = true
		return c, err
	}, ap.ApproveKeys)
}

// Deny presses the deny keys (Escape) under the same checks as Approve,
// bar the approve option.
func Deny(ctx context.Context, g Guard, ap adapter.Approval, pane Pane, load func() (Check, error)) (Prompt, error) {
	return g.answer(ctx, ap, pane, load, ap.DenyKeys)
}

// menuLine is a selected option of any numbered menu: text typed into a
// menu could choose an option, so a reply is never typed while one shows.
var menuLine = regexp.MustCompile(`(?m)^[❯›>▶][\s\x{00A0}]*[0-9]+[.)][\s\x{00A0}]`)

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
	if _, ok := Find(ap, capture, ""); ok {
		return fmt.Errorf("%w (a permission prompt is on screen)", ErrChanged)
	}
	t := tail(Normalize(capture), tailLines+2)
	if menuLine.MatchString(t) {
		return fmt.Errorf("%w (a menu is on screen)", ErrChanged)
	}
	if !re.MatchString(t) {
		return fmt.Errorf("%w (the tool is not waiting for input)", ErrChanged)
	}
	if ap.InputRule && !betweenRules(re, capture) {
		return fmt.Errorf("%w (the tool is not waiting for input: no prompt box)", ErrChanged)
	}
	return nil
}

// betweenRules reports whether the last line of capture that re matches
// (as Normalize reads it) has a rule (─) as the nearest non-empty line
// above and below it: the tool's prompt box. A picker's cursor row has
// other rows around it instead.
func betweenRules(re *regexp.Regexp, capture string) bool {
	raw := strings.Split(strings.ReplaceAll(capture, "\r", ""), "\n")
	isRule := func(l string) bool {
		// The rule may carry a label (claude writes the session name into
		// the top rule: "──── name ─"), so a rule is a line that starts
		// with a run of rule characters.
		l = strings.TrimLeft(strings.TrimSpace(l), "╭╰┌└╔╚│┃ ")
		return strings.HasPrefix(l, "───") || strings.HasPrefix(l, "━━━") || strings.HasPrefix(l, "═══")
	}
	near := func(i, step int) bool {
		for i += step; i >= 0 && i < len(raw); i += step {
			if strings.TrimSpace(raw[i]) != "" {
				return isRule(raw[i])
			}
		}
		return false
	}
	for i := len(raw) - 1; i >= 0; i-- {
		if l := normLine(raw[i]); l != "" && re.MatchString(l) {
			return near(i, -1) && near(i, 1)
		}
	}
	return false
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

// Send types text and Enter when the pane passes InputReady, under g's
// lock.
func Send(ctx context.Context, g Guard, ap adapter.Approval, pane Pane, text string) error {
	if err := CheckLine(text); err != nil {
		return err
	}
	release, err := g.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	s, err := pane.Capture(ctx)
	if err != nil {
		return err
	}
	if err := InputReady(ap, s); err != nil {
		return err
	}
	return pane.Line(ctx, text)
}

// MaxText bounds one multi-line text (agent send --stdin), in bytes.
const MaxText = 32 << 10

// CheckText refuses a text that is empty or blank, over MaxText, not
// UTF-8, or holds a control character other than newline and tab (an
// escape could drive the terminal, a carriage return submit early).
func CheckText(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("nothing to send")
	}
	if len(text) > MaxText {
		return fmt.Errorf("the text is longer than %d bytes", MaxText)
	}
	if !utf8.ValidString(text) {
		return errors.New("the text is not UTF-8")
	}
	for _, r := range text {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return errors.New("the text holds a control character (only newlines and tabs may be sent)")
		}
	}
	return nil
}

// SendText pastes text and Enter when the pane passes InputReady, under
// g's lock: the same checks as Send, for a multi-line text.
func SendText(ctx context.Context, g Guard, ap adapter.Approval, pane Pane, text string) error {
	if err := CheckText(text); err != nil {
		return err
	}
	release, err := g.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	s, err := pane.Capture(ctx)
	if err != nil {
		return err
	}
	if err := InputReady(ap, s); err != nil {
		return err
	}
	return pane.Paste(ctx, text)
}
