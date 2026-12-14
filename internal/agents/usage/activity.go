package usage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Tokens are the tokens of one account: today (local) and in 7 days.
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

// CountTokens sums the tokens of the transcripts by key, over the 7 days
// before now; a transcript not changed in that time is not opened. A path
// is counted once. Parsers other than claude-jsonl@1 and codex-jsonl@1
// count nothing.
func CountTokens(ts []Transcript, now time.Time) map[string]Tokens {
	out := map[string]Tokens{}
	week := now.Add(-7 * 24 * time.Hour)
	y, m, d := now.Local().Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	seen := map[string]bool{}
	for _, t := range ts {
		if seen[t.Path] || t.Path == "" {
			continue
		}
		seen[t.Path] = true
		count := func(at time.Time, n int64) {
			if n <= 0 || at.Before(week) {
				return
			}
			s := out[t.Key]
			s.Week += n
			if !at.Before(today) {
				s.Today += n
			}
			out[t.Key] = s
		}
		switch t.Parser {
		case "claude-jsonl@1":
			_ = eachLine(t.Path, week, []byte(`"usage"`), claudeLine(count))
		case "codex-jsonl@1":
			_ = eachLine(t.Path, week, []byte(`"token_count"`), codexLine(count))
		}
	}
	return out
}

// claudeLine counts message.usage (input, output, cache read and write),
// once per message id (a streamed message repeats its usage).
func claudeLine(count func(time.Time, int64)) func([]byte) {
	ids := map[string]bool{}
	return func(b []byte) {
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
			if ids[l.Message.ID] {
				return
			}
			ids[l.Message.ID] = true
		}
		u := l.Message.Usage
		count(l.Timestamp, u.In+u.Out+u.Read+u.Write)
	}
}

// codexLine counts token_count events by the growth of their running
// total (a repeated event adds nothing).
func codexLine(count func(time.Time, int64)) func([]byte) {
	var last int64
	return func(b []byte) {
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
		t := l.Payload.Info.Total.Total
		if t > last {
			count(l.Timestamp, t-last)
		}
		last = max(last, t)
	}
}

// eachLine calls fn on every line of the regular file p holding needle,
// unless p was last changed before since.
func eachLine(p string, since time.Time, needle []byte, fn func([]byte)) error {
	f, err := os.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0) //nolint:gosec // a transcript of a recorded conversation
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if fi.ModTime().Before(since) {
		return nil
	}
	r := bufio.NewReaderSize(f, 256<<10)
	for {
		b, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// A long line (a pasted file): read the rest, bounded.
			long := append([]byte(nil), b...)
			for errors.Is(err, bufio.ErrBufferFull) && len(long) < maxLine {
				b, err = r.ReadSlice('\n')
				long = append(long, b...)
			}
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}
			b = long
		}
		if len(b) > 0 && bytes.Contains(b, needle) {
			fn(b)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
