package ui

import (
	"reflect"
	"strings"
	"testing"
)

func TestBytes(t *testing.T) {
	for n, want := range map[uint64]string{512: "512 B", 1536: "1.5 KiB", 6 << 30: "6.0 GiB"} {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestTruncatePadWrap(t *testing.T) {
	if got := Truncate("héllo wörld", 6); got != "héllo…" {
		t.Errorf("Truncate = %q", got)
	}
	if got := Pad("ab", 4); got != "ab  " {
		t.Errorf("Pad = %q", got)
	}
	if got, want := Wrap("one two three four", 10), []string{"one two", "three four"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Wrap = %q, want %q", got, want)
	}
}

func TestNoColorPaintsNothing(t *testing.T) {
	if got := (Style{}).Red("x"); got != "x" {
		t.Errorf("plain style painted %q", got)
	}
	if got := (Style{Color: true}).Red("x"); got != "\x1b[31mx\x1b[0m" {
		t.Errorf("colour style gave %q", got)
	}
}

// The CLI tables are ASCII almost always: display width must give exactly
// the bytes the old rune-count helpers gave for printable ASCII (and for
// narrow non-ASCII such as é). Control characters now count 0, not 1; the
// CLI passes untrusted text through SafeLine before it reaches Pad.
func TestCLIASCIIOutputUnchanged(t *testing.T) {
	runeCount := func(s string) int { return len([]rune(s)) }
	oldPad := func(s string, n int) string {
		if w := runeCount(s); w < n {
			return s + strings.Repeat(" ", n-w)
		}
		return s
	}
	oldTrunc := func(s string, n int) string {
		if n <= 0 {
			return ""
		}
		if runeCount(s) <= n {
			return s
		}
		return string([]rune(s)[:n-1]) + "…"
	}
	for _, s := range []string{"", "a", "ID", "SESSION", "demo-project", "feature/long-branch-name-here", "héllo wörld", "a b  c d", "~!@#$%^&*()_+{}|:<>?`-=[];',./"} {
		for n := -1; n <= 32; n++ {
			if got, want := Pad(s, n), oldPad(s, n); got != want {
				t.Errorf("Pad(%q, %d) = %q, want %q", s, n, got, want)
			}
			if got, want := Truncate(s, n), oldTrunc(s, n); got != want {
				t.Errorf("Truncate(%q, %d) = %q, want %q", s, n, got, want)
			}
		}
	}
	if got, want := Wrap("check the tmux socket under XDG_RUNTIME_DIR and retry", 20), []string{"check the tmux", "socket under", "XDG_RUNTIME_DIR and", "retry"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Wrap = %q, want %q", got, want)
	}
}
