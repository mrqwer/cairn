package view

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/ui"
)

// Transcript tail bounds (spec §9): at most MaxTailLines lines and
// MaxTailBytes bytes of text.
const (
	MaxTailLines     = 200
	DefaultTailLines = 20
	MaxTailBytes     = 64 << 10
)

// TailJSON is cairn agents show --json: the last lines of a conversation's
// transcript, each redacted and made one safe line.
type TailJSON struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Tool      string     `json:"tool"`
	Project   string     `json:"project"`
	Task      string     `json:"task"`
	State     string     `json:"state"`
	Lines     []TailLine `json:"lines"`
	Truncated bool       `json:"truncated"`
	Note      string     `json:"note"`
}

// TailLine is one text line of a transcript message.
type TailLine struct {
	Role string    `json:"role"`
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// ConvTitle is the name of c, else its id.
func ConvTitle(c conv.Conversation) string {
	if c.Name != "" {
		return c.Name
	}
	return c.ID
}

// errNoTranscript: the conversation names no transcript, or the one it
// names does not exist.
var errNoTranscript = errors.New("no transcript")

// LocateTranscript is the transcript file of c: its transcript_ref, else
// the adapter a's history.locator with the native id (exactly one match).
func LocateTranscript(e Env, a adapter.Adapter, c conv.Conversation) (string, error) {
	if c.TranscriptRef != "" {
		return c.TranscriptRef, nil
	}
	if a.History.Locator == "" || c.NativeID == "" {
		return "", fmt.Errorf("no transcript known for %s", ConvTitle(c))
	}
	loc := a.History.Locator
	if strings.HasPrefix(loc, "~/") {
		loc = filepath.Join(e.Dirs.Home, loc[2:])
	}
	ms, err := filepath.Glob(e.Root.Path(strings.ReplaceAll(loc, "{native_id}", c.NativeID)))
	if err != nil {
		return "", err
	}
	if len(ms) != 1 {
		return "", fmt.Errorf("no single transcript for %s (%d matches of %s)", ConvTitle(c), len(ms), loc)
	}
	return ms[0], nil
}

// TranscriptTail is cairn agents show: the last n (1..MaxTailLines) text
// lines of c's transcript, read with a's history parser. Each message is
// split on newlines; every line is redacted (with a's secret fields) and
// made one safe line, and empty lines are left out. The text of the lines
// kept is at most MaxTailBytes, oldest lines dropped first (Truncated).
// Without a transcript, Lines is empty and Note says so.
func TranscriptTail(e Env, a adapter.Adapter, c conv.Conversation, n int) (TailJSON, error) {
	if n < 1 || n > MaxTailLines {
		return TailJSON{}, fmt.Errorf("--tail must be 1..%d", MaxTailLines)
	}
	state := StateOf(c)
	if c.ArchivedAt != nil {
		state = conv.StateArchived
	}
	out := TailJSON{ID: ui.SafeLine(c.ID), Name: ui.SafeLine(c.Name), Tool: ui.SafeLine(c.Tool),
		Project: ui.SafeLine(c.Project), Task: ui.SafeLine(c.Task), State: ui.SafeLine(state), Lines: []TailLine{}}
	noTranscript := func() (TailJSON, error) {
		out.Note = "no transcript known for " + ui.SafeLine(ConvTitle(c))
		return out, nil
	}
	path, err := LocateTranscript(e, a, c)
	if err != nil {
		return noTranscript()
	}
	tr, err := readTranscript(a, path)
	if errors.Is(err, errNoTranscript) {
		return noTranscript()
	}
	if err != nil {
		return out, err
	}
	fields := a.History.SecretFields
	ring := make([]TailLine, 0, n)
	for _, m := range tr.Messages {
		// The whole message is redacted first so that a secret spanning
		// lines (a private key block) is masked before the split; each
		// line is then redacted on its own as well.
		text := index.RedactFields(ui.SafeText(m.Text), fields)
		for _, l := range strings.Split(text, "\n") {
			l = ui.SafeLine(index.RedactFields(l, fields))
			if l == "" {
				continue
			}
			if len(ring) == n {
				copy(ring, ring[1:])
				ring = ring[:n-1]
			}
			ring = append(ring, TailLine{Role: ui.SafeLine(m.Role), At: m.At, Text: l})
		}
	}
	total := 0
	for _, l := range ring {
		total += len(l.Text)
	}
	for total > MaxTailBytes && len(ring) > 1 {
		total -= len(ring[0].Text)
		ring = ring[1:]
		out.Truncated = true
	}
	if total > MaxTailBytes {
		// One line over the bound: its start is kept, cut at a rune.
		ring[0].Text = string(bytes.ToValidUTF8([]byte(ring[0].Text[:MaxTailBytes]), nil))
		out.Truncated = true
	}
	out.Lines = append(out.Lines, ring...)
	out.Truncated = out.Truncated || tr.Truncated
	return out, nil
}

// readTranscript parses the transcript at path like the search index
// does: a regular file (no symlink), at most index.DefaultMaxFileSize.
func readTranscript(a adapter.Adapter, path string) (index.Transcript, error) {
	p, err := index.ParserFor(index.Parsers(), a.History.Parser)
	if err != nil {
		return index.Transcript{}, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return index.Transcript{}, errNoTranscript
	}
	if err != nil {
		return index.Transcript{}, fmt.Errorf("%s: %w", ui.SafeLine(path), err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return index.Transcript{}, err
	}
	if !fi.Mode().IsRegular() {
		return index.Transcript{}, fmt.Errorf("%s: not a regular file", ui.SafeLine(path))
	}
	tr, err := p.Parse(io.LimitReader(f, index.DefaultMaxFileSize))
	if errors.Is(err, index.ErrNoTranscript) {
		return tr, nil
	}
	if err != nil {
		return tr, fmt.Errorf("%s: %s", ui.SafeLine(path), ui.SafeLine(err.Error()))
	}
	return tr, nil
}
