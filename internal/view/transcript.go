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

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/ui"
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

// Transcript tail read window: the end of the file is read in windows
// that start at tailWindow bytes and double up to maxTailWindow (the text
// the parser keeps of one read, index.MaxText), so the cost is that of the
// tail, not of the file.
const (
	tailWindow    = 256 << 10
	maxTailWindow = index.MaxText
)

// TranscriptTail is cairn agents show: the last n (1..MaxTailLines) text
// lines of c's transcript, read with a's history parser from the end of
// the file. Messages are taken newest first, and only those that give the
// lines shown are redacted: each (a long one in pieces of at least
// tailChunk cut at line starts and never inside a key block, newest
// first) is made safe text and
// redacted whole (a secret spanning lines is masked before the split),
// then split on
// newlines, each line redacted again (with a's secret fields) and made one
// safe line; empty lines are left out. The text of the lines is at most
// MaxTailBytes (a single longer line is cut at a rune).
//
// Truncated is set when older lines exist that are not shown although
// fewer than n are: the 64 KiB bound was reached, or the read window
// (maxTailWindow) ended before the start of the file. Without a
// transcript, Lines is empty and Note says so.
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
	p, err := index.ParserFor(index.Parsers(), a.History.Parser)
	if err != nil {
		return out, err
	}
	f, err := openTranscript(path)
	if errors.Is(err, errNoTranscript) {
		return noTranscript()
	}
	if err != nil {
		return out, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return out, err
	}
	if tp, ok := p.(index.TailParser); ok {
		return tailMerged(out, tp, path, n, a.History.SecretFields)
	}
	size := fi.Size()
	for w := int64(tailWindow); ; w *= 2 {
		w = min(w, size, maxTailWindow)
		ms, err := parseWindow(f, p, size-w, w)
		if err != nil {
			return out, fmt.Errorf("%s: %s", ui.SafeLine(path), ui.SafeLine(err.Error()))
		}
		lines, full, cut := tailLines(ms, n, a.History.SecretFields)
		switch {
		case full:
			out.Lines, out.Truncated = lines, cut
			return out, nil
		case w == size:
			out.Lines = lines
			return out, nil
		case w == maxTailWindow:
			out.Lines, out.Truncated = lines, true
			return out, nil
		}
	}
}

// tailMerged is the tail of a transcript read with other files (agy): the
// same doubling windows, over every file at once.
func tailMerged(out TailJSON, tp index.TailParser, path string, n int, fields []string) (TailJSON, error) {
	for w := int64(tailWindow); ; w *= 2 {
		w = min(w, maxTailWindow)
		tr, whole, err := tp.ParseTail(path, w)
		if err != nil {
			return out, fmt.Errorf("%s: %s", ui.SafeLine(path), ui.SafeLine(err.Error()))
		}
		lines, full, cut := tailLines(tr.Messages, n, fields)
		switch {
		case full:
			out.Lines, out.Truncated = lines, cut
			return out, nil
		case whole:
			out.Lines = lines
			return out, nil
		case w == maxTailWindow:
			out.Lines, out.Truncated = lines, true
			return out, nil
		}
	}
}

// openTranscript opens the transcript at path like the search index does:
// a regular file, never through a symlink, never blocking on a FIFO.
func openTranscript(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoTranscript
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ui.SafeLine(path), err)
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("%s: not a regular file", ui.SafeLine(path))
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// parseWindow parses the w bytes of f at off; a window that starts inside
// the file drops its first, partial line. A window without a transcript
// line has no messages.
func parseWindow(f *os.File, p index.Parser, off, w int64) ([]index.Message, error) {
	buf := make([]byte, w)
	if _, err := f.ReadAt(buf, off); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if off > 0 {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return nil, nil
		}
		buf = buf[i+1:]
	}
	tr, err := p.Parse(bytes.NewReader(buf))
	if errors.Is(err, index.ErrNoTranscript) {
		return nil, nil
	}
	return tr.Messages, err
}

// tailChunk is how much of a message is redacted at once, newest part
// first: a long message is cut into pieces of at least this size at line
// boundaries, so --tail 1 of a huge message costs one piece.
const tailChunk = 32 << 10

// tailLines are the last n lines of ms, newest first until n lines or
// MaxTailBytes of text are taken (full; cut when the byte bound left a line
// out or cut one), returned oldest first. Only the messages (of a long
// message, the pieces) they come from are redacted.
func tailLines(ms []index.Message, n int, fields []string) (lines []TailLine, full, cut bool) {
	var rev []TailLine // newest first
	total := 0
	for i := len(ms) - 1; i >= 0; i-- {
		m := ms[i]
		role := ui.SafeLine(m.Role)
		for end := len(m.Text); end > 0; {
			start, masked := lastPiece(m.Text, end)
			raw := m.Text[start:end]
			if masked {
				raw = maskBlockHead(raw)
			}
			// The piece is made safe text and redacted whole (a secret
			// spanning lines inside it is masked before the split), then
			// each line again on its own.
			piece := index.RedactFields(ui.SafeText(raw), fields)
			ls := strings.Split(piece, "\n")
			for j := len(ls) - 1; j >= 0; j-- {
				l := ui.SafeLine(index.RedactFields(ls[j], fields))
				if l == "" {
					continue
				}
				if total+len(l) > MaxTailBytes {
					if len(rev) == 0 {
						// One line over the bound: its start is kept.
						l = string(bytes.ToValidUTF8([]byte(l[:MaxTailBytes]), nil))
						rev = append(rev, TailLine{Role: role, At: m.At, Text: l})
					}
					return reverse(rev), true, true
				}
				total += len(l)
				rev = append(rev, TailLine{Role: role, At: m.At, Text: l})
				if len(rev) == n {
					return reverse(rev), true, false
				}
			}
			end = max(start-1, 0) // before the newline that ends the previous piece
		}
	}
	return reverse(rev), false, false
}

// Key block markers, and the largest block a piece is extended to hold.
const (
	pemBegin    = "-----BEGIN "
	pemEnd      = "-----END "
	maxKeyBlock = 1 << 20
)

// lastPiece is the start of the last piece of text[:end]: at least
// tailChunk bytes back, at the start of a line (0 for the whole text).
// A piece never starts inside a key block (-----BEGIN … -----END): it is
// extended to the line of the block's start when that keeps it within
// maxKeyBlock, so the block is redacted whole; otherwise masked says that
// the piece's part of the block (to its END line, or all of the piece) is
// to be masked.
func lastPiece(text string, end int) (start int, masked bool) {
	if end <= tailChunk {
		return 0, false
	}
	start = end - tailChunk
	if i := strings.LastIndexByte(text[:start], '\n'); i >= 0 {
		start = i + 1
	} else {
		start = 0
	}
	if b := strings.LastIndex(text[:start], pemBegin); b >= 0 && !strings.Contains(text[b:start], pemEnd) {
		ls := strings.LastIndexByte(text[:b], '\n') + 1
		if end-ls <= maxKeyBlock {
			return ls, false
		}
		return start, true
	}
	return start, false
}

// maskBlockHead replaces the part of a key block that piece starts with
// (to the end of its END line, or all of the piece) by one masked line.
func maskBlockHead(piece string) string {
	i := strings.Index(piece, pemEnd)
	if i < 0 {
		return index.Mask
	}
	j := strings.IndexByte(piece[i:], '\n')
	if j < 0 {
		return index.Mask
	}
	return index.Mask + "\n" + piece[i+j+1:]
}

func reverse(ls []TailLine) []TailLine {
	out := make([]TailLine, len(ls))
	for i, l := range ls {
		out[len(ls)-1-i] = l
	}
	return out
}
