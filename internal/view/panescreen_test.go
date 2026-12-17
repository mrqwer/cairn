package view

import (
	"strings"
	"testing"
)

func TestKeyAllow(t *testing.T) {
	for _, k := range []string{"1", "9", "Enter", "Escape", "Up", "Down", "Tab", "BTab", "C-c"} {
		if !PaneKeyOK(k) {
			t.Errorf("%q refused", k)
		}
	}
	for _, k := range []string{"", "0", "10", "C-d", "q", "enter", "Enter;x", "Enter Enter", "-t", "Space", "\n"} {
		if PaneKeyOK(k) {
			t.Errorf("%q allowed", k)
		}
	}
}

func TestScreenTextRedactsAndCuts(t *testing.T) {
	key := "sk-ant-api03-" + strings.Repeat("Ab1_", 10)
	var b strings.Builder
	for i := 0; i < 100; i++ {
		b.WriteString("line\n")
	}
	b.WriteString("use " + key + " \x1b[31mred\x1b[0m\n\n\n")
	got := ScreenText(b.String())
	if strings.Contains(got, key) || strings.ContainsAny(got, "\x1b\x07") || !strings.Contains(got, "[redacted]") || !strings.HasSuffix(got, "red") {
		t.Fatalf("%q", got)
	}
	if n := strings.Count(got, "\n") + 1; n != ScreenLines {
		t.Fatalf("%d lines", n)
	}
}
