package term

import (
	"strconv"
	"strings"
)

// Diff returns the bytes that turn a terminal showing prev into next. Only
// rows that differ are redrawn, each from its first column; every row is
// redrawn when prev is nil or the sizes differ. Styles use SGR parameters
// from {0,1,2,4,7,30–37,39,40–47,49,90–97,100–107} only, and with color
// false from {0,1,2,4,7}. Each redrawn row starts and ends with SGR 0. A
// control rune found in a cell is drawn as a space.
func Diff(prev, next *Buffer, color bool) []byte {
	mode := NoColor
	if color {
		mode = ANSIColor
	}
	return DiffMode(prev, next, mode)
}

// ColorMode is how colours are written: none, the 16 ANSI colours (a
// truecolor value as its fallback) or truecolor.
type ColorMode int

// Colour modes.
const (
	NoColor ColorMode = iota
	ANSIColor
	TrueColor
)

// DetectTrueColor reports a terminal that says it draws 24-bit colour
// (COLORTERM truecolor or 24bit).
func DetectTrueColor(getenv func(string) string) bool {
	switch strings.ToLower(getenv("COLORTERM")) {
	case "truecolor", "24bit":
		return true
	}
	return false
}

// DiffMode is Diff with colours written as mode says: in TrueColor mode a
// truecolor value is written as SGR 38;2 / 48;2, else as its fallback.
func DiffMode(prev, next *Buffer, mode ColorMode) []byte {
	full := prev == nil || prev.W != next.W || prev.H != next.H
	var sb strings.Builder
	if full {
		sb.WriteString("\x1b[0m\x1b[H\x1b[2J")
	}
	for y := 0; y < next.H; y++ {
		row := next.Cells[y*next.W : (y+1)*next.W]
		if !full && rowEqual(row, prev.Cells[y*prev.W:(y+1)*prev.W]) {
			continue
		}
		sb.WriteString("\x1b[")
		sb.WriteString(strconv.Itoa(y + 1))
		sb.WriteString(";1H\x1b[0m")
		cur := Style{}
		for _, c := range row {
			if c.Width == 0 {
				continue
			}
			if c.Style != cur {
				sb.WriteString(sgr(c.Style, mode))
				cur = c.Style
			}
			r := c.Rune
			if isControl(r) {
				r = ' '
			}
			sb.WriteRune(r)
			for _, m := range c.Comb {
				if !isControl(m) {
					sb.WriteRune(m)
				}
			}
		}
		sb.WriteString("\x1b[0m")
	}
	return []byte(sb.String())
}

func rowEqual(a, b []Cell) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// sgr returns the escape that sets s from a reset state.
func sgr(s Style, mode ColorMode) string {
	ps := []string{"0"}
	if s.Bold {
		ps = append(ps, "1")
	}
	if s.Dim {
		ps = append(ps, "2")
	}
	if s.Underline {
		ps = append(ps, "4")
	}
	if s.Reverse {
		ps = append(ps, "7")
	}
	if mode != NoColor {
		if p := colorParam(s.FG, 30, 90, "38", mode); p != "" {
			ps = append(ps, p)
		}
		if p := colorParam(s.BG, 40, 100, "48", mode); p != "" {
			ps = append(ps, p)
		}
	}
	return "\x1b[" + strings.Join(ps, ";") + "m"
}

// colorParam maps c to its SGR parameter from the normal and bright bases
// (a truecolor value in TrueColor mode: ext;2;r;g;b); Default is left out
// because SGR 0 already selects it.
func colorParam(c Color, normal, bright int, ext string, mode ColorMode) string {
	if c.IsRGB() && mode == TrueColor {
		h := c.Hex()
		return ext + ";2;" + strconv.Itoa(int(h>>16)) + ";" + strconv.Itoa(int(h>>8&0xff)) + ";" + strconv.Itoa(int(h&0xff))
	}
	c = c.ANSI()
	switch {
	case c >= Black && c <= White:
		return strconv.Itoa(normal + int(c-Black))
	case c >= BrightBlack && c <= BrightWhite:
		return strconv.Itoa(bright + int(c-BrightBlack))
	}
	return ""
}
