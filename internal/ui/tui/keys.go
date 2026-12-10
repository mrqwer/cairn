package tui

import (
	"strings"

	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/view"
)

// Key handles one key press (spec §7 and the plan's Rulings) and returns
// what the event loop must do. It never blocks and never reads the source.
func (m *Model) Key(k term.Key) Effect {
	m.touched = true
	m.footer, m.warn = "", false
	switch m.mode {
	case modeFilter:
		return m.filterKey(k)
	case modeHelp:
		return m.helpKey(k)
	}
	switch k.Code {
	case term.KeyCtrlC:
		return Effect{Quit: true}
	case term.KeyTab:
		return m.enter((m.cur + 1) % len(view.Screens))
	case term.KeyBacktab:
		return m.enter((m.cur + len(view.Screens) - 1) % len(view.Screens))
	case term.KeyDown:
		m.move(1)
	case term.KeyUp:
		m.move(-1)
	case term.KeyHome:
		m.move(-1 << 30)
	case term.KeyEnd:
		m.move(1 << 30)
	case term.KeyPgDn:
		m.move(m.page())
	case term.KeyPgUp:
		m.move(-m.page())
	case term.KeyEnter:
		return m.openDetail()
	case term.KeyEsc:
		return m.back()
	case term.KeyRune:
		if k.Alt {
			return Effect{}
		}
		return m.runeKey(k.Rune)
	}
	return Effect{}
}

func (m *Model) runeKey(r rune) Effect {
	switch {
	case r >= '1' && r <= '8':
		return m.enter(int(r - '1'))
	}
	switch r {
	case 'q':
		return Effect{Quit: true}
	case 'j':
		m.move(1)
	case 'k':
		m.move(-1)
	case 'g':
		m.move(-1 << 30)
	case 'G':
		m.move(1 << 30)
	case 'h':
		return m.back()
	case '/':
		m.mode = modeFilter
		m.input = m.pane().filter
		if m.id() == view.ScreenKnowledge {
			m.input = m.pane().p.Query
		}
	case '?':
		m.mode = modeHelp
	case 'L':
		m.logOn = !m.logOn
	case 'r':
		p := m.pane()
		p.p.Fetch = onDemand(m.id(), p.p.Tab)
		return m.reload(m.id())
	case '[':
		return m.tab(-1)
	case ']':
		return m.tab(1)
	default:
		return m.action(string(r))
	}
	return Effect{}
}

// filterKey edits the filter line: Enter sets it (on Knowledge it runs
// knowledge find), Esc leaves it as it was.
func (m *Model) filterKey(k term.Key) Effect {
	switch k.Code {
	case term.KeyCtrlC:
		return Effect{Quit: true}
	case term.KeyEsc:
		m.mode, m.input = modeNormal, ""
	case term.KeyEnter:
		m.mode = modeNormal
		text := strings.TrimSpace(m.input)
		m.input = ""
		p := m.pane()
		if m.id() == view.ScreenKnowledge {
			p.p.Query, p.p.ID, p.detail, p.sel, p.top = text, "", false, 0, 0
			return m.reload(m.id())
		}
		p.filter, p.sel, p.top = text, 0, 0
	case term.KeyBackspace:
		if rs := []rune(m.input); len(rs) > 0 {
			m.input = string(rs[:len(rs)-1])
		}
	case term.KeyPaste:
		m.input += ui.SafeLine(k.Paste)
	case term.KeyRune:
		if !k.Alt {
			m.input += ui.SafeLine(string(k.Rune))
		}
	}
	return Effect{}
}

func (m *Model) helpKey(k term.Key) Effect {
	switch {
	case k.Code == term.KeyCtrlC, k.Code == term.KeyRune && k.Rune == 'q':
		return Effect{Quit: true}
	case k.Code == term.KeyEsc, k.Code == term.KeyEnter, k.Code == term.KeyRune && (k.Rune == '?' || k.Rune == 'h'):
		m.mode, m.htop = modeNormal, 0
	case k.Code == term.KeyDown, k.Code == term.KeyRune && k.Rune == 'j':
		m.htop++
	case k.Code == term.KeyUp, k.Code == term.KeyRune && k.Rune == 'k':
		m.htop = max(m.htop-1, 0)
	}
	return Effect{}
}

// detailOpen reports whether the current screen shows its detail in place
// of (or beside) the list and keys scroll it.
func (m *Model) detailOpen() bool {
	p := m.pane()
	return p.detail && p.s != nil
}

// move moves the selection by d rows, or scrolls an open detail.
func (m *Model) move(d int) {
	p := m.pane()
	if m.detailOpen() {
		p.dtop = max(p.dtop+d, 0)
		return
	}
	n := len(m.items(p))
	p.sel = min(max(p.sel+d, 0), max(n-1, 0))
}

// page is how far PgUp/PgDn move: the list (or detail) height of the last
// frame.
func (m *Model) page() int {
	if m.detailOpen() {
		return max(m.detH-1, 1)
	}
	return max(m.listH-1, 1)
}

// detailScreens have a detail per row; Host shows its detail always.
func hasRowDetail(id view.ScreenID, tab string) bool {
	switch id {
	case view.ScreenWorkspaces, view.ScreenKnowledge, view.ScreenConfig, view.ScreenHistory:
		return true
	case view.ScreenTasks:
		return tab == "" || tab == view.TabTasks
	}
	return false
}

// openDetail is Enter: the selected row's detail (loaded), Host's own
// detail, or on Doctor the screen that fixes the check (else its fix
// command is shown).
func (m *Model) openDetail() Effect {
	p := m.pane()
	if p.s == nil {
		return Effect{}
	}
	id := m.id()
	items := m.items(p)
	if id == view.ScreenHost {
		p.detail, p.dtop = p.s.Detail != nil, 0
		return Effect{}
	}
	if p.sel >= len(items) || p.sel >= len(m.rows(p)) {
		return Effect{} // nothing selected, or a panel row (no detail)
	}
	row := items[p.sel]
	if id == view.ScreenDoctor {
		if to, ok := view.DoctorJump(row.ID); ok {
			return m.enter(screenIndex(to))
		}
		if fix := fixOf(p.s, row.ID); fix != "" {
			m.show(fix)
		}
		return Effect{}
	}
	if !hasRowDetail(id, p.s.Tab) {
		return Effect{}
	}
	p.detail, p.dtop = true, 0
	if p.p.ID == row.ID && p.dataP.ID == row.ID {
		return Effect{}
	}
	p.p.ID = row.ID
	if id == view.ScreenWorkspaces {
		p.p.Tab = "" // the first window
	}
	return m.reload(id)
}

// fixOf is the fix command of doctor check id in s.
func fixOf(s *view.Screen, id string) string {
	for _, r := range s.Rows {
		if r.ID == id {
			if _, fix, ok := strings.Cut(r.Sub, "fix: "); ok {
				return fix
			}
		}
	}
	return ""
}

// back is Esc/h: close the detail, else clear the filter (or search).
func (m *Model) back() Effect {
	p := m.pane()
	switch {
	case p.detail:
		p.detail, p.dtop = false, 0
		if p.p.ID == "" {
			return Effect{}
		}
		p.p.ID = ""
		if m.id() == view.ScreenWorkspaces {
			p.p.Tab = ""
		}
		return m.reload(m.id())
	case p.filter != "":
		p.filter, p.sel, p.top = "", 0, 0
	case p.p.Query != "":
		p.p.Query, p.sel, p.top = "", 0, 0
		return m.reload(m.id())
	}
	return Effect{}
}

// tab moves to the previous (-1) or next tab: the window tabs of an open
// project, else the screen's tabs.
func (m *Model) tab(d int) Effect {
	p := m.pane()
	window := m.id() == view.ScreenWorkspaces
	tabs, cur := p.tabs, p.p.Tab
	if window {
		if p.s == nil || !p.detail {
			return Effect{}
		}
		tabs, cur = p.s.Tabs, p.s.Tab
	}
	if len(tabs) == 0 {
		return Effect{}
	}
	if cur == "" {
		cur = tabs[0]
	}
	i := 0
	for j, t := range tabs {
		if t == cur {
			i = j
		}
	}
	next := tabs[(i+d+len(tabs))%len(tabs)]
	if next == cur {
		return Effect{}
	}
	p.p.Tab = next
	if !window {
		p.p.ID, p.detail, p.sel, p.top, p.filter = "", false, 0, 0, ""
		p.p.Fetch = fetchOnEntry(m.id())
		p.s = nil // another list: say it loads rather than show the old one
	}
	p.dtop = 0
	return m.reload(m.id())
}

// actions are the keys offered now: the open detail's (else the selected
// row's), then the screen's own.
func (m *Model) actions() []view.Action {
	p := m.pane()
	if p.s == nil {
		return nil
	}
	var out []view.Action
	switch items := m.items(p); {
	case m.detailOpen() && p.s.Detail != nil && p.dataP.ID == p.p.ID:
		out = append(out, p.s.Detail.Actions...)
	case p.sel < len(items):
		out = append(out, items[p.sel].Actions...)
	}
	for _, a := range p.s.Actions {
		if !hasKey(out, a.Key) {
			out = append(out, a)
		}
	}
	return out
}

func hasKey(as []view.Action, key string) bool {
	for _, a := range as {
		if a.Key == key {
			return true
		}
	}
	return false
}

// action is an action key: in U1 it shows the command in the footer and
// the log and runs nothing (Rulings); a disabled one says why. With more
// rows to load, n loads them.
func (m *Model) action(key string) Effect {
	for _, a := range m.actions() {
		if a.Key != key {
			continue
		}
		if a.Disabled != "" {
			m.footer, m.warn = ui.SafeLine(a.Disabled), true
			return Effect{}
		}
		m.show(a.Command())
		return Effect{}
	}
	p := m.pane()
	if key == view.MoreKey && p.s != nil && p.s.More {
		p.p.More++
		return m.reload(m.id())
	}
	return Effect{}
}

// show puts cmd in the footer and the log as the command a key shows.
func (m *Model) show(cmd string) {
	line := view.ShowPrefix + ui.SafeLine(cmd)
	m.footer = line
	m.log.Add(line)
}

// rows are the screen's rows that pass the filter (any case, on the id,
// cells and sub line).
func (m *Model) rows(p *pane) []view.Row {
	if p.s == nil {
		return nil
	}
	return filtered(p.s.Rows, p.filter)
}

// items are the selectable rows: the list, then each panel's rows.
func (m *Model) items(p *pane) []view.Row {
	out := append([]view.Row(nil), m.rows(p)...)
	if p.s != nil {
		for _, pn := range p.s.Panels {
			out = append(out, filtered(pn.Rows, p.filter)...)
		}
	}
	return out
}

func filtered(rows []view.Row, f string) []view.Row {
	f = strings.ToLower(f)
	if f == "" {
		return rows
	}
	var out []view.Row
	for _, r := range rows {
		hay := strings.ToLower(r.ID + "\x00" + strings.Join(r.Cells, "\x00") + "\x00" + r.Sub)
		if strings.Contains(hay, f) {
			out = append(out, r)
		}
	}
	return out
}
