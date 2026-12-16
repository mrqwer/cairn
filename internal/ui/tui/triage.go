package tui

import (
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// The triage view (g a, :triage): the conversation list of
// view.ScreenTriage with its tabs as quick filters, Space to select
// several, the triage keys acting on the selection (else the current
// row) and the conversation preview beside or below the list.

// pickMark marks a selected row in its first cell.
const pickMark = "✓"

// triage reports the triage view on display.
func (m *Model) triage() bool { return m.id() == view.ScreenTriage }

// triageCur is the conversation of the selected triage row.
func (m *Model) triageCur() (view.HomeConv, bool) {
	p := m.panes[view.ScreenTriage]
	if p.s == nil || p.s.Triage == nil {
		return view.HomeConv{}, false
	}
	rows := m.rows(p)
	if p.sel >= len(rows) {
		return view.HomeConv{}, false
	}
	c, ok := p.s.Triage.Convs[rows[p.sel].ID]
	return c, ok
}

// triageTargets are what the triage keys act on: the selected
// conversations (on any tab; newest first), else the current one. A
// selected one still listed is taken as it is now.
func (m *Model) triageTargets() []view.HomeConv {
	p := m.panes[view.ScreenTriage]
	var out []view.HomeConv
	for id, c := range m.picked {
		if p.s != nil && p.s.Triage != nil {
			if now, ok := p.s.Triage.Convs[id]; ok {
				c = now
			}
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b view.HomeConv) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(out) == 0 {
		if c, ok := m.triageCur(); ok {
			out = append(out, c)
		}
	}
	return out
}

// triageActions are the actions of the triage keys now.
func (m *Model) triageActions() []view.Action {
	cur, ok := m.triageCur()
	if !ok {
		return nil
	}
	return view.TriageActions(cur, m.triageTargets())
}

// togglePick is Space: the current row in or out of the selection, then
// the next row.
func (m *Model) togglePick() Effect {
	c, ok := m.triageCur()
	if !ok {
		m.footer, m.warn = view.NoConversation, true
		return Effect{}
	}
	if _, ok := m.picked[c.ID]; ok {
		delete(m.picked, c.ID)
	} else {
		m.picked[c.ID] = c
	}
	return m.withTail(m.move(1))
}

// openMove is m: the palette lists the projects (and none) to move the
// targets to; Enter runs the move.
func (m *Model) openMove(a view.Action) {
	p := m.panes[view.ScreenTriage]
	var ps []string
	if p.s != nil && p.s.Triage != nil {
		ps = p.s.Triage.Projects
	}
	var es []palEntry
	for _, id := range append(append([]string(nil), ps...), "") {
		act := view.MoveTo(a, id)
		label := view.MoveTitle + " · " + id
		if id == "" {
			label = view.MoveTitle + " · " + view.MoveNone
		}
		es = append(es, palEntry{label: label, right: act.Command(), act: &act})
	}
	m.pal, m.psel, m.input, m.mode = es, 0, "", modePalette
}

// triageRows marks the selected rows in their first cell.
func (m *Model) triageRows(rows []view.Row) []view.Row {
	if len(m.picked) == 0 {
		return rows
	}
	out := make([]view.Row, len(rows))
	for i, r := range rows {
		if _, ok := m.picked[r.ID]; ok && len(r.Cells) > 0 {
			r.Cells = append([]string{pickMark + r.Cells[0]}, r.Cells[1:]...)
		}
		out[i] = r
	}
	return out
}

// triageObject is how a question about a names the targets its command
// acts on (all of them when it names none).
func (m *Model) triageObject(a view.Action) string {
	ts := m.triageTargets()
	var named []view.HomeConv
	for _, c := range ts {
		if slices.Contains(a.Argv, c.ID) {
			named = append(named, c)
		}
	}
	if len(named) == 0 {
		named = ts
	}
	if len(named) == 0 {
		return ""
	}
	return view.ConvsObject(named)
}

// triageFooter are the triage keys of the footer with their short words,
// most needed first (a narrow footer drops from the end): the keys of
// acts, Space when there is a row, x when something is selected.
func (m *Model) triageFooter(acts []view.Action) []line {
	has := map[string]bool{"Space": len(acts) > 0, "x": len(m.picked) > 0}
	for _, a := range acts {
		if a.Disabled == "" {
			has[a.Key] = true
		}
	}
	if _, ok := view.GoAction(acts); ok {
		has["Enter"] = true
	}
	var es []line
	for _, k := range view.TriageShort {
		if has[k.Key] {
			es = append(es, line{{k.Key, bold}, {" " + k.Label, m.th.muted}})
		}
	}
	return es
}

// clearPicks is x (and Esc with nothing else to clear): the selection
// goes.
func (m *Model) clearPicks() Effect {
	clear(m.picked)
	return Effect{}
}

// drawTriage draws the list and, when the preview is on, the selected
// conversation's preview: on the right from splitAt columns, else below.
func (m *Model) drawTriage(b *term.Buffer, y0, y1 int) {
	p := m.pane()
	if p.s == nil { // not loaded yet: say so, as every screen does
		m.drawBody(b, y0, y1)
		return
	}
	c, ok := m.triageCur()
	if !m.previewOn() || !ok {
		m.drawList(b, 0, b.W-1, y0, y1)
		return
	}
	if b.W >= splitAt {
		lx1 := (b.W - 1) * 60 / 100
		m.drawList(b, 0, lx1, y0, y1)
		for y := y0; y < y1; y++ {
			b.Put(lx1, y, "│", m.th.border)
		}
		m.drawConvPreview(b, c, lx1+2, b.W-1, y0, y1, false)
		return
	}
	split := y0 + max((y1-y0)*55/100, 3)
	m.drawList(b, 0, b.W-1, y0, split)
	m.drawConvPreview(b, c, 1, b.W-1, split, y1, true)
}
