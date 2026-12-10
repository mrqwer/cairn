package tui

import (
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/view"
)

// helpLines are the help screen: every global key with what it does and,
// for / and r, the command behind it on this screen; then the keys of the
// selection and the screen with their commands (and why one cannot run).
func (m *Model) helpLines() []line {
	kw, lw := 0, 0
	for _, k := range view.GlobalKeys {
		kw, lw = max(kw, ui.Width(k.Key)), max(lw, ui.Width(k.Label))
	}
	acts := m.actions()
	for _, a := range acts {
		kw, lw = max(kw, ui.Width(a.Key)), max(lw, ui.Width(clean(a.Label)))
	}
	tab := ""
	if p := m.pane(); p.s != nil {
		tab = p.s.Tab
	}
	row := func(key, label, cmd string) line {
		return line{{ui.Pad(key, kw) + "  ", bold}, {ui.Pad(label, lw) + "  ", term.Style{}}, {cmd, m.dim()}}
	}
	out := []line{{{view.HelpTitle, bold}}}
	for _, k := range view.GlobalKeys {
		cmd := ""
		switch k.Key {
		case "/":
			cmd = view.SearchCommand(m.id())
		case "r":
			cmd = view.RefreshCommand(m.id(), tab)
		}
		out = append(out, row(k.Key, k.Label, cmd))
	}
	if len(acts) > 0 || len(m.viewKeys()) > 0 {
		out = append(out, line{}, line{{view.HelpScreenKeys, bold}})
		for _, k := range m.viewKeys() {
			out = append(out, row(k.Key, k.Label, ""))
		}
		for _, a := range acts {
			cmd := clean(a.Command())
			if a.Disabled != "" {
				cmd += "  (" + clean(a.Disabled) + ")"
			}
			out = append(out, row(clean(a.Key), clean(a.Label), cmd))
		}
	}
	return append(out, line{}, line{{view.HelpClose, m.dim()}})
}

// drawHelp draws the help screen in rows y0..y1-1.
func (m *Model) drawHelp(b *term.Buffer, y0, y1 int) {
	ls := m.helpLines()
	m.htop = min(m.htop, max(len(ls)-(y1-y0), 0))
	for i, l := range ls[m.htop:] {
		if y0+i >= y1 {
			break
		}
		putLine(b, 1, y0+i, b.W-1, l)
	}
}
