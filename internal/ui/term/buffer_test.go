package term

import (
	"strings"
	"testing"
)

func TestBufferDropsControls(t *testing.T) {
	b := NewBuffer(10, 1)
	n := b.Put(0, 0, "a\x1b[2Jb\u009bc", Style{})
	if n != 6 {
		t.Errorf("columns = %d, want 6", n)
	}
	if got := b.Text(); got != "a[2Jbc    " {
		t.Errorf("text %q", got)
	}
	for _, c := range b.Cells {
		if c.Rune < 0x20 || (c.Rune >= 0x7f && c.Rune <= 0x9f) {
			t.Errorf("control cell %U", c.Rune)
		}
	}
}

func TestBufferWideAtEdge(t *testing.T) {
	b := NewBuffer(5, 2)
	if n := b.Put(0, 0, "ab語", Style{}); n != 4 {
		t.Errorf("columns %d", n)
	}
	if n := b.Put(0, 1, "abcd語", Style{}); n != 5 {
		t.Errorf("columns at edge %d", n)
	}
	if got := b.Text(); got != "ab語 \nabcd " {
		t.Errorf("text %q", got)
	}
	if c := b.Cells[2]; c.Rune != '語' || c.Width != 2 {
		t.Errorf("wide cell %+v", c)
	}
	if c := b.Cells[3]; c.Width != 0 {
		t.Errorf("continuation cell %+v", c)
	}
}

func TestBufferWideNeverSplit(t *testing.T) {
	b := NewBuffer(6, 1)
	b.Put(0, 0, "語語語", Style{})
	b.Put(1, 0, "x", Style{}) // lands on the right half of the first wide rune
	b.Put(4, 0, "y", Style{}) // lands on the left half of the third
	if got := b.Text(); got != " x語y " {
		t.Errorf("text %q", got)
	}
	for x, c := range b.Cells {
		if c.Width == 0 && (x == 0 || b.Cells[x-1].Width != 2) {
			t.Errorf("orphan continuation at %d", x)
		}
		if c.Width == 2 && (x+1 >= b.W || b.Cells[x+1].Width != 0) {
			t.Errorf("wide cell without continuation at %d", x)
		}
	}
}

func TestBufferZeroWidthAttach(t *testing.T) {
	b := NewBuffer(8, 1)
	// e + combining acute, a ZWJ family (one wide cell), a flag pair (one wide cell).
	n := b.Put(0, 0, "é|👨‍👩‍👧|🇰🇿", Style{})
	if n != 7 {
		t.Errorf("columns %d, want 7", n)
	}
	// The mark stays with its base; the other zero-width runes are dropped,
	// so the terminal draws exactly the columns ui.Width counted.
	if got := b.Text(); got != "e\u0301|👨|🇰 " {
		t.Errorf("text %q", got)
	}
	if c := b.Cells[0]; c.Rune != 'e' || c.Comb != "\u0301" || c.Width != 1 {
		t.Errorf("combining cell %+v", c)
	}
	// A pile of marks is bounded.
	b.Put(0, 0, "a"+strings.Repeat("\u0301", 50), Style{})
	if c := b.Cells[0]; len([]rune(c.Comb)) != maxComb {
		t.Errorf("marks kept %d", len([]rune(c.Comb)))
	}
}

func TestBufferStyleLayerAndFill(t *testing.T) {
	b := NewBuffer(8, 2)
	b.Put(0, 0, "a", Style{Bold: true})
	b.Put(1, 0, "b", Style{Reverse: true})
	b.Put(2, 0, "c", Style{FG: Green})
	b.Put(3, 0, "d", Style{FG: Yellow})
	b.Put(4, 0, "e", Style{FG: Red})
	b.Put(5, 0, "f", Style{FG: Blue})
	b.Put(6, 0, "g", Style{Dim: true})
	b.Fill(1, 1, 3, 5, Style{Reverse: true})
	want := "brgyRBd.\n.rrr...."
	if got := b.StyleLayer(); got != want {
		t.Errorf("style layer\n%s\nwant\n%s", got, want)
	}
	if got := strings.Split(b.Text(), "\n")[1]; got != "        " {
		t.Errorf("filled row %q", got)
	}
}

func TestBufferOutOfBounds(t *testing.T) {
	b := NewBuffer(3, 1)
	if n := b.Put(0, 5, "abc", Style{}); n != 0 {
		t.Errorf("off-screen row used %d", n)
	}
	if n := b.Put(-1, 0, "abcd", Style{}); n != 3 {
		t.Errorf("negative x used %d", n)
	}
	if n := b.Put(-5, 0, "ab", Style{}); n != 0 {
		t.Errorf("all left of the buffer used %d", n)
	}
	if got := b.Text(); got != "bcd" {
		t.Errorf("text %q", got)
	}
}
