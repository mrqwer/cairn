package host

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// debugEnv turns the input debug log on: 1 logs typed text as its
// length, 2 as it is.
const debugEnv = "CAIRN_DESK_DEBUG_INPUT"

// debugInputLevel reads debugEnv from env (the last setting wins).
func debugInputLevel(env []string) int {
	lv := 0
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, debugEnv+"="); ok {
			switch v {
			case "", "0":
				lv = 0
			case "2":
				lv = 2
			default:
				lv = 1
			}
		}
	}
	return lv
}

// inputLogPath is the host's input debug log.
func inputLogPath(dir, id string) string { return filepath.Join(dir, id+"-input.log") }

// inputLog appends one line per change of the draft flag (the terminal's
// input line turned from empty to text, or back): when, why, the length,
// the tool's state and the bytes of the read that did it. It is opened on
// the first line (0600) and kept after the host ends.
type inputLog struct {
	path  string
	level int
	f     *os.File
	err   error
}

func (l *inputLog) write(now time.Time, why string, n int, state string, evs []keyEv) {
	if l.err != nil {
		return
	}
	if l.f == nil {
		if l.f, l.err = os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); l.err != nil {
			return
		}
	}
	flag := "off"
	if n > 0 {
		flag = "on"
	}
	line := fmt.Sprintf("%s draft %s reason=%q chars=%d state=%s", now.Format("2006-01-02T15:04:05.000Z07:00"), flag, why, n, state)
	if evs != nil {
		line += " input=" + escapeEvs(evs, l.level >= 2)
	}
	_, _ = l.f.WriteString(line + "\n")
}

func (l *inputLog) close() {
	if l.f != nil {
		_ = l.f.Close()
	}
}

// escapeEvs shows a read's bytes in a quoted line: control and non-ASCII
// bytes as \xNN; each run of typed characters as <text:N> unless show.
func escapeEvs(evs []keyEv, show bool) string {
	var b strings.Builder
	b.WriteByte('"')
	run := 0
	end := func() {
		if run > 0 {
			fmt.Fprintf(&b, "<text:%d>", run)
			run = 0
		}
	}
	for _, e := range evs {
		if e.kind == keyText && !show {
			run++
			continue
		}
		end()
		for _, c := range e.raw {
			switch {
			case c == '"' || c == '\\':
				b.WriteByte('\\')
				b.WriteByte(c)
			case c >= 0x20 && c < 0x7f:
				b.WriteByte(c)
			default:
				fmt.Fprintf(&b, "\\x%02x", c)
			}
		}
	}
	end()
	b.WriteByte('"')
	return b.String()
}
