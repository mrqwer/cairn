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
				sb.WriteString(sgr(c.Style, color))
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
func sgr(s Style, color bool) string {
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
	if color {
		if p := colorParam(s.FG, 30, 90); p != "" {
			ps = append(ps, p)
		}
		if p := colorParam(s.BG, 40, 100); p != "" {
			ps = append(ps, p)
		}
	}
	return "\x1b[" + strings.Join(ps, ";") + "m"
}

// colorParam maps c to its SGR parameter from the normal and bright bases;
// Default is left out because SGR 0 already selects it.
func colorParam(c Color, normal, bright int) string {
	switch {
	case c >= Black && c <= White:
		return strconv.Itoa(normal + int(c-Black))
	case c >= BrightBlack && c <= BrightWhite:
		return strconv.Itoa(bright + int(c-BrightBlack))
	}
	return ""
}
