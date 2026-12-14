package usage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Tokens are the tokens of one account: today and in the 7 days up to
// today (local calendar days).
type Tokens struct{ Today, Week int64 }

// Transcript is one conversation's transcript and the account it is
// bound to (accounts share history directories, so a transcript counts
// for the account its conversation record names).
type Transcript struct {
	Key    string // tool/account
	Path   string
	Parser string // the adapter's history.parser
}

// maxLine bounds one transcript line that is read.
const maxLine = 16 << 20

// fileTokens is what a TokenCounter remembers of one transcript: how far
// it was read, the tokens by local day, and the parser's state.
type fileTokens struct {
	parser string
	offset int64
	days   map[string]int64
	ids    map[string]bool // claude: message ids counted
	last   int64           // codex: the running total
}

// TokenCounter counts transcript tokens incrementally: each call reads
// only what was appended to a transcript since the last one. It is safe
// for concurrent use.
type TokenCounter struct {
	mu    sync.Mutex
	files map[string]*fileTokens
}

// NewTokenCounter is an empty counter.
func NewTokenCounter() *TokenCounter { return &TokenCounter{files: map[string]*fileTokens{}} }

// CountTokens counts ts once, with a counter of its own.
func CountTokens(ts []Transcript, now time.Time) map[string]Tokens {
	return NewTokenCounter().Count(ts, now)
}

// Count sums the tokens of the transcripts by key, over the 7 local days
// up to now's. A transcript not changed in that time and never read is
// not opened; one that shrank is read again from the start; one not in ts
// is forgotten. A path counts once. Parsers other than claude-jsonl@1 and
// codex-jsonl@1 count nothing.
func (c *TokenCounter) Count(ts []Transcript, now time.Time) map[string]Tokens {
	c.mu.Lock()
	defer c.mu.Unlock()
	today := now.Local().Format(time.DateOnly)
	first := now.Local().AddDate(0, 0, -6).Format(time.DateOnly)
	out := map[string]Tokens{}
	seen := map[string]bool{}
	for _, t := range ts {
		if seen[t.Path] || t.Path == "" || (t.Parser != "claude-jsonl@1" && t.Parser != "codex-jsonl@1") {
			continue
		}
		seen[t.Path] = true
		ft := c.files[t.Path]
		if ft == nil || ft.parser != t.Parser {
			ft = &fileTokens{parser: t.Parser, days: map[string]int64{}, ids: map[string]bool{}}
			c.files[t.Path] = ft
		}
		_ = ft.read(t.Path, now.AddDate(0, 0, -8))
		for d := range ft.days {
			if d < first {
				delete(ft.days, d)
			}
		}
		s := out[t.Key]
		for d, n := range ft.days {
			s.Week += n
			if d == today {
				s.Today += n
			}
		}
		if s != (Tokens{}) {
			out[t.Key] = s
		}
	}
	for p := range c.files {
		if !seen[p] {
			delete(c.files, p)
		}
	}
	return out
}

// read parses the complete lines appended to p since ft.offset (all of it
// when p shrank). A file never read and not changed since is skipped.
func (ft *fileTokens) read(p string, since time.Time) error {
	f, err := os.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0) //nolint:gosec // a transcript of a recorded conversation
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if fi.Size() < ft.offset {
		*ft = fileTokens{parser: ft.parser, days: map[string]int64{}, ids: map[string]bool{}}
	}
	if fi.Size() == ft.offset || (ft.offset == 0 && fi.ModTime().Before(since)) {
		return nil
	}
	if _, err := f.Seek(ft.offset, io.SeekStart); err != nil {
		return err
	}
	needle, line := []byte(`"usage"`), ft.claudeLine
	if ft.parser == "codex-jsonl@1" {
		needle, line = []byte(`"token_count"`), ft.codexLine
	}
	r := bufio.NewReaderSize(f, 256<<10)
	for {
		b, err := r.ReadSlice('\n')
		n := int64(len(b))
		var long []byte
		if errors.Is(err, bufio.ErrBufferFull) {
			// A long line (a pasted file): read the rest, kept up to maxLine.
			long = append(long, b...)
			for errors.Is(err, bufio.ErrBufferFull) {
				b, err = r.ReadSlice('\n')
				n += int64(len(b))
				if len(long) < maxLine {
					long = append(long, b...)
				}
			}
			b = long
		}
		if err != nil {
			// An incomplete last line is read again next time.
			if err == io.EOF {
				return nil
			}
			return err
		}
		ft.offset += n
		if len(b) <= maxLine && bytes.Contains(b, needle) {
			line(b)
		}
	}
}

func (ft *fileTokens) add(at time.Time, n int64) {
	if n > 0 && !at.IsZero() {
		ft.days[at.Local().Format(time.DateOnly)] += n
	}
}

// claudeLine counts message.usage (input, output, cache read and write),
// once per message id (a streamed message repeats its usage).
func (ft *fileTokens) claudeLine(b []byte) {
	var l struct {
		Timestamp time.Time `json:"timestamp"`
		Message   struct {
			ID    string `json:"id"`
			Usage *struct {
				In    int64 `json:"input_tokens"`
				Out   int64 `json:"output_tokens"`
				Read  int64 `json:"cache_read_input_tokens"`
				Write int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(b, &l) != nil || l.Message.Usage == nil {
		return
	}
	if l.Message.ID != "" {
		if ft.ids[l.Message.ID] {
			return
		}
		ft.ids[l.Message.ID] = true
	}
	u := l.Message.Usage
	ft.add(l.Timestamp, u.In+u.Out+u.Read+u.Write)
}

// codexLine counts token_count events by the growth of their running
// total (a repeated event adds nothing).
func (ft *fileTokens) codexLine(b []byte) {
	var l struct {
		Timestamp time.Time `json:"timestamp"`
		Payload   struct {
			Type string `json:"type"`
			Info *struct {
				Total struct {
					Total int64 `json:"total_tokens"`
				} `json:"total_token_usage"`
			} `json:"info"`
		} `json:"payload"`
	}
	if json.Unmarshal(b, &l) != nil || l.Payload.Type != "token_count" || l.Payload.Info == nil {
		return
	}
	if t := l.Payload.Info.Total.Total; t > ft.last {
		ft.add(l.Timestamp, t-ft.last)
		ft.last = t
	}
}
