package tui

import (
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace/layout"
)

// Pane boxes (spec §5.2): a window's split tree drawn with box-drawing
// characters, each pane labelled with its title, command, and live state
// with its restart policy.
const (
	labelRows   = 3  // title, command, state
	minPaneCols = 10 // narrower panes fall back to the pane list
	maxBoxRows  = 24
)

// need is the inner size tree n needs for every pane to show its labels.
func need(n *layout.Node) (w, h int) {
	if n.Split == "" {
		return minPaneCols, labelRows
	}
	wa, ha := need(n.A)
	wb, hb := need(n.B)
	if n.Split == "h" {
		return wa + 1 + wb, max(ha, hb)
	}
	return max(wa, wb), ha + 1 + hb
}

// boxChars by the directions a border cell joins: up 1, down 2, left 4,
// right 8.
var boxChars = map[int]string{
	1: "│", 2: "│", 3: "│", 4: "─", 8: "─", 12: "─",
	10: "┌", 6: "┐", 9: "└", 5: "┘", 11: "├", 7: "┤", 14: "┬", 13: "┴", 15: "┼",
}

// boxes draws pl at width w, or nil when the panes do not fit (the pane
// list is shown instead).
func (m *Model) boxes(pl *view.PaneLayout, w int) []line {
	if pl.Tree == nil || w < minPaneCols+2 {
		return nil
	}
	nw, nh := need(pl.Tree)
	if nw > w-2 {
		return nil
	}
	// The smallest height (up to twice the need) where every pane shows
	// all its labels; ratios may leave a pane short, which then shows fewer.
	ih := nh
	for h := nh; h <= min(2*nh, maxBoxRows); h++ {
		ok := true
		for _, r := range layout.Geometry(pl.Tree, w-2, h) {
			ok = ok && r.H >= labelRows
		}
		if ok {
			ih = h
			break
		}
	}
	iw := w - 2
	if layout.Check(pl.Tree, iw, ih) != nil {
		return nil
	}
	rects := layout.Geometry(pl.Tree, iw, ih)
	W, H := iw+2, ih+2
	owner := make([][]int, H) // pane index+1 of an inner cell, 0 for a border
	for y := range owner {
		owner[y] = make([]int, W)
	}
	for i, r := range rects {
		if r.W < minPaneCols || r.Pane < 1 || r.Pane > len(pl.Panes) {
			return nil
		}
		for y := r.Y; y < r.Y+r.H; y++ {
			for x := r.X; x < r.X+r.W; x++ {
				owner[y+1][x+1] = i + 1
			}
		}
	}
	border := func(x, y int) bool { return x >= 0 && y >= 0 && x < W && y < H && owner[y][x] == 0 }
	out := make([]line, 0, H)
	for y := range H {
		var l line
		for x := 0; x < W; {
			if border(x, y) {
				mask := 0
				for bit, d := range [][2]int{{0, -1}, {0, 1}, {-1, 0}, {1, 0}} {
					if border(x+d[0], y+d[1]) {
						mask |= 1 << bit
					}
				}
				l = append(l, seg{boxChars[mask], m.dim()})
				x++
				continue
			}
			r := rects[owner[y][x]-1]
			l = append(l, fit(m.paneLabel(pl.Panes[r.Pane-1], y-1-r.Y), r.W)...)
			x += r.W
		}
		out = append(out, l)
	}
	return out
}

// paneLabel is row i of pane b's box: title, command, then its state and
// restart policy.
func (m *Model) paneLabel(b view.PaneBox, i int) line {
	switch i {
	case 0:
		return line{{" " + clean(b.Title), bold}}
	case 1:
		return line{{" " + clean(b.Run), m.dim()}}
	case 2:
		return line{{" " + clean(b.State.Word), m.tone(b.State.Tone)}, {" · " + clean(b.RestartText()), m.dim()}}
	}
	return nil
}
