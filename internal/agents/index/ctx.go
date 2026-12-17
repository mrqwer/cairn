package index

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/fsx"
)

// Context health (spec v3 §8.4): what a transcript says about the use of
// its conversation's context window. Transcripts are read incrementally:
// each read takes only what was appended since the last one (kept in a
// cache file), and only the lines that can matter are decoded.

// Ctx is the context health of one transcript.
type Ctx struct {
	// Model is the model of the last turn as the transcript names it.
	Model string `json:"model,omitempty"`
	// Tokens is the input of the last turn (claude: input + cache read
	// + cache write; codex: last_token_usage.input_tokens); 0 when
	// unknown, also right after a compaction until the next turn.
	Tokens int64 `json:"tokens,omitempty"`
	// Window is the context window the transcript itself reports (codex
	// model_context_window); 0 when it reports none.
	Window int64 `json:"window,omitempty"`
	// Compactions counts the compactions; LastCompact is the last one's
	// time.
	Compactions int       `json:"compactions,omitempty"`
	LastCompact time.Time `json:"last_compact,omitzero"`
	// SummaryAt is 1 + the byte offset of the line holding the last
	// compaction summary (0: none); CtxSummary reads it.
	SummaryAt int64 `json:"summary_at,omitempty"`
}

// Pct is tokens as a whole percentage of window, at most 100 (an input
// over the window means the window is larger than known); -1 when either
// is unknown.
func Pct(tokens, window int64) int {
	if tokens <= 0 || window <= 0 {
		return -1
	}
	return int(min(tokens, window) * 100 / window)
}

// CtxFile is one transcript to read: the key its result is returned by
// (a conversation id), its path and the adapter's history parser. MTime,
// when known, is the file's modification time: a transcript cached at
// that time is not opened.
type CtxFile struct {
	Key, Path, Parser string
	MTime             time.Time
}

// Parsers context health reads (other formats give nothing).
const (
	parserClaude = "claude-jsonl@1"
	parserCodex  = "codex-jsonl@1"
)

// ctxEntry is what the cache keeps of one transcript: how far it was read
// and the result so far. Boundary: claude wrote a compact_boundary whose
// summary line has not come yet (it does not count again).
type ctxEntry struct {
	Ctx
	Parser   string    `json:"parser"`
	Offset   int64     `json:"offset"`
	MTime    time.Time `json:"mtime"`
	Boundary bool      `json:"boundary,omitempty"`
}

// CtxCache reads context health and keeps it in File (a JSON object by
// transcript path). The cache is a hint: unreadable, it is rebuilt.
type CtxCache struct {
	File string
	Root fsx.Root
}

// Read is the context health of each transcript of fs that can be read,
// by key. A transcript is read from where the last read stopped; one
// that shrank is read again from the start, one that no longer reads is
// dropped from the cache. Transcripts not in fs keep their entries (a
// caller may ask for a few).
func (cc CtxCache) Read(fs []CtxFile) map[string]Ctx {
	cache := map[string]ctxEntry{}
	if b, err := os.ReadFile(cc.Root.Path(cc.File)); err == nil {
		_ = json.Unmarshal(b, &cache)
	}
	out := map[string]Ctx{}
	done := map[string]bool{}
	dirty := false
	for _, f := range fs {
		if f.Path == "" || f.Parser != parserClaude && f.Parser != parserCodex {
			continue
		}
		if !done[f.Path] {
			done[f.Path] = true
			e, had := cache[f.Path]
			if e.Parser != f.Parser {
				e = ctxEntry{Parser: f.Parser}
			}
			before := e
			if f.MTime.IsZero() || !f.MTime.Equal(e.MTime) {
				if err := e.read(f.Path); err != nil {
					delete(cache, f.Path)
					dirty = dirty || had
					continue
				}
			}
			dirty = dirty || e != before || !had
			cache[f.Path] = e
		}
		if e, ok := cache[f.Path]; ok {
			out[f.Key] = e.Ctx
		}
	}
	if dirty {
		if b, err := json.Marshal(cache); err == nil {
			_ = cc.Root.MkdirAll(filepath.Dir(cc.File), 0o700)
			_ = cc.Root.WriteAtomic(cc.File, b, 0o600)
		}
	}
	return out
}

// ctxMaxLine bounds the part of one line that is kept: lines are
// matched on it, and a longer line (a pasted file, a codex compaction
// with its history) is decoded only when it fits.
const ctxMaxLine = MaxLine

// read parses the complete lines appended to p since e.Offset (all of it
// when p shrank). The last usage and model lines are decoded once, at the
// end.
func (e *ctxEntry) read(p string) error {
	f, err := openRegular(p)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() < e.Offset {
		*e = ctxEntry{Parser: e.Parser}
	}
	if fi.Size() == e.Offset {
		return nil
	}
	if _, err := f.Seek(e.Offset, io.SeekStart); err != nil {
		return err
	}
	var usage, model []byte
	r := bufio.NewReaderSize(f, 256<<10)
	for {
		start := e.Offset
		b, n, err := readLine(r)
		if err != nil {
			break // an incomplete last line is read again next time
		}
		e.Offset += n
		switch e.Parser {
		case parserClaude:
			if line := e.claudeLine(b, start); line != nil {
				usage = line
			}
		case parserCodex:
			u, m := e.codexLine(b, start)
			if u != nil {
				usage = u
			}
			if m != nil {
				model = m
			}
		}
	}
	e.MTime = fi.ModTime().UTC()
	if usage != nil {
		e.decodeUsage(usage)
	}
	if model != nil {
		var l struct {
			Payload struct {
				Model string `json:"model"`
			} `json:"payload"`
		}
		if json.Unmarshal(model, &l) == nil && l.Payload.Model != "" {
			e.Model = l.Payload.Model
		}
	}
	return nil
}

// readLine is the next complete line of r (its first ctxMaxLine bytes)
// and its full length; io.EOF (or another error) when no complete line
// is left.
func readLine(r *bufio.Reader) ([]byte, int64, error) {
	b, err := r.ReadSlice('\n')
	n := int64(len(b))
	if errors.Is(err, bufio.ErrBufferFull) {
		long := append([]byte(nil), b...)
		for errors.Is(err, bufio.ErrBufferFull) {
			b, err = r.ReadSlice('\n')
			n += int64(len(b))
			if len(long) < ctxMaxLine {
				long = append(long, b[:min(len(b), ctxMaxLine-len(long))]...)
			}
		}
		b = long
	}
	if err != nil {
		return nil, 0, err
	}
	return b, n, nil
}

// compacted notes a compaction at the time of line b.
func (e *ctxEntry) compacted(b []byte) {
	e.Compactions++
	var l struct {
		Timestamp time.Time `json:"timestamp"`
	}
	if json.Unmarshal(b, &l) == nil && !l.Timestamp.IsZero() {
		e.LastCompact = l.Timestamp.UTC()
	} else if t, ok := lineTime(b); ok {
		e.LastCompact = t
	}
	e.Tokens = 0 // the context was replaced: unknown until the next turn
}

// lineTime is the "timestamp" of a line too long to decode.
func lineTime(b []byte) (time.Time, bool) {
	_, rest, ok := bytes.Cut(b, []byte(`"timestamp":"`))
	if !ok {
		return time.Time{}, false
	}
	v, _, _ := bytes.Cut(rest, []byte(`"`))
	t, err := time.Parse(time.RFC3339Nano, string(v))
	return t.UTC(), err == nil
}

// claudeLine reads one line of a claude transcript (start is its offset):
// a compact_boundary or a compaction summary counts a compaction (the
// summary after a boundary does not count again; an older transcript has
// the summary alone), and an assistant line with usage is returned to be
// decoded if it stays the last. Subagent (sidechain) lines are skipped:
// their context is not the conversation's.
func (e *ctxEntry) claudeLine(b []byte, start int64) []byte {
	if bytes.Contains(b, []byte(`"isSidechain":true`)) {
		return nil
	}
	switch {
	case bytes.Contains(b, []byte(`"subtype":"compact_boundary"`)):
		e.compacted(b)
		e.Boundary = true
	case bytes.Contains(b, []byte(`"type":"user"`)) && (bytes.Contains(b, []byte(`"isCompactSummary":true`)) ||
		bytes.Contains(b, []byte(`"content":"This session is being continued from a previous conversation`))):
		if !e.Boundary {
			e.compacted(b)
		}
		e.Boundary = false
		e.SummaryAt = start + 1
	case bytes.Contains(b, []byte(`"type":"assistant"`)) && bytes.Contains(b, []byte(`"usage"`)) &&
		!bytes.Contains(b, []byte(`"model":"<synthetic>"`)):
		// A synthetic message (an API error) has no usage of its own.
		return append([]byte(nil), b...)
	}
	return nil
}

// codexLine reads one line of a codex transcript: a compacted line counts
// a compaction (its message is the summary), a token_count event is
// returned as the usage and a turn_context as the model, to be decoded if
// they stay the last.
func (e *ctxEntry) codexLine(b []byte, start int64) (usage, model []byte) {
	head := b[:min(len(b), 256)]
	switch {
	case bytes.Contains(head, []byte(`"type":"compacted"`)):
		e.compacted(b)
		e.SummaryAt = start + 1
	case bytes.Contains(b, []byte(`"type":"token_count"`)) && !bytes.Contains(b, []byte(`"info":null`)):
		return append([]byte(nil), b...), nil
	case bytes.Contains(head, []byte(`"type":"turn_context"`)):
		return nil, append([]byte(nil), b...)
	}
	return nil, nil
}

// decodeUsage sets the model and tokens of the last usage line.
func (e *ctxEntry) decodeUsage(b []byte) {
	if e.Parser == parserClaude {
		var l struct {
			Message struct {
				Model string `json:"model"`
				Usage *struct {
					In    int64 `json:"input_tokens"`
					Read  int64 `json:"cache_read_input_tokens"`
					Write int64 `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(b, &l) != nil || l.Message.Usage == nil || strings.HasPrefix(l.Message.Model, "<") {
			return // "<synthetic>": an error message cairn did not send
		}
		u := l.Message.Usage
		if n := u.In + u.Read + u.Write; n > 0 {
			e.Model, e.Tokens = l.Message.Model, n
		}
		return
	}
	var l struct {
		Payload struct {
			Info *struct {
				Last struct {
					In int64 `json:"input_tokens"`
				} `json:"last_token_usage"`
				Window int64 `json:"model_context_window"`
			} `json:"info"`
		} `json:"payload"`
	}
	if json.Unmarshal(b, &l) != nil || l.Payload.Info == nil {
		return
	}
	if l.Payload.Info.Last.In > 0 {
		e.Tokens = l.Payload.Info.Last.In
	}
	if l.Payload.Info.Window > 0 {
		e.Window = l.Payload.Info.Window
	}
}

// CtxSummary is the last compaction summary of the transcript at path
// (at is Ctx.SummaryAt), redacted (with the adapter's secret fields);
// "" when there is none or it no longer reads (the file changed).
func CtxSummary(path, parser string, at int64, secretFields []string) (string, error) {
	if at <= 0 {
		return "", nil
	}
	f, err := openRegular(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(at-1, io.SeekStart); err != nil {
		return "", err
	}
	b, _, err := readLine(bufio.NewReaderSize(f, 256<<10))
	if err != nil {
		return "", nil
	}
	var text string
	switch parser {
	case parserClaude:
		var l struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(b, &l) != nil {
			return "", nil
		}
		if json.Unmarshal(l.Message.Content, &text) != nil {
			var blocks []struct {
				Type, Text string
			}
			_ = json.Unmarshal(l.Message.Content, &blocks)
			var parts []string
			for _, bl := range blocks {
				if bl.Type == "text" {
					parts = append(parts, bl.Text)
				}
			}
			text = strings.Join(parts, "\n")
		}
	case parserCodex:
		var l struct {
			Payload struct {
				Message string `json:"message"`
			} `json:"payload"`
		}
		if json.Unmarshal(b, &l) != nil {
			return "", nil
		}
		text = l.Payload.Message
	}
	return RedactFields(text, secretFields), nil
}
