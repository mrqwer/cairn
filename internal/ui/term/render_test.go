package term

import (
	"regexp"
	"strings"
	"testing"
)

var sgrRe = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

func sgrParams(t *testing.T, out []byte) []string {
	t.Helper()
	var ps []string
	for _, m := range sgrRe.FindAllStringSubmatch(string(out), -1) {
		ps = append(ps, strings.Split(m[1], ";")...)
	}
	return ps
}

func TestDiffOnlyChangedRows(t *testing.T) {
	a := NewBuffer(10, 3)
	a.Put(0, 0, "one", Style{})
	a.Put(0, 1, "two", Style{})
	a.Put(0, 2, "three", Style{})
	full := string(Diff(nil, a, true))
	for _, w := range []string{"\x1b[1;1H", "\x1b[2;1H", "\x1b[3;1H", "one", "two", "three"} {
		if !strings.Contains(full, w) {
			t.Errorf("full frame lacks %q", w)
		}
	}
	b := a.Clone()
	b.Put(0, 1, "TWO", Style{})
	d := string(Diff(a, b, true))
	if !strings.Contains(d, "\x1b[2;1H") || !strings.Contains(d, "TWO") {
		t.Errorf("diff misses changed row: %q", d)
	}
	if strings.Contains(d, "\x1b[1;1H") || strings.Contains(d, "\x1b[3;1H") || strings.Contains(d, "one") {
		t.Errorf("diff redraws unchanged rows: %q", d)
	}
	if got := Diff(b, b.Clone(), true); len(got) != 0 {
		t.Errorf("identical frames produce %q", got)
	}
	c := NewBuffer(11, 3)
	if d := string(Diff(a, c, true)); !strings.Contains(d, "\x1b[3;1H") || !strings.Contains(d, "\x1b[1;1H") {
		t.Errorf("size change must redraw all rows: %q", d)
	}
}

func styledFrame() *Buffer {
	b := NewBuffer(20, 2)
	x := 0
	for i, c := range []Color{Default, Black, Red, Green, Yellow, Blue, Magenta, Cyan, White, BrightBlack, BrightRed, BrightGreen, BrightYellow, BrightBlue, BrightMagenta, BrightCyan, BrightWhite} {
		x += b.Put(x, 0, "x", Style{FG: c, BG: Color((i + 3) % 17), Bold: i%2 == 0, Dim: i%3 == 0, Underline: i%4 == 0, Reverse: i%5 == 0})
	}
	b.Put(0, 1, "語x", Style{FG: Green})
	return b
}

func TestDiffSGR16Only(t *testing.T) {
	out := Diff(nil, styledFrame(), true)
	allowed := map[string]bool{"": true}
	for _, n := range []int{0, 1, 2, 4, 7, 39, 49} {
		allowed[itoa(n)] = true
	}
	for n := 30; n <= 37; n++ {
		allowed[itoa(n)], allowed[itoa(n+10)], allowed[itoa(n+60)], allowed[itoa(n+70)] = true, true, true, true
	}
	for _, p := range sgrParams(t, out) {
		if !allowed[p] {
			t.Errorf("SGR parameter %q outside the 16-colour set", p)
		}
	}
	if strings.Contains(string(out), "38;") || strings.Contains(string(out), "48;") {
		t.Error("extended colour parameter found")
	}
	for _, w := range []string{"31", "92", "107", "40"} {
		found := false
		for _, p := range sgrParams(t, out) {
			found = found || p == w
		}
		if !found {
			t.Errorf("colour %s not emitted", w)
		}
	}
}

func TestNoColorKeepsBoldReverse(t *testing.T) {
	out := Diff(nil, styledFrame(), false)
	seen := map[string]bool{}
	for _, p := range sgrParams(t, out) {
		switch p {
		case "", "0", "1", "2", "4", "7":
			seen[p] = true
		default:
			t.Errorf("SGR parameter %q without colour", p)
		}
	}
	for _, w := range []string{"1", "7", "2", "4"} {
		if !seen[w] {
			t.Errorf("attribute %s dropped", w)
		}
	}
}

func TestDiffNeverEmitsControls(t *testing.T) {
	b := NewBuffer(4, 1)
	b.Cells[0].Rune = 0x1b // set directly, bypassing Put
	b.Cells[1].Rune = 0x9b
	out := string(Diff(nil, b, true))
	stripped := regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(out, "")
	for _, r := range stripped {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			t.Errorf("control %U in output %q", r, out)
		}
	}
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

func TestDiffTrueColor(t *testing.T) {
	b := NewBuffer(2, 1)
	sel := Style{FG: RGB(0xe0e0e0, BrightWhite), BG: RGB(0x303030, BrightBlack), Bold: true}
	b.Put(0, 0, "ab", sel)
	got := string(DiffMode(nil, b, TrueColor))
	if !strings.Contains(got, "\x1b[0;1;38;2;224;224;224;48;2;48;48;48mab") {
		t.Errorf("truecolor SGR missing: %q", got)
	}
	got = string(DiffMode(nil, b, ANSIColor))
	if !strings.Contains(got, "\x1b[0;1;97;100mab") || strings.Contains(got, "38;2") {
		t.Errorf("ANSI fallback wrong: %q", got)
	}
	got = string(DiffMode(nil, b, NoColor))
	if strings.Contains(got, "97") || strings.Contains(got, "38;2") {
		t.Errorf("colour without colour: %q", got)
	}
	if c := RGB(0x7fa7bd, Blue); !c.IsRGB() || c.Hex() != 0x7fa7bd || c.ANSI() != Blue {
		t.Errorf("RGB round trip: %x %v", c.Hex(), c.ANSI())
	}
}

func TestDetectTrueColor(t *testing.T) {
	for v, want := range map[string]bool{"truecolor": true, "24bit": true, "": false, "8bit": false} {
		if got := DetectTrueColor(func(string) string { return v }); got != want {
			t.Errorf("COLORTERM=%q: %v, want %v", v, got, want)
		}
	}
}
