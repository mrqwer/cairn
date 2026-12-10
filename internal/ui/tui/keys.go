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
	if k.Code == term.KeyCtrlC {
		return m.ctrlC()
	}
	switch m.mode {
	case modeFilter:
		return m.filterKey(k)
	case modeHelp:
		return m.helpKey(k)
	case modeQuit:
		return m.quitKey(k)
	case modeForm:
		return m.formKey(k)
	}
	switch k.Code {
	case term.KeyTab:
		return m.enter((m.cur + 1) % len(view.Screens))
	case term.KeyBacktab:
		return m.enter((m.cur + len(view.Screens) - 1) % len(view.Screens))
	case term.KeyDown:
		return m.move(1)
	case term.KeyUp:
		return m.move(-1)
	case term.KeyHome:
		return m.move(-1 << 30)
	case term.KeyEnd:
		return m.move(1 << 30)
	case term.KeyPgDn:
		return m.pageBy(1)
	case term.KeyPgUp:
		return m.pageBy(-1)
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
		return m.quit()
	case 'j':
		return m.move(1)
	case 'k':
		return m.move(-1)
	case 'g':
		return m.move(-1 << 30)
	case 'G':
		return m.move(1 << 30)
	case 'J':
		m.scroll(1)
	case 'K':
		m.scroll(-1)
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
		if string(r) == view.TOMLKey && m.projectDetail() {
			m.pane().toml = !m.pane().toml
			m.pane().dtop = 0
			return Effect{}
		}
		return m.action(string(r))
	}
	return Effect{}
}

// viewKeys are the keys that change what the screen shows, not actions:
// t on a project's detail.
func (m *Model) viewKeys() []view.KeyHelp {
	if !m.projectDetail() {
		return nil
	}
	if m.pane().toml {
		return []view.KeyHelp{{Key: view.TOMLKey, Label: view.TOMLHideLabel}}
	}
	return []view.KeyHelp{{Key: view.TOMLKey, Label: view.TOMLShowLabel}}
}

// projectDetail reports whether a project's detail is open (t toggles its
// TOML there).
func (m *Model) projectDetail() bool {
	p := m.pane()
	return m.id() == view.ScreenWorkspaces && p.detail && p.p.ID != ""
}

// filterKey edits the filter line: Enter sets it (on Knowledge it runs
// knowledge find), Esc leaves it as it was.
func (m *Model) filterKey(k term.Key) Effect {
	switch k.Code {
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
		m.input += safeTitle(k.Paste)
	case term.KeyRune:
		if !k.Alt {
			m.input += safeTitle(string(k.Rune))
		}
	}
	return Effect{}
}

func (m *Model) helpKey(k term.Key) Effect {
	switch {
	case k.Code == term.KeyRune && k.Rune == 'q':
		m.mode, m.htop = modeNormal, 0
		return m.quit()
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

// move moves the selection by d rows; with the detail beside the list it
// follows the new row. A detail that replaces the list scrolls instead.
func (m *Model) move(d int) Effect {
	p := m.pane()
	if m.detailOpen() && !m.split {
		m.scroll(d)
		return Effect{}
	}
	n := len(m.items(p))
	old := p.sel
	p.sel = min(max(p.sel+d, 0), max(n-1, 0))
	if p.sel == old || !p.detail || !m.split || p.s == nil || p.p.ID == "" || p.sel >= len(m.rows(p)) {
		return Effect{}
	}
	if !hasRowDetail(m.id(), p.s.Tab) || m.id() == view.ScreenDoctor {
		return Effect{}
	}
	p.p.ID, p.dtop = m.rows(p)[p.sel].ID, 0
	if m.id() == view.ScreenWorkspaces {
		p.p.Tab = ""
	}
	return m.reload(m.id())
}

// scroll scrolls the detail by d lines.
func (m *Model) scroll(d int) {
	p := m.pane()
	p.dtop = max(p.dtop+d, 0)
}

// pageBy pages the detail when one is drawn, else the list.
func (m *Model) pageBy(dir int) Effect {
	if m.split || m.detailOpen() {
		m.scroll(dir * max(m.detH-1, 1))
		return Effect{}
	}
	return m.move(dir * max(m.listH-1, 1))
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

// action is an action key: a disabled one says why (footer and log); without a runner (U1)
// it shows the command in the footer and the log and runs nothing
// (Rulings), else it runs (runAction). With more rows to load, n loads
// them.
func (m *Model) action(key string) Effect {
	for _, a := range m.actions() {
		if a.Key != key {
			continue
		}
		if a.Disabled != "" {
			m.footer, m.warn = ui.SafeLine(a.Disabled), true
			m.log.Add(m.footer)
			return Effect{}
		}
		if m.o.Runner == nil {
			m.show(a.Command())
			return Effect{}
		}
		return m.runAction(a)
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
