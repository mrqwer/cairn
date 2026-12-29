package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// replies are what terminals answer to the queries claude and codex send
// at start: none of it is the person typing.
var replies = map[string]string{
	"DA1":            "\x1b[?62;22;52c",
	"DA2":            "\x1b[>1;10;0c",
	"DA3":            "\x1bP!|7E565445\x1b\\",
	"XTVERSION":      "\x1bP>|kitty(0.40.1)\x1b\\",
	"XTVERSION BEL":  "\x1bP>|WezTerm 20240203\x07",
	"OSC 10 BEL":     "\x1b]10;rgb:ffff/ffff/ffff\x07",
	"OSC 11 ST":      "\x1b]11;rgb:1e1e/1e1e/2e2e\x1b\\",
	"OSC 52":         "\x1b]52;c;" + strings.Repeat("aGVsbG8g", 100) + "\x07",
	"kitty flags":    "\x1b[?15u",
	"DECRQM private": "\x1b[?2026;2$y",
	"DECRQM ANSI":    "\x1b[4;2$y",
	"CPR":            "\x1b[12;40R",
	"DECXCPR":        "\x1b[?12;40;1R",
	"DSR":            "\x1b[0n",
	"window size":    "\x1b[8;24;80t",
	"cell size":      "\x1b[6;18;9t",
	"DECRPSS":        "\x1bP1$r0;38:2:1:2:3m\x1b\\",
	"DECRPSS bad":    "\x1bP0$r\x1b\\",
	"XTGETTCAP":      "\x1bP1+r544e=787465726d2d6b69747479\x1b\\",
	"APC kitty gfx":  "\x1b_Gi=31;OK\x1b\\",
	"PM":             "\x1b^private\x1b\\",
	"SOS":            "\x1bXstring\x1b\\",
	"focus":          "\x1b[I\x1b[O",
	"SGR mouse":      "\x1b[<0;10;5M\x1b[<0;10;5m",
}

// texts are the characters the events say were typed.
func texts(evs []keyEv) string {
	var b strings.Builder
	for _, e := range evs {
		if e.kind == keyText {
			b.WriteRune(e.r)
		}
		if e.kind != keyText && e.kind != keyReport {
			b.WriteString("<key>")
		}
	}
	return b.String()
}

// Every terminal reply is a report, whole or cut anywhere by a read
// boundary, and the key after it is still read as typed.
func TestTerminalRepliesAreNotTyping(t *testing.T) {
	for name, r := range replies {
		var p inputParser
		if got := texts(p.parse([]byte(r + "a"))); got != "a" {
			t.Errorf("%s: typed %q, want \"a\"", name, got)
		}
		for i := 1; i < len(r); i++ {
			var p inputParser
			got := texts(p.parse([]byte(r[:i]))) + texts(p.parse([]byte(r[i:]+"a")))
			if got != "a" || p.waiting() {
				t.Errorf("%s cut at %d: typed %q (waiting %v), want \"a\"", name, i, got, p.waiting())
				break
			}
		}
	}
	var p inputParser // all at once, as a terminal answers a burst of queries
	var all string
	for _, r := range replies {
		all += r
	}
	if got := texts(p.parse([]byte(all))); got != "" {
		t.Errorf("burst typed %q", got)
	}
}

// A reply does not make a draft; text does, and Held says how much and
// when.
func TestRepliesMakeNoDraft(t *testing.T) {
	h := &host{}
	now := time.Date(2026, 1, 2, 10, 11, 12, 0, time.Local)
	for _, r := range replies {
		h.foldAll(h.parser.parse([]byte(r)), now)
	}
	if h.held() != "" {
		t.Fatalf("replies held the queue: %q", h.held())
	}
	h.foldAll(h.parser.parse([]byte("hi!")), now)
	if want := "unsent text in the terminal (3 characters typed at 10:11:12)"; h.held() != want {
		t.Fatalf("held %q, want %q", h.held(), want)
	}
	h.foldAll(h.parser.parse([]byte("\x7f\x7f")), now)
	if want := "unsent text in the terminal (1 character typed at 10:11:12)"; h.held() != want {
		t.Fatalf("held %q, want %q", h.held(), want)
	}
}

// Until claude's SessionStart, nothing from the terminal starts a draft;
// after it, typing does. The grace running out also ends the start.
func TestNoDraftBeforeSessionStart(t *testing.T) {
	h := &host{starting: true, dir: t.TempDir()}
	h.foldAll(h.parser.parse([]byte("garbage from a slow terminal\\\r")), time.Now())
	if h.held() != "" {
		t.Fatalf("held while starting: %q", h.held())
	}
	h.hook("SessionStart", json.RawMessage(`{}`))
	if h.starting || h.state != StateIdle {
		t.Fatalf("SessionStart: starting %v state %q", h.starting, h.state)
	}
	h.foldAll(h.parser.parse([]byte("x")), time.Now())
	if h.held() == "" {
		t.Fatal("typing after SessionStart held nothing")
	}
}

// CAIRN_DESK_DEBUG_INPUT=1 logs each change of the draft flag with the
// read's bytes, typed text as its length; =2 shows the text.
func TestInputDebugLog(t *testing.T) {
	for _, tc := range []struct {
		env  []string
		want int
	}{{nil, 0}, {[]string{"CAIRN_DESK_DEBUG_INPUT=0"}, 0}, {[]string{"CAIRN_DESK_DEBUG_INPUT=1"}, 1},
		{[]string{"CAIRN_DESK_DEBUG_INPUT=yes"}, 1}, {[]string{"CAIRN_DESK_DEBUG_INPUT=2"}, 2},
		{[]string{"CAIRN_DESK_DEBUG_INPUT=2", "CAIRN_DESK_DEBUG_INPUT="}, 0}} {
		if got := debugInputLevel(tc.env); got != tc.want {
			t.Errorf("%v: level %d, want %d", tc.env, got, tc.want)
		}
	}
	for _, lv := range []int{1, 2} {
		p := filepath.Join(t.TempDir(), "x-input.log")
		h := &host{state: StateIdle, dbg: &inputLog{path: p, level: lv}}
		now := time.Now()
		h.foldAll(h.parser.parse([]byte("\x1b[?1usecret")), now)
		h.foldAll(h.parser.parse([]byte("1")), now) // no change of the flag: no line
		h.foldAll(h.parser.parse([]byte("\x15")), now)
		h.dbg.close()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) != 2 {
			t.Fatalf("level %d: %d lines:\n%s", lv, len(lines), b)
		}
		on := `draft on reason="typed" chars=1 state=idle input="\x1b[?1u` + map[int]string{1: `<text:6>"`, 2: `secret"`}[lv]
		if !strings.Contains(lines[0], on) || !strings.Contains(lines[1], `draft off reason="ctrl-u" chars=0 state=idle input="\x15"`) {
			t.Fatalf("level %d lines:\n%s\nwant %s", lv, b, on)
		}
		if lv == 1 && strings.Contains(string(b), "secret") {
			t.Fatal("level 1 logged the typed text")
		}
		if fi, _ := os.Stat(p); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Fatalf("log mode %v", fi.Mode())
		}
	}
}
