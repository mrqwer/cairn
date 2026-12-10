package ui

import (
	"testing"
	"unicode"
)

// The range table in width_table.go is hand-maintained against Unicode 15.1
// EastAsianWidth.txt (W and F) plus Emoji_Presentation. These tests guard
// its shape and spot-check it; to update it, edit the ranges and keep
// TestWidthTableSortedNonOverlapping and TestWidthTableCoversScripts green.

func TestRuneWidthSamples(t *testing.T) {
	for _, c := range []struct {
		s    string
		want int
	}{
		{"a", 1},
		{"語", 2},
		{"한", 2},
		{"Ａ", 2}, // fullwidth A
		{"😀", 2},
		{"👨\u200d👩\u200d👧", 2}, // ZWJ family: width of its first rune
		{"é", 1},               // precomposed
		{"e\u0301", 1},         // e + combining acute
		{"\u200b", 0},          // zero width space
		{"\x1b", 0},
		{"\x00", 0},
		{"\u0085", 0},                         // C1 control
		{"\u00ad", 0},                         // soft hyphen (Cf)
		{"\ufe0f", 0},                         // variation selector 16
		{"\ufe0e", 0},                         // variation selector 15
		{"☺\ufe0f", 1},                        // narrow base + VS16 keeps the base's width
		{"·", 1},                              // East Asian Ambiguous counts narrow
		{"→", 1},                              // ambiguous too
		{"ｱ", 1},                              // halfwidth katakana
		{"\U0001F1F0\U0001F1FF", 2},           // flag KZ: regional indicator pair
		{"\U0001F1F0", 2},                     // lone regional indicator (Emoji_Presentation)
		{"👍\U0001F3FD", 2},                    // emoji + skin tone modifier
		{"1\ufe0f\u20e3", 1},                  // keycap: base, VS16, enclosing keycap (Me)
		{"👍\ufe0f\U0001F3FD", 2},              // modifier after a selector still joins the base
		{"a \U0001F3FD", 4},                   // a lone modifier is its own wide emoji
		{"\U0001F1F0\U0001F1FF\U0001F1F0", 4}, // a flag, then a lone indicator
		{"\uFFFD", 1},
		{"\xff", 1},     // invalid byte reads as U+FFFD
		{"\xff\xfe", 2}, // each invalid byte is one U+FFFD
		{"日本語abc", 9},
		{"", 0},
	} {
		if got := Width(c.s); got != c.want {
			t.Errorf("Width(%q) = %d, want %d", c.s, got, c.want)
		}
	}
	for r, want := range map[rune]int{'a': 1, '語': 2, '한': 2, 'Ａ': 2, '😀': 2, 'é': 1, 0x200b: 0, 0x200c: 0, 0x200d: 0, 0x1b: 0, 0x7f: 0, 0x0301: 0, 0x20dd: 0, 0x3000: 2, 0x303f: 1, 0x31ef: 2, 0x2ffc: 2, 0x2ebf0: 2} {
		if got := RuneWidth(r); got != want {
			t.Errorf("RuneWidth(%U) = %d, want %d", r, got, want)
		}
	}
}

func TestWidthTableSortedNonOverlapping(t *testing.T) {
	if len(wideTable) == 0 {
		t.Fatal("empty table")
	}
	for i, rg := range wideTable {
		if rg.lo > rg.hi {
			t.Errorf("range %d: lo %U > hi %U", i, rg.lo, rg.hi)
		}
		if i > 0 && wideTable[i-1].hi+1 >= rg.lo {
			t.Errorf("range %d (%U) overlaps or touches range %d (%U): merge them", i, rg.lo, i-1, wideTable[i-1].hi)
		}
	}
}

// Every Han ideograph and Hangul syllable, and every assigned Hiragana, is
// wide: a cheap cross-check of the table against the stdlib script tables.
func TestWidthTableCoversScripts(t *testing.T) {
	for _, tab := range []*unicode.RangeTable{unicode.Han, unicode.Hiragana} {
		for r := rune(0x2E80); r <= 0x3FFFD; r++ {
			if r >= 0x16ff2 && r <= 0x16fff {
				continue // Han added after 15.1; the stdlib tracks newer Unicode
			}
			if unicode.Is(tab, r) && !unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) && !inWide(r) {
				t.Errorf("%U is Han/Hiragana but not in the wide table", r)
			}
		}
	}
	for r := rune(0xAC00); r <= 0xD7A3; r++ {
		if !inWide(r) {
			t.Fatalf("Hangul syllable %U not wide", r)
		}
	}
}

func TestPadTruncateWide(t *testing.T) {
	if got := Truncate("日本語abc", 4); got != "日…" || Width(got) > 4 {
		t.Errorf("Truncate(日本語abc, 4) = %q (width %d)", got, Width(got))
	}
	if got := Truncate("日本語abc", 5); got != "日本…" {
		t.Errorf("Truncate(日本語abc, 5) = %q", got)
	}
	if got := Truncate("日本語", 6); got != "日本語" {
		t.Errorf("Truncate fitting text = %q", got)
	}
	if got := Truncate("👨\u200d👩\u200d👧 team", 3); got != "👨\u200d👩\u200d👧…" {
		t.Errorf("Truncate kept a broken ZWJ sequence: %q", got)
	}
	if got := Truncate("cafe\u0301 au lait", 5); got != "cafe\u0301…" {
		t.Errorf("Truncate dropped a combining mark: %q", got)
	}
	if got := Truncate("日本", 1); got != "…" {
		t.Errorf("Truncate(日本, 1) = %q", got)
	}
	if got := Truncate("日本", 0); got != "" {
		t.Errorf("Truncate(日本, 0) = %q", got)
	}
	if got := Pad("日本", 6); Width(got) != 6 || got != "日本  " {
		t.Errorf("Pad(日本, 6) = %q (width %d)", got, Width(got))
	}
	if got := Pad("cafe\u0301", 6); got != "cafe\u0301  " {
		t.Errorf("Pad(café combining, 6) = %q", got)
	}
	if got := Pad("日本語", 4); got != "日本語" {
		t.Errorf("Pad never shortens: %q", got)
	}
	for _, s := range []string{"", "abc", "日本語abc", "a日b本c", "👨\u200d👩\u200d👧 team", "e\u0301\u0301x", "\xff\xfe", "\U0001F1F0\U0001F1FFkz"} {
		for n := 0; n <= 12; n++ {
			got := Clip(s, n)
			if Width(got) != n {
				t.Errorf("Clip(%q, %d) = %q, width %d", s, n, got, Width(got))
			}
			if tr := Truncate(s, n); Width(tr) > n {
				t.Errorf("Truncate(%q, %d) = %q, width %d", s, n, tr, Width(tr))
			}
		}
	}
	if got := Clip("日本語", 5); got != "日本 " {
		t.Errorf("Clip(日本語, 5) = %q: a wide rune at the edge becomes a space", got)
	}
	if got := Clip("abc", 2); got != "ab" {
		t.Errorf("Clip(abc, 2) = %q", got)
	}
}

func TestWrapWide(t *testing.T) {
	got := Wrap("日本語 日本語 日本語", 13)
	want := []string{"日本語 日本語", "日本語"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("Wrap = %q, want %q", got, want)
	}
	for _, l := range Wrap("ａｂｃ ｄｅｆ ｇｈｉ ｊｋｌ", 12) {
		if Width(l) > 12 {
			t.Errorf("Wrap line %q is %d wide", l, Width(l))
		}
	}
}

func TestEachRuneMatchesWidth(t *testing.T) {
	for _, s := range []string{"", "abc", "語x", "é", "👨‍👩‍👧", "🇰🇿🇰", "👍🏽", "a\xffb"} {
		sum, n := 0, 0
		EachRune(s, func(r rune, w int) bool { sum += w; n++; return true })
		if sum != Width(s) {
			t.Errorf("%q: EachRune sums %d, Width %d", s, sum, Width(s))
		}
		if s == "a\xffb" && n != 3 {
			t.Errorf("invalid byte runes %d", n)
		}
	}
	n := 0
	EachRune("abc", func(rune, int) bool { n++; return false })
	if n != 1 {
		t.Errorf("did not stop: %d", n)
	}
}
