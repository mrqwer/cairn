//go:build linux || darwin

package host

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// fakeTool plays claude (FAKE_KIND=claude) or codex on its terminal: a
// line is a prompt ("got: …"), a turn lasts FAKE_TURN ms and ends with the
// Stop hook or codex's notify; "perm CMD" asks permission ("1" allows, Esc
// denies); "exit N" exits with N.
func fakeTool() {
	kind := os.Getenv("FAKE_KIND")
	turn, _ := strconv.Atoi(os.Getenv("FAKE_TURN"))
	hooks := map[string][]string{}
	var notify []string
	for i, a := range os.Args {
		if a == "--settings" && i+1 < len(os.Args) {
			var s struct {
				Hooks map[string][]struct {
					Hooks []struct{ Command string }
				}
			}
			b, _ := os.ReadFile(os.Args[i+1])
			_ = json.Unmarshal(b, &s)
			for e, g := range s.Hooks {
				hooks[e] = shWords(g[0].Hooks[0].Command)
			}
		}
		if a == "-c" && i+1 < len(os.Args) && strings.HasPrefix(os.Args[i+1], "notify=") {
			_ = json.Unmarshal([]byte(strings.TrimPrefix(os.Args[i+1], "notify=")), &notify)
		}
	}
	fd := int(os.Stdin.Fd())
	if t, err := unix.IoctlGetTermios(fd, ioctlGetTermios); err == nil {
		t.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG
		t.Iflag &^= unix.ICRNL
		t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
		_ = unix.IoctlSetTermios(fd, ioctlSetTermios, t)
	}
	var mu sync.Mutex
	say := func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Printf(f+"\r\n", a...)
	}
	hook := func(event string, in map[string]any) {
		argv := hooks[event]
		if len(argv) == 0 {
			return
		}
		b, _ := json.Marshal(in)
		c := exec.Command(argv[0], argv[1:]...)
		c.Env = append(os.Environ(), "HOST_TEST_ROLE=hook")
		c.Stdin = bytes.NewReader(b)
		_ = c.Run()
	}
	busy, perm := false, false
	endTurn := func() {
		go func() {
			time.Sleep(time.Duration(turn) * time.Millisecond)
			mu.Lock()
			busy = false
			mu.Unlock()
			if kind == "codex" {
				if len(notify) > 0 {
					c := exec.Command(notify[0], append(notify[1:], `{"type":"agent-turn-complete","thread-id":"thread-9"}`)...)
					c.Env = append(os.Environ(), "HOST_TEST_ROLE=hook")
					_ = c.Run()
				}
				return
			}
			hook("Stop", map[string]any{"session_id": "sess-1"})
		}()
	}
	submit := func(text string) {
		mu.Lock()
		was := busy
		busy = true
		mu.Unlock()
		if was {
			say("OVERLAP %q", text)
		}
		hook("UserPromptSubmit", map[string]any{"session_id": "sess-1"})
		say("got: %q", text)
		if n, ok := strings.CutPrefix(text, "exit "); ok {
			code, _ := strconv.Atoi(n)
			os.Exit(code)
		}
		if cmd, ok := strings.CutPrefix(text, "perm "); ok {
			in := map[string]any{"session_id": "sess-1", "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}}
			hook("PreToolUse", in)
			hook("PermissionRequest", in)
			perm = true
			return
		}
		endTurn()
	}
	fmt.Print("\x1b[?2004hfake ready\r\n")
	hook("SessionStart", map[string]any{"session_id": "sess-1"})
	var line []byte
	pasting, lastEsc := false, false
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return
		}
		b := buf[:n]
		for len(b) > 0 {
			switch {
			case bytes.HasPrefix(b, []byte("\x1b[200~")):
				pasting, b = true, b[6:]
			case bytes.HasPrefix(b, []byte("\x1b[201~")):
				pasting, b = false, b[6:]
			case pasting:
				line, b = append(line, b[0]), b[1:]
			case len(b) > 1 && b[0] == 0x1b && (b[1] == '[' || b[1] == ']'): // a report or an arrow: not text
				end := func(c byte) bool {
					if b[1] == '[' {
						return c >= 0x40 && c <= 0x7e
					}
					return c == 0x07
				}
				i := 2
				for i < len(b) && !end(b[i]) {
					i++
				}
				b = b[min(i+1, len(b)):]
			case perm && (b[0] == '1' || b[0] == 0x1b):
				perm = false
				if b[0] == '1' {
					say("allowed")
					hook("PostToolUse", map[string]any{"session_id": "sess-1"})
					endTurn()
				} else {
					say("denied")
					mu.Lock()
					busy = false
					mu.Unlock()
				}
				b = b[1:]
			case len(b) == 1 && b[0] == 0x1b: // a lone Esc; two empty the line
				if lastEsc {
					line = nil
				}
				lastEsc, b = !lastEsc, b[1:]
				continue
			case b[0] == '\r':
				submit(string(line))
				line, b = nil, b[1:]
			case b[0] == 0x15: // ^U empties the line
				line, b = nil, b[1:]
			case b[0] == 0x7f:
				if len(line) > 0 {
					line = line[:len(line)-1]
				}
				b = b[1:]

			default:
				line, b = append(line, b[0]), b[1:]
			}
		}
	}
}

// shWords splits a command of single-quoted and plain words.
func shWords(s string) []string {
	var out []string
	var w strings.Builder
	in, has := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'':
			in, has = !in, true
		case c == ' ' && !in:
			if has {
				out = append(out, w.String())
				w.Reset()
				has = false
			}
		case c == '\\' && !in && i+1 < len(s):
			i++
			w.WriteByte(s[i])
			has = true
		default:
			w.WriteByte(c)
			has = true
		}
	}
	if has {
		out = append(out, w.String())
	}
	return out
}
