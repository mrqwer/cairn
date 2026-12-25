package desk

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"unicode"
)

// sentMark finds a message typed into a terminal in the transcript later: its
// text's sum, in what was written after the offset After.
type sentMark struct {
	After int64  `json:"after"`
	Sum   string `json:"sum"`
}

// textSum ignores whitespace and control characters: terminals change them.
func textSum(text string) string {
	h := sha256.Sum256([]byte(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)))
	return hex.EncodeToString(h[:])
}

// maxSentLine bounds the lines looked at; a prompt (maxPrompt) fits even when
// every byte of it is escaped.
const maxSentLine = 4 << 20

// sentState is what became of a message typed into claude's terminal: "seen"
// (in the history), "mid" (claude took it during a turn: kept apart from the
// history's messages), "queued", or "" when the transcript does not tell.
func sentState(path string, m sentMark) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(m.After, io.SeekStart); err != nil {
		return ""
	}
	r := bufio.NewReaderSize(f, 64<<10)
	queued := 0
	for {
		b, err := sentLine(r)
		if err != nil {
			break
		}
		user, queue, att := bytes.Contains(b, []byte(`"type":"user"`)), bytes.Contains(b, []byte(`"queue-operation"`)), bytes.Contains(b, []byte(`"queued_command"`))
		if !user && !queue && !att {
			continue
		}
		var x struct {
			Type      string `json:"type"`
			Operation string `json:"operation"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Attachment struct {
				Type   string          `json:"type"`
				Prompt json.RawMessage `json:"prompt"`
			} `json:"attachment"`
		}
		if json.Unmarshal(b, &x) != nil {
			continue
		}
		switch {
		case x.Type == "user" && textSum(contentText(x.Message.Content)) == m.Sum:
			return "seen"
		case x.Attachment.Type == "queued_command" && textSum(contentText(x.Attachment.Prompt)) == m.Sum:
			return "mid"
		case x.Type == "queue-operation" && x.Operation == "enqueue":
			queued++
		case x.Type == "queue-operation":
			queued = max(0, queued-1)
		}
	}
	if queued > 0 {
		return "queued"
	}
	return ""
}

// sentLine is the next complete line; one over maxSentLine comes back empty.
func sentLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	long := false
	for {
		b, err := r.ReadSlice('\n')
		if long = long || len(line)+len(b) > maxSentLine; long {
			line = nil
		} else {
			line = append(line, b...)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

// contentText is the text of a message: a string, or its text parts.
func contentText(b json.RawMessage) string {
	var s string
	if json.Unmarshal(b, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(b, &parts)
	for _, p := range parts {
		if p.Type == "text" {
			s += p.Text
		}
	}
	return s
}
