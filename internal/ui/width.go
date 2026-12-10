package ui

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Display width: how many terminal columns text takes. It is a per-rune
// table plus three sequence rules, not full grapheme segmentation:
//
//   - Combining and enclosing marks (Mn, Me), format characters (Cf, which
//     includes ZWSP, ZWNJ, ZWJ, the soft hyphen and emoji tag characters),
//     the variation selectors U+FE0E/U+FE0F and C0/C1 controls take 0.
//   - East Asian Wide and Fullwidth, and emoji with default emoji
//     presentation, take 2 (width_table.go, Unicode 15.1).
//   - East Asian Ambiguous runes (·, →, Greek, Cyrillic, box drawing…)
//     take 1, as terminals outside CJK locales draw them.
//   - Everything else takes 1, including U+FFFD, which each invalid UTF-8
//     byte decodes to.
//
// In a string, a rune after U+200D (ZWJ) takes 0, so an emoji ZWJ
// sequence is as wide as its first rune; an emoji skin-tone modifier after
// a wide rune takes 0; and the second regional indicator of a flag pair
// takes 0. A narrow base followed by U+FE0F (☺\ufe0f) stays 1 even though some
// terminals draw it 2: there is no portable answer and 1 never overflows
// on terminals that ignore the selector.

// RuneWidth returns the columns r takes on its own: 0, 1 or 2.
func RuneWidth(r rune) int {
	switch {
	case r < 0x20 || (r >= 0x7f && r <= 0x9f):
		return 0
	case r < 0x300: // Latin fast path: no marks, wide or format runes except U+00AD
		if r == 0xad {
			return 0
		}
		return 1
	case r >= 0x200b && r <= 0x200d, r == 0xfe0e, r == 0xfe0f:
		return 0
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case inWide(r):
		return 2
	}
	return 1
}

func inWide(r rune) bool {
	if r < wideTable[0].lo {
		return false
	}
	i := sort.Search(len(wideTable), func(i int) bool { return wideTable[i].hi >= r })
	return i < len(wideTable) && wideTable[i].lo <= r
}

const zwj = 0x200d

func isRegional(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }
func isSkinTone(r rune) bool { return r >= 0x1f3fb && r <= 0x1f3ff }

// widths calls fn with the byte offset and size of each rune of s and the
// columns it takes in context, stopping when fn returns false. An invalid
// byte is one rune of size 1.
func widths(s string, fn func(i, size, w int) bool) {
	prev := rune(-1)
	baseW := 0        // width of the last rune that took columns
	flagOpen := false // a regional indicator is waiting for its pair
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		w := RuneWidth(r)
		switch {
		case prev == zwj:
			w = 0
		case isSkinTone(r) && baseW == 2:
			w = 0
		case isRegional(r) && flagOpen:
			w = 0
		}
		flagOpen = isRegional(r) && !flagOpen
		if !fn(i, size, w) {
			return
		}
		prev = r
		if w > 0 {
			baseW = w
		}
		i += size
	}
}

// Width returns the columns s takes on a terminal.
func Width(s string) int {
	n := 0
	widths(s, func(_, _, w int) bool { n += w; return true })
	return n
}

// prefix returns the longest prefix of s at most n columns wide and its
// width. Zero-width runes after the last kept rune stay with it.
func prefix(s string, n int) (string, int) {
	end, used := 0, 0
	widths(s, func(i, size, w int) bool {
		if used+w > n {
			return false
		}
		used += w
		end = i + size
		return true
	})
	return s[:end], used
}

// Clip cuts s to at most n columns without an ellipsis and pads it to
// exactly n, for fixed-width cells. A wide rune that would cross the edge
// becomes a space.
func Clip(s string, n int) string {
	if n <= 0 {
		return ""
	}
	p, w := prefix(s, n)
	return p + strings.Repeat(" ", n-w)
}

// EachRune calls fn with each rune of s and the columns it takes in
// context (the same widths Width sums), stopping when fn returns false. An
// invalid byte is U+FFFD of width 1. The terminal cell buffer uses it so
// that what it draws is exactly as wide as Width says.
func EachRune(s string, fn func(r rune, w int) bool) {
	widths(s, func(i, size, w int) bool {
		r, _ := utf8.DecodeRuneInString(s[i : i+size])
		return fn(r, w)
	})
}
