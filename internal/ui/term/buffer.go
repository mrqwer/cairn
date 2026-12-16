// Package term is cairn's terminal layer: raw mode, key decoding, a cell
// buffer and a row-diff renderer on stdlib and golang.org/x/sys/unix.
package term

import (
	"strings"
	"unicode"

	"github.com/mrqwer/cairn/v3/internal/ui"
)

// Color is one of the 16 ANSI colours, Default (the terminal's own), or a
// truecolor value made by RGB that carries an ANSI colour to draw where
// truecolor is not available.
type Color uint32

const (
	Default Color = iota
	Black
	Red
	Green
	Yellow
	Blue
	Magenta
	Cyan
	White
	BrightBlack
	BrightRed
	BrightGreen
	BrightYellow
	BrightBlue
	BrightMagenta
	BrightCyan
	BrightWhite
)

// rgbFlag marks a truecolor Color: bits 5–28 hold 0xRRGGBB, bits 0–4 the
// ANSI fallback.
const rgbFlag = 1 << 31

// RGB is the truecolor rgb (0xRRGGBB), drawn as fallback (an ANSI colour)
// on a terminal without truecolor.
func RGB(rgb uint32, fallback Color) Color {
	return Color(rgbFlag | (rgb&0xffffff)<<5 | uint32(fallback.ANSI()))
}

// IsRGB reports whether c is a truecolor value.
func (c Color) IsRGB() bool { return c&rgbFlag != 0 }

// Hex is the 0xRRGGBB of a truecolor c (0 for an ANSI colour).
func (c Color) Hex() uint32 {
	if !c.IsRGB() {
		return 0
	}
	return uint32(c>>5) & 0xffffff
}

// ANSI is c as one of the 16 ANSI colours (or Default): a truecolor value's
// fallback.
func (c Color) ANSI() Color {
	if c.IsRGB() {
		return c & 0x1f
	}
	return c
}

// Style is how a cell is drawn.
type Style struct {
	FG, BG                        Color
	Bold, Dim, Reverse, Underline bool
}

// Cell is one terminal column. A wide rune takes two cells: the first has
// Width 2, the second Width 0 and draws nothing. Comb holds the combining
// marks (Mn, Me) that follow Rune in the text; every other zero-width rune
// (ZWJ and what it joins, variation selectors, skin tones, the second half
// of a flag) is dropped, so a cell draws exactly the columns ui.Width counts.
type Cell struct {
	Rune  rune
	Width int8
	Style Style
	Comb  string
}

// maxComb bounds the marks kept on one cell, so stacked marks cannot grow
// a frame without limit.
const maxComb = 3

var blank = Cell{Rune: ' ', Width: 1}

// Buffer is a frame of W×H cells, row-major.
type Buffer struct {
	W, H  int
	Cells []Cell
}

// NewBuffer returns a w×h buffer of blank cells.
func NewBuffer(w, h int) *Buffer {
	w, h = max(w, 0), max(h, 0)
	b := &Buffer{W: w, H: h, Cells: make([]Cell, w*h)}
	for i := range b.Cells {
		b.Cells[i] = blank
	}
	return b
}

// Clone returns a copy of b.
func (b *Buffer) Clone() *Buffer {
	c := &Buffer{W: b.W, H: b.H, Cells: make([]Cell, len(b.Cells))}
	copy(c.Cells, b.Cells)
	return c
}

func isControl(r rune) bool { return r < 0x20 || (r >= 0x7f && r <= 0x9f) }

// set writes c at (x, y), blanking the other half of any wide rune it
// overwrites so that a wide rune is never split.
func (b *Buffer) set(x, y int, c Cell) {
	row := b.Cells[y*b.W : (y+1)*b.W]
	if row[x].Width == 0 && x > 0 {
		row[x-1] = Cell{Rune: ' ', Width: 1, Style: row[x-1].Style}
	}
	if row[x].Width == 2 && x+1 < b.W {
		row[x+1] = Cell{Rune: ' ', Width: 1, Style: row[x+1].Style}
	}
	row[x] = c
	if c.Width == 2 {
		if row[x+1].Width == 2 && x+2 < b.W {
			row[x+2] = Cell{Rune: ' ', Width: 1, Style: row[x+2].Style}
		}
		row[x+1] = Cell{Width: 0, Style: c.Style}
	}
}

// Put writes s at column x of row y in style st and returns the columns it
// used. Control runes (< 0x20, 0x7f, 0x80–0x9f) are dropped, widths come
// from ui.EachRune, a wide rune that would cross the right edge becomes a
// space, and nothing is drawn outside the buffer.
func (b *Buffer) Put(x, y int, s string, st Style) int {
	if y < 0 || y >= b.H || x >= b.W {
		return 0
	}
	start, last := x, -1 // last: index in the row of the cell that takes marks
	ui.EachRune(s, func(r rune, w int) bool {
		if isControl(r) {
			return true
		}
		if w == 0 {
			if last >= 0 && unicode.In(r, unicode.Mn, unicode.Me) {
				c := &b.Cells[y*b.W+last]
				if len([]rune(c.Comb)) < maxComb {
					c.Comb += string(r)
				}
			}
			return true
		}
		if x >= b.W {
			return false
		}
		switch {
		case x < 0 && x+w <= 0: // left of the buffer
		case x < 0: // a wide rune straddling the left edge
			b.set(0, y, Cell{Rune: ' ', Width: 1, Style: st})
			last = -1
		case x+w > b.W: // a wide rune crossing the right edge
			b.set(x, y, Cell{Rune: ' ', Width: 1, Style: st})
			x = b.W
			last = -1
			return false
		default:
			b.set(x, y, Cell{Rune: r, Width: int8(w), Style: st})
			last = x
		}
		x += w
		return true
	})
	return max(min(x, b.W)-max(start, 0), 0)
}

// Fill paints the w×h rectangle at (x, y) with blanks in style st, clipped
// to the buffer.
func (b *Buffer) Fill(x, y, w, h int, st Style) {
	x0, y0 := max(x, 0), max(y, 0)
	x1, y1 := min(x+w, b.W), min(y+h, b.H)
	for yy := y0; yy < y1; yy++ {
		for xx := x0; xx < x1; xx++ {
			b.set(xx, yy, Cell{Rune: ' ', Width: 1, Style: st})
		}
	}
}

// Text returns the buffer's characters, rows joined by "\n", trailing
// spaces kept. With StyleLayer it is the golden format of a frame.
func (b *Buffer) Text() string {
	var sb strings.Builder
	for y := 0; y < b.H; y++ {
		if y > 0 {
			sb.WriteByte('\n')
		}
		for _, c := range b.Cells[y*b.W : (y+1)*b.W] {
			if c.Width == 0 {
				continue
			}
			sb.WriteRune(c.Rune)
			sb.WriteString(c.Comb)
		}
	}
	return sb.String()
}

// StyleLayer returns one character per cell, rows joined by "\n": r for
// reverse, s for a background colour (the selection), b for bold, g, y, R
// and B for a green, yellow, red or blue foreground, d for dim or a bright
// black (muted) foreground, and . otherwise, the first that applies in
// that order. A truecolor value counts as its ANSI fallback; other
// colours show as '.'.
func (b *Buffer) StyleLayer() string {
	var sb strings.Builder
	for y := 0; y < b.H; y++ {
		if y > 0 {
			sb.WriteByte('\n')
		}
		for _, c := range b.Cells[y*b.W : (y+1)*b.W] {
			sb.WriteByte(styleChar(c.Style))
		}
	}
	return sb.String()
}

func styleChar(s Style) byte {
	switch {
	case s.Reverse:
		return 'r'
	case s.BG != Default:
		return 's'
	case s.Bold:
		return 'b'
	}
	switch s.FG.ANSI() {
	case Green:
		return 'g'
	case Yellow:
		return 'y'
	case Red:
		return 'R'
	case Blue:
		return 'B'
	case BrightBlack:
		return 'd'
	}
	if s.Dim {
		return 'd'
	}
	return '.'
}
