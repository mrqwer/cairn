package tui

import (
	"slices"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// Key handles one key press with the shared key map (spec ux-v2 §4) and
// returns what the event loop must do. It never blocks and never reads
// the source.
func (m *Model) Key(k term.Key) Effect {
	e := m.key(k)
	if id := m.dwell(); id != "" && e.Seen == "" {
		e.Seen = id
	}
	return e
}

func (m *Model) key(k term.Key) Effect {
	m.touched = true
	m.footer, m.warn = "", false
	if k.Code == term.KeyCtrlC {
		return m.ctrlC()
	}
	esc := m.esc
	m.esc = false
	switch m.mode {
	case modeFilter:
		return m.withTail(m.filterKey(k))
	case modeHelp:
		return m.helpKey(k)
	case modeQuit:
		return m.quitKey(k)
	case modeForm:
		return m.formKey(k)
	case modePalette:
		return m.paletteKey(k)
	case modeConfirm:
		return m.confirmKey(k)
	}
	if m.prefix != 0 {
		pre := m.prefix
		m.prefix = 0
		return m.withTail(m.prefixKey(pre, k))
	}
	switch k.Code {
	case term.KeyTab:
		return m.tab(1)
	case term.KeyBacktab:
		return m.tab(-1)
	case term.KeyDown, term.KeyCtrlN:
		return m.withTail(m.move(1))
	case term.KeyUp:
		return m.withTail(m.move(-1))
	case term.KeyHome:
		return m.withTail(m.move(-1 << 30))
	case term.KeyEnd:
		return m.withTail(m.move(1 << 30))
	case term.KeyPgDn:
		return m.withTail(m.pageBy(1))
	case term.KeyPgUp:
		return m.withTail(m.pageBy(-1))
	case term.KeyCtrlD:
		return m.withTail(m.move(max(m.listH/2, 1)))
	case term.KeyCtrlU:
		return m.withTail(m.move(-max(m.listH/2, 1)))
	case term.KeyRight:
		return m.withTail(m.expand())
	case term.KeyLeft:
		return m.collapse()
	case term.KeyEnter:
		return m.enterKey()
	case term.KeyEsc:
		return m.escKey(esc)
	case term.KeyCtrlSlash:
		m.togglePreview()
		return m.withTail(Effect{})
	case term.KeyCtrlP:
		m.openPalette()
	case term.KeyCtrlL:
		return m.refresh()
	case term.KeyPaste:
		m.startFilter(k.Paste)
		return m.withTail(Effect{})
	case term.KeyRune:
		if k.Alt {
			return Effect{}
		}
		return m.runeKey(k.Rune)
	}
	return Effect{}
}

// withTail is e with the preview's transcript load when one is due.
func (m *Model) withTail(e Effect) Effect {
	e.Loads = append(e.Loads, m.tailReq()...)
	return e
}

func (m *Model) runeKey(r rune) Effect {
	switch r {
	case 'q':
		return m.back(true)
	case 'j':
		return m.withTail(m.move(1))
	case 'k':
		return m.withTail(m.move(-1))
	case 'g', 'n':
		m.prefix = r
	case 'G':
		return m.withTail(m.move(1 << 30))
	case 'J':
		m.scroll(1)
	case 'K':
		m.scroll(-1)
	case 'l':
		return m.withTail(m.expand())
	case 'h':
		return m.collapse()
	case '/':
		m.startFilter("")
	case ':':
		m.openPalette()
	case '?':
		m.mode, m.input, m.htop = modeHelp, "", 0
	case 'L':
		m.logOn = !m.logOn
	case 'N':
		return m.openNote()
	case 'e', 'r', 'a', 'd', 'X', 'D', 's', 'w', 'W':
		return m.action(string(r))
	case 'y', '!', 'R':
		if m.id() == view.ScreenHome {
			return m.action(string(r))
		}
	case 'm', 'o', 'u', '*':
		if m.triage() {
			return m.action(string(r))
		}
	case ' ':
		if m.triage() {
			return m.togglePick()
		}
	case 'x':
		if m.triage() {
			return m.clearPicks()
		}
	default:
		if string(r) == view.TOMLKey && m.projectDetail() {
			m.pane().toml = !m.pane().toml
			m.pane().dtop = 0
			return Effect{}
		}
	}
	return Effect{}
}

// prefixKey completes g (top, or a jump) or n (the tool of a new
// conversation).
func (m *Model) prefixKey(pre rune, k term.Key) Effect {
	if k.Code != term.KeyRune || k.Alt {
		return Effect{}
	}
	if pre == 'g' {
		if k.Rune == 'g' {
			return m.move(-1 << 30)
		}
		if k.Rune == 'i' {
			return m.toNeeds()
		}
		if to, ok := view.JumpTo(k.Rune); ok {
			return m.enter(to)
		}
		return Effect{}
	}
	if k.Rune == view.NewOnAccountKey {
		hp, ok := m.selProject()
		if !ok {
			m.footer, m.warn = view.NoProject, true
			return Effect{}
		}
		return m.openNewOnAccount(hp)
	}
	tool := view.NewTool(k.Rune, m.o.Tools)
	if tool == "" {
		m.footer, m.warn = view.PrefixN, true
		return Effect{}
	}
	hp, ok := m.selProject()
	if !ok {
		m.footer, m.warn = view.NoProject, true
		return Effect{}
	}
	return m.goThere(view.NewConvAction(hp.ID, tool))
}

// goThere runs a; one that brings the client to a conversation (resume,
// a new one: the command switches the tmux client) ends the UI in a popup
// once its job succeeded. Full screen the UI keeps running and the job's
// end refreshes it. Outside tmux a resume execs in this terminal instead
// (view.ResumeHereAction). Keys and the palette both come here.
func (m *Model) goThere(a view.Action) Effect {
	if m.o.NoTmux && a.ID == view.ActionResume {
		if c, ok := m.curConv(); ok && slices.Contains(a.Argv, c.ID) {
			a = view.ResumeHereAction(c)
		}
	}
	eff := m.run(a)
	m.goQuit = m.o.Popup && eff.Run != nil && eff.Run.Mode == view.ModeRun && bringsClient(a)
	return eff
}

// bringsClient reports an action whose command switches the tmux client
// to a conversation.
func bringsClient(a view.Action) bool {
	return a.ID == view.ActionNewConv || a.ID == view.ActionResume
}

// prefixHint is the footer while g or n waits for its second key; the
// jumps of modules that are off are left out (spec v3 §13 #3).
func prefixHint(r rune, mods modules.Set) string {
	if r != 'g' {
		return view.PrefixN
	}
	h := view.PrefixG
	for m, jump := range map[string]string{modules.Knowledge: " · k knowledge", modules.Host: " · o host"} {
		if !mods.On(m) {
			h = strings.Replace(h, jump, "", 1)
		}
	}
	return h
}

// startFilter opens the filter line with text typed so far.
func (m *Model) startFilter(text string) {
	p := m.pane()
	m.mode = modeFilter
	if m.id() == view.ScreenKnowledge && p.filter == "" {
		p.filter = p.p.Query
	}
	p.filter += safeTitle(text)
	p.sel, p.top = 0, 0
	m.filterSel()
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

// filterKey edits the filter as it is typed (fuzzy, live): Enter leaves
// the line and goes there (on Knowledge it runs knowledge find), the
// arrows move, Esc clears it and leaves filter mode (letters are keys
// again; a second Esc closes).
func (m *Model) filterKey(k term.Key) Effect {
	p := m.pane()
	switch k.Code {
	case term.KeyEsc:
		m.mode = modeNormal
		m.esc = true
		if p.filter == "" && p.p.Query == "" {
			return Effect{}
		}
		p.filter, p.sel, p.top = "", 0, 0
		if m.id() == view.ScreenKnowledge && p.p.Query != "" {
			p.p.Query = ""
			return m.reload(m.id())
		}
	case term.KeyEnter:
		m.mode = modeNormal
		if m.triage() { // the filter stays: Space selects in it, a second Enter goes
			return Effect{}
		}
		if m.id() == view.ScreenKnowledge {
			text := strings.TrimSpace(p.filter)
			p.filter = ""
			p.p.Query, p.p.ID, p.detail, p.sel, p.top = text, "", false, 0, 0
			return m.reload(m.id())
		}
		return m.enterKey()
	case term.KeyDown, term.KeyCtrlN:
		return m.move(1)
	case term.KeyUp, term.KeyCtrlP:
		return m.move(-1)
	case term.KeyBackspace:
		if rs := []rune(p.filter); len(rs) > 0 {
			p.filter = string(rs[:len(rs)-1])
			m.filterSel()
		}
	case term.KeyPaste:
		p.filter += safeTitle(k.Paste)
		m.filterSel()
	case term.KeyRune:
		if !k.Alt {
			p.filter += safeTitle(string(k.Rune))
			m.filterSel()
		}
	}
	return Effect{}
}

// helpKey searches the help (typed text filters its lines); Esc, Enter or
// ? close it.
func (m *Model) helpKey(k term.Key) Effect {
	switch k.Code {
	case term.KeyEsc, term.KeyEnter:
		m.mode, m.htop, m.input = modeNormal, 0, ""
	case term.KeyDown, term.KeyCtrlN:
		m.htop++
	case term.KeyUp, term.KeyCtrlP:
		m.htop = max(m.htop-1, 0)
	case term.KeyBackspace:
		if rs := []rune(m.input); len(rs) > 0 {
			m.input = string(rs[:len(rs)-1])
		}
	case term.KeyRune:
		if k.Rune == '?' && m.input == "" {
			m.mode, m.htop = modeNormal, 0
			return Effect{}
		}
		if !k.Alt {
			m.input += safeTitle(string(k.Rune))
			m.htop = 0
		}
	}
	return Effect{}
}

// togglePreview is Ctrl-/: the preview (home) or the detail beside the
// list (admin screens) on or off.
func (m *Model) togglePreview() {
	on := m.previewOn()
	if m.id() != view.ScreenHome {
		on = m.preview >= 0
	}
	if on {
		m.preview = -1
	} else {
		m.preview = 1
	}
}

// refresh is Ctrl-L: reload the screen now (with its on-demand loads).
func (m *Model) refresh() Effect {
	p := m.pane()
	p.p.Fetch = onDemand(m.id(), p.p.Tab)
	if m.id() == view.ScreenHome {
		clear(m.tails)
		clear(m.tailErr)
		clear(m.tailStamp)
	}
	return m.withTail(m.reload(m.id()))
}

// expand is l / →: on home the project's tree, elsewhere the detail.
func (m *Model) expand() Effect {
	if m.id() == view.ScreenHome {
		return m.homeToggle(true)
	}
	return m.openDetail()
}

// collapse is h / ←: on home the project's tree, elsewhere back.
func (m *Model) collapse() Effect {
	if m.id() == view.ScreenHome {
		return m.homeToggle(false)
	}
	p := m.pane()
	if p.detail {
		return m.back(false)
	}
	return Effect{}
}

// enterKey is Enter: go there. On home the project opens (the client
// switches and a popup closes) or the conversation resumes; on an admin
// screen the row's go action runs, else its detail opens.
func (m *Model) enterKey() Effect {
	if m.id() == view.ScreenHome {
		it, ok := m.homeSel()
		if !ok {
			return Effect{}
		}
		if it.kind == itemSection {
			return Effect{}
		}
		if it.kind == itemGroup || it.kind == itemOther {
			return m.homeToggle(!m.expanded[m.keyOf(it).project])
		}
		if hp, ok := m.projOf(it); ok && it.kind == itemProject && hp.Implicit {
			return m.homeToggle(!m.expanded[hp.ID]) // nothing to go to: Enter opens its conversations
		}
		if hp, ok := m.projOf(it); ok && it.kind == itemProject && hp.State.Word == view.WordInvalid {
			return Effect{}
		}
		if a, ok := view.GoAction(m.homeActions()); ok {
			return m.goThere(a)
		}
		return Effect{}
	}
	if a, ok := view.GoAction(m.actions()); ok && !m.detailOpen() {
		return m.goThere(a)
	}
	return m.openDetail()
}

// escKey is Esc: clear the filter (a second Esc closes), close the detail,
// or go back to home; on home with nothing to clear it quits.
func (m *Model) escKey(bool) Effect {
	p := m.pane()
	if m.triage() && p.filter == "" && len(m.picked) > 0 {
		return m.clearPicks()
	}
	if p.filter != "" || p.p.Query != "" {
		eff := m.back(false)
		m.esc = true
		return eff
	}
	return m.back(false)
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
	if m.id() == view.ScreenHome {
		items := m.homeItems()
		homeFix(p, items, 1) // where the cursor really is
		old := p.sel
		p.sel = min(max(p.sel+d, 0), max(len(items)-1, 0))
		dir := 1
		if d < 0 {
			dir = -1
		}
		homeFix(p, items, dir) // over a section's title
		if p.sel != old {
			p.dtop = 0
		}
		return Effect{}
	}
	if m.detailOpen() && !m.split {
		m.scroll(d)
		return Effect{}
	}
	n := len(m.items(p))
	old := p.sel
	p.sel = min(max(p.sel+d, 0), max(n-1, 0))
	if m.triage() && p.sel != old {
		p.dtop = 0 // another conversation's preview starts at its end
	}
	if p.s != nil && p.s.More && !p.pending && n > 0 && p.sel == n-1 && d > 0 {
		p.p.More++ // the end of the list loads the next page
		return m.reload(m.id())
	}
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

// scroll scrolls the detail by d lines; a conversation's preview, which
// shows the end of its transcript, scrolls up from there (dtop counts
// the lines below).
func (m *Model) scroll(d int) {
	p := m.pane()
	if _, ok := m.selConv(); ok {
		p.dtop = max(p.dtop-d, 0)
		return
	}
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
			return m.enter(to)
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

// back is q (quit true) or Esc: close the detail, clear the filter or
// search (Esc only), else leave the admin screen for home; on home q and
// an Esc with nothing to clear quit.
func (m *Model) back(quit bool) Effect {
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
	case !quit && p.filter != "":
		p.filter, p.sel, p.top = "", 0, 0
		return Effect{}
	case !quit && p.p.Query != "":
		p.p.Query, p.sel, p.top = "", 0, 0
		return m.reload(m.id())
	case m.id() != view.ScreenHome:
		return m.enter(view.ScreenHome)
	}
	return m.quit()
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
	if m.triage() { // its ID is the current project, not a detail
		p.sel, p.top, p.dtop = 0, 0, 0
		p.s = nil
		return m.reload(m.id())
	}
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
	if m.id() == view.ScreenHome {
		return m.homeActions()
	}
	if m.triage() {
		return m.triageActions()
	}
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

// action is a key of the shared map that names a verb (e, d, a, r): the
// selection's action that carries it runs (run); without one the footer
// says what the key needs.
func (m *Model) action(key string) Effect {
	for _, a := range m.actions() {
		if a.Key == key {
			return m.run(a)
		}
	}
	switch key {
	case "u":
		m.footer, m.warn = view.NothingArchived, true
		if _, ok := m.triageCur(); !ok {
			m.footer = view.NoConversation
		}
	case "r", "a", "d", "m", "o", "*", "y", "!", "R", "X", "D":
		m.footer, m.warn = view.NoConversation, true
	case "e", "s", "w", "W":
		m.footer, m.warn = view.NoProject, true
	}
	return Effect{}
}

// run runs a from a key, Enter or the palette: a disabled one says why
// (footer and log); without a runner (U1) it shows the command and runs
// nothing (Rulings); one that changes things in the background asks y/N
// first; else it runs (runAction).
func (m *Model) run(a view.Action) Effect {
	m.goQuit = false // only goThere sets it, for the job it starts
	if a.Disabled != "" {
		m.footer, m.warn = ui.SafeLine(a.Disabled), true
		m.note(m.footer)
		return Effect{}
	}
	if m.o.Runner == nil {
		m.show(a.Command())
		return Effect{}
	}
	if (a.ID == view.ActionApprove || a.ID == view.ActionDeny) && a.Preview != nil {
		// SetPrompt asks y/N with the command it printed, if this read is
		// still the latest and the cursor still on its conversation.
		c, _ := m.curConv()
		if m.promptBusy[a.Argv[len(a.Argv)-1]] {
			m.footer, m.warn = view.ReadingAsk, false
			return Effect{} // one read at a time per conversation
		}
		m.promptBusy[a.Argv[len(a.Argv)-1]] = true
		m.promptSeq++
		m.promptConv = c.ID
		m.footer, m.warn = view.ReadingAsk, false
		return Effect{Prompt: &a, PromptSeq: m.promptSeq}
	}
	if a.ID == view.ActionReply {
		m.form = &form{title: view.FormReply, act: a, arg: true, fields: []field{{label: view.FieldReply, text: true}}}
		m.mode = modeForm
		c, _ := m.curConv()
		return Effect{Seen: c.ID} // answering it reads it
	}
	if m.job == nil && view.Confirms(a) && (!view.FormFirst(a.ID) || !needsForm(a)) {
		m.confirm, m.confirmObj, m.mode, m.confirmAt = &a, m.confirmObject(a), modeConfirm, time.Time{}
		return Effect{}
	}
	return m.runAction(a)
}

// confirmKey answers the y/N question: y runs the action, anything else
// drops it.
func (m *Model) confirmKey(k term.Key) Effect {
	prompt := !m.confirmAt.IsZero()
	if prompt && m.o.Now().Sub(m.confirmAt) < typeahead {
		return Effect{} // typed before the question was seen
	}
	a := m.confirm
	m.confirm, m.mode, m.confirmAt = nil, modeNormal, time.Time{}
	switch {
	case a == nil || k.Code != term.KeyRune:
	case prompt && k.Rune == 'Y': // only Shift+y answers a prompt: a held y never does
		return m.runAction(*a)
	case !prompt && (k.Rune == 'y' || k.Rune == 'Y'):
		return m.runAction(*a)
	}
	if prompt {
		m.footer, m.warn = view.PromptCancelled, false
	}
	return Effect{}
}

// typeahead is how long after a prompt's y/N opens keys are dropped: the
// answer needs a key pressed once the question is on screen.
const typeahead = 400 * time.Millisecond

// confirmObject is how the y/N question before a names what it acts on:
// the selected conversation (label, tool, project) or project, or an
// admin row's first cell, when a's command names it; else "".
func (m *Model) confirmObject(a view.Action) string {
	names := func(id string) bool { return id != "" && slices.Contains(a.Argv, id) }
	if m.triage() {
		return m.triageObject(a)
	}
	if m.id() == view.ScreenHome {
		it, ok := m.homeSel()
		if !ok {
			return ""
		}
		if it.kind == itemConv && names(it.c.ID) {
			return view.ConvObject(it.c)
		}
		if hp, ok := m.projOf(it); ok && names(hp.ID) {
			return hp.ID
		}
		return ""
	}
	p := m.pane()
	if items := m.items(p); p.sel < len(items) && names(items[p.sel].ID) {
		return m.selObject()
	}
	return ""
}

// openNote is N: the selected project's DevLog note in the editor.
func (m *Model) openNote() Effect {
	hp, ok := m.selProject()
	switch {
	case !ok:
		m.footer, m.warn = view.NoProject, true
	case hp.Note == nil:
		m.footer, m.warn = view.NoNote, true
	default:
		m.note("$ " + ui.SafeLine(view.QuoteArgv(append(editorWords(), hp.Note.Path))))
		return Effect{Edit: hp.Note.Path}
	}
	return Effect{}
}

// show puts cmd in the footer and the log as the command a key shows.
func (m *Model) show(cmd string) {
	line := view.ShowPrefix + ui.SafeLine(cmd)
	m.footer = line
	m.note(line)
}

// rows are the screen's rows that pass the filter (any case, on the id,
// cells and sub line).
func (m *Model) rows(p *pane) []view.Row {
	if p.s == nil {
		return nil
	}
	if p.s.ID == view.ScreenTriage {
		return m.triageRows(filtered(p.s.Rows, p.filter))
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
	if strings.TrimSpace(f) == "" {
		return rows
	}
	var out []view.Row
	for _, r := range rows {
		hay := r.ID + "\x00" + strings.Join(r.Cells, "\x00") + "\x00" + r.Sub
		if fuzzy(hay, f) {
			out = append(out, r)
		}
	}
	return out
}
