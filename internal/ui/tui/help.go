package tui

import (
	"strings"

	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// helpLines are the help screen: the shared key map, then the keys of the
// selection and the screen with their commands (and why one cannot run),
// the lines that match the typed search only.
func (m *Model) helpLines() []line {
	kw, lw := 0, 0
	for _, k := range view.KeyMap {
		kw, lw = max(kw, ui.Width(k.Key)), max(lw, ui.Width(k.Label))
	}
	var acts []view.Action
	for _, a := range m.actions() {
		if a.Key != "" {
			acts = append(acts, a)
		}
	}
	aw := 0 // the screen's keys: their labels, then their commands
	for _, a := range acts {
		kw, aw = max(kw, ui.Width(a.Key)), max(aw, ui.Width(clean(a.Label)))
	}
	for _, k := range m.viewKeys() {
		aw = max(aw, ui.Width(k.Label))
	}
	lw = min(lw, 68)
	keep := func(parts ...string) bool {
		hay := ""
		for _, p := range parts {
			hay += p + "\x00"
		}
		return fuzzy(hay, m.input)
	}
	row := func(key, label, cmd string, w int) line {
		return line{{ui.Pad(key, kw) + "  ", bold}, {ui.Pad(ui.Truncate(label, w), w) + "  ", term.Style{}}, {cmd, m.dim()}}
	}
	out := []line{{{"? ", m.tone(view.ToneInfo)}, {clean(m.input), bold}, {" ", term.Style{Reverse: true}}, {"  " + view.HelpKeys, m.dim()}},
		{}, {{view.HelpTitle, bold}}}
	for _, k := range view.KeyMap {
		if keep(k.Key, k.Label) {
			out = append(out, row(k.Key, k.Label, "", lw))
		}
	}
	var own []line
	for _, k := range m.viewKeys() {
		if keep(k.Key, k.Label) {
			own = append(own, row(k.Key, k.Label, "", aw))
		}
	}
	for _, a := range acts {
		cmd := clean(a.Command())
		if a.Disabled != "" {
			cmd += "  (" + clean(a.Disabled) + ")"
		}
		if keep(a.Key, a.Label, cmd) {
			own = append(own, row(clean(a.Key), strings.ToLower(clean(a.Label)), cmd, aw))
		}
	}
	if len(own) > 0 {
		out = append(append(out, line{}, line{{view.HelpScreenKeys, bold}}), own...)
	}
	return out
}

// drawHelp draws the help screen in rows y0..y1-1.
func (m *Model) drawHelp(b *term.Buffer, y0, y1 int) {
	ls := m.helpLines()
	m.htop = min(m.htop, max(len(ls)-(y1-y0), 0))
	putLine(b, 1, y0, b.W-1, ls[0])
	for i, l := range ls[1+m.htop:] {
		if y0+1+i >= y1 {
			break
		}
		putLine(b, 1, y0+1+i, b.W-1, l)
	}
}
