package index

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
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
//
// A conversation the tool continued under a new id has several
// transcripts: the current one and those of its earlier ids (Prior).
// Their compactions add up (a boundary the continuation copied counts
// once); the use and model are the current one's.
type CtxFile struct {
	Key, Path, Parser string
	MTime             time.Time
	Prior             bool
}

// Parsers context health reads (other formats give nothing).
const (
	parserClaude = "claude-jsonl@1"
	parserCodex  = "codex-jsonl@1"
)

// ctxEntry is what the cache keeps of one transcript: how far it was read
// and the result so far. Boundary: claude wrote a compact_boundary whose
// summary line has not come yet (it does not count again).
//
// CompactIDs are the uuids of the lines that counted a compaction (a
// continuation copies them with their uuid, so a conversation counts each
// once); Compactions - len(CompactIDs) had no uuid (codex). Version is
// ctxVersion: an entry of another version is read again.
type ctxEntry struct {
	Ctx
	Parser     string    `json:"parser"`
	Offset     int64     `json:"offset"`
	MTime      time.Time `json:"mtime"`
	Boundary   bool      `json:"boundary,omitempty"`
	CompactIDs []string  `json:"compact_ids,omitempty"`
	Version    int       `json:"v,omitempty"`
}

// ctxVersion changes when ctxEntry's reading changes.
const ctxVersion = 2

// CtxCache reads context health and keeps it in File (a JSON object by
// transcript path). The cache is a hint: unreadable, it is rebuilt.
//
// Budget, when over 0, bounds the bytes one Read reads (about: a line is
// read whole). A transcript not read to its end then gives no result
// (nor does its conversation) and goes on at the next Read: a first
// refresh does not read gigabytes of old transcripts at once.
type CtxCache struct {
	File   string
	Root   fsx.Root
	Budget int64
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
	type conv struct {
		cur     Ctx
		ids     map[string]bool
		anon    int
		last    time.Time
		partial bool
	}
	convs := map[string]*conv{}
	done := map[string]bool{}
	partial := map[string]bool{}
	dirty := false
	left := cc.Budget
	for _, f := range fs {
		if f.Path == "" || f.Parser != parserClaude && f.Parser != parserCodex {
			continue
		}
		if !done[f.Path] {
			done[f.Path] = true
			e, had := cache[f.Path]
			if e.Parser != f.Parser || e.Version != ctxVersion {
				e = ctxEntry{Parser: f.Parser, Version: ctxVersion}
			}
			before := e
			if f.MTime.IsZero() || !f.MTime.Equal(e.MTime) {
				limit := int64(-1)
				if cc.Budget > 0 {
					limit = max(left, 0)
				}
				n, cut, err := e.read(f.Path, limit)
				if err != nil {
					delete(cache, f.Path)
					dirty = dirty || had
					continue
				}
				left -= n
				partial[f.Path] = cut
			}
			dirty = dirty || !had || !e.same(before)
			cache[f.Path] = e
		}
		e, ok := cache[f.Path]
		if !ok {
			continue
		}
		c := convs[f.Key]
		if c == nil {
			c = &conv{ids: map[string]bool{}}
			convs[f.Key] = c
		}
		c.partial = c.partial || partial[f.Path]
		if !f.Prior {
			c.cur = e.Ctx
		}
		for _, id := range e.CompactIDs {
			c.ids[id] = true
		}
		c.anon += e.Compactions - len(e.CompactIDs)
		if e.LastCompact.After(c.last) {
			c.last = e.LastCompact
		}
	}
	out := make(map[string]Ctx, len(convs))
	for k, c := range convs {
		if c.partial {
			continue
		}
		x := c.cur
		x.Compactions, x.LastCompact = len(c.ids)+c.anon, c.last
		out[k] = x
	}
	if dirty {
		if b, err := json.Marshal(cache); err == nil {
			_ = cc.Root.MkdirAll(filepath.Dir(cc.File), 0o700)
			_ = cc.Root.WriteAtomic(cc.File, b, 0o600)
		}
	}
	return out
}

// same reports whether e and o hold the same.
func (e ctxEntry) same(o ctxEntry) bool {
	return e.Ctx == o.Ctx && e.Parser == o.Parser && e.Offset == o.Offset && e.MTime.Equal(o.MTime) &&
		e.Boundary == o.Boundary && e.Version == o.Version && slices.Equal(e.CompactIDs, o.CompactIDs)
}

// ctxMaxLine bounds the part of one line that is kept: lines are
// matched on it, and a longer line (a pasted file, a codex compaction
// with its history) is decoded only when it fits.
const ctxMaxLine = MaxLine

// read parses the complete lines appended to p since e.Offset (all of it
// when p shrank) and returns how many bytes it read. The last usage and
// model lines are decoded once, at the end. With limit ≥ 0 it stops after
// about limit bytes: it then reports cut, and e (MTime unset) goes on at
// the next read.
func (e *ctxEntry) read(p string, limit int64) (n int64, cut bool, err error) {
	f, err := openRegular(p)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return 0, false, err
	}
	if fi.Size() < e.Offset {
		*e = ctxEntry{Parser: e.Parser, Version: e.Version}
	}
	if fi.Size() == e.Offset {
		e.MTime = fi.ModTime().UTC()
		return 0, false, nil
	}
	if _, err := f.Seek(e.Offset, io.SeekStart); err != nil {
		return 0, false, err
	}
	var usage, model []byte
	r := bufio.NewReaderSize(f, 256<<10)
	from := e.Offset
	for {
		if limit >= 0 && e.Offset-from >= limit {
			cut = true
			break
		}
		start := e.Offset
		b, n, err := readLine(r)
		if err != nil {
			break // an incomplete last line is read again next time
		}
		e.Offset += n
		compactions := e.Compactions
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
		if e.Compactions != compactions {
			// The context was replaced: a turn before the compaction
			// tells nothing of it.
			usage, model = nil, nil
		}
	}
	if !cut {
		e.MTime = fi.ModTime().UTC()
	}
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
	return e.Offset - from, cut, nil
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

// compacted notes a compaction at the time of line b, by the line's
// uuid when it has one.
func (e *ctxEntry) compacted(b []byte) {
	e.Compactions++
	var l struct {
		Timestamp time.Time `json:"timestamp"`
		UUID      string    `json:"uuid"`
	}
	if json.Unmarshal(b, &l) == nil && !l.Timestamp.IsZero() {
		e.LastCompact = l.Timestamp.UTC()
	} else if t, ok := lineTime(b); ok {
		e.LastCompact = t
	}
	if l.UUID == "" {
		l.UUID = lineField(b, `"uuid":"`)
	}
	if l.UUID != "" {
		e.CompactIDs = append(e.CompactIDs, l.UUID)
	}
	e.Tokens = 0 // the context was replaced: unknown until the next turn
}

// lineTime is the "timestamp" of a line too long to decode.
func lineTime(b []byte) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, lineField(b, `"timestamp":"`))
	return t.UTC(), err == nil
}

// lineField is the string value after key (`"name":"`) in a line too
// long to decode ("" when absent).
func lineField(b []byte, key string) string {
	_, rest, ok := bytes.Cut(b, []byte(key))
	if !ok {
		return ""
	}
	v, _, _ := bytes.Cut(rest, []byte(`"`))
	return string(v)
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
