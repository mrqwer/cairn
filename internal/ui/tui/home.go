package tui

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/view"
)

// The home view (spec ux-v2 §3): one row per project, its first two
// conversations inline; l expands a project into its windows and all its
// conversations; the preview below shows the selection.

// item kinds of the home list.
const (
	itemProject = iota
	itemWindow
	itemConv
)

// homeItem is one line of the home list.
type homeItem struct {
	kind int
	p    int // index in Home.Projects
	win  view.HomeWindow
	c    view.HomeConv
}

// inlineConvs is how many conversations a project row shows.
const inlineConvs = 2

// home is the home data on display (nil before the first load).
func (m *Model) home() *view.Home {
	if p := m.panes[view.ScreenHome]; p.s != nil {
		return p.s.Home
	}
	return nil
}

// fuzzy reports whether every word of pat is a subsequence of hay (any
// case): fzf's default matching, words AND-ed.
func fuzzy(hay, pat string) bool {
	hay = strings.ToLower(hay)
	for _, w := range strings.Fields(strings.ToLower(pat)) {
		rs := []rune(w)
		i := 0
		for _, r := range hay {
			if i < len(rs) && r == rs[i] {
				i++
			}
		}
		if i < len(rs) {
			return false
		}
	}
	return true
}

// projectHay is what the filter matches a project row on.
func projectHay(hp view.HomeProject) string {
	parts := []string{hp.ID}
	for _, c := range hp.Convs {
		parts = append(parts, c.Label)
	}
	if hp.Note != nil {
		parts = append(parts, hp.Note.Name)
	}
	if hp.Git != nil {
		parts = append(parts, hp.Git.Branch)
	}
	return strings.Join(parts, "\x00")
}

// homeItems are the home list's lines: the projects that pass the filter
// and, under an expanded one, its windows and conversations.
func (m *Model) homeItems() []homeItem {
	h := m.home()
	if h == nil {
		return nil
	}
	f := m.panes[view.ScreenHome].filter
	var out []homeItem
	for i, hp := range h.Projects {
		if f != "" && !fuzzy(projectHay(hp), f) {
			continue
		}
		out = append(out, homeItem{kind: itemProject, p: i})
		if !m.expanded[hp.ID] {
			continue
		}
		for _, w := range hp.Windows {
			out = append(out, homeItem{kind: itemWindow, p: i, win: w})
		}
		for _, c := range hp.Convs {
			out = append(out, homeItem{kind: itemConv, p: i, c: c})
		}
	}
	return out
}

// homeSel is the selected home line.
func (m *Model) homeSel() (homeItem, bool) {
	items := m.homeItems()
	p := m.panes[view.ScreenHome]
	if p.sel < len(items) {
		return items[p.sel], true
	}
	return homeItem{}, false
}

// selProject is the project of the selection: on home its row, on the
// Workspaces screen the row's id, on a conversation its project.
func (m *Model) selProject() (view.HomeProject, bool) {
	if m.id() == view.ScreenHome {
		if it, ok := m.homeSel(); ok {
			return m.home().Projects[it.p], true
		}
		return view.HomeProject{}, false
	}
	p := m.pane()
	items := m.items(p)
	if p.sel >= len(items) || p.s == nil {
		return view.HomeProject{}, false
	}
	id := items[p.sel].ID
	if m.id() == view.ScreenTasks {
		if p.s.Tab == view.TabConversations && len(items[p.sel].Cells) > 2 {
			id = items[p.sel].Cells[2]
		} else {
			return view.HomeProject{}, false
		}
	}
	if h := m.home(); h != nil {
		for _, hp := range h.Projects {
			if hp.ID == id {
				return hp, true
			}
		}
	}
	if m.id() == view.ScreenWorkspaces || m.id() == view.ScreenTasks {
		return view.HomeProject{ID: id}, id != ""
	}
	return view.HomeProject{}, false
}

// homeActions are the actions of the home selection: a project's (go,
// edit, plan, apply), a conversation's (resume, rename, account,
// archive); a window goes to its project.
func (m *Model) homeActions() []view.Action {
	it, ok := m.homeSel()
	if !ok {
		return nil
	}
	hp := m.home().Projects[it.p]
	if it.kind == itemConv {
		return view.ConvActions(it.c)
	}
	changes := 0
	if hp.State.Tone == view.ToneWarn {
		changes = 1
	}
	return view.ProjectActions(hp.ID, changes, hp.State.Word != view.WordUnknown)
}

// homeToggle expands (open true) or collapses the selected project; on a
// child line collapse goes to its project.
func (m *Model) homeToggle(open bool) Effect {
	it, ok := m.homeSel()
	if !ok {
		return Effect{}
	}
	id := m.home().Projects[it.p].ID
	m.expanded[id] = open
	if !open {
		for i, x := range m.homeItems() {
			if x.kind == itemProject && x.p == it.p {
				m.panes[view.ScreenHome].sel = i
			}
		}
	}
	return Effect{}
}

// previewOn reports whether the preview is drawn: Ctrl-/ decides, else
// the width (on from 120 columns).
func (m *Model) previewOn() bool {
	switch m.preview {
	case 1:
		return true
	case -1:
		return false
	}
	return m.wide
}

// tailReq is the transcript load of the selected conversation's preview,
// when it is shown and not loaded yet.
func (m *Model) tailReq() []LoadReq {
	if m.id() != view.ScreenHome || !m.previewOn() {
		return nil
	}
	it, ok := m.homeSel()
	if !ok || it.kind != itemConv {
		return nil
	}
	if _, ok := m.tails[it.c.ID]; ok {
		return nil
	}
	if _, ok := m.tailErr[it.c.ID]; ok {
		return nil
	}
	m.tails[it.c.ID] = nil // asked
	return []LoadReq{{Screen: screenTail, Params: view.Params{ID: it.c.ID}}}
}

// screenTail is the pseudo screen of a conversation preview's load.
const screenTail view.ScreenID = "home:tail"

// tailLines is how many transcript lines a conversation preview shows.
const tailLines = 8

// FetchTail reads the transcript a conversation preview asked for (req
// of screenTail); like Fetch it may run beside the model.
func (m *Model) FetchTail(ctx context.Context, req LoadReq) (t view.TailJSON, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("reading the transcript failed: %v", r)
		}
	}()
	return m.src.Transcript(ctx, req.Params.ID, tailLines)
}

// SetTail hands back a conversation preview's transcript.
func (m *Model) SetTail(id string, t view.TailJSON, err error) {
	if err != nil {
		delete(m.tails, id)
		m.tailErr[id] = view.Safe(err.Error())
		return
	}
	m.tails[id] = &t
}

// drawHome draws the home list in rows y0..y1-1 and, below it, the
// preview.
func (m *Model) drawHome(b *term.Buffer, y0, y1 int) {
	p := m.pane()
	h := m.home()
	m.wide = b.W >= splitAt
	x0, x1 := 1, b.W-1
	y := y0
	for _, pr := range m.screenProblems() {
		for _, l := range m.problemLines(pr, x1-x0) {
			if y < y1 {
				putLine(b, x0, y, x1, l)
				y++
			}
		}
	}
	if h == nil {
		m.listH = y1 - y
		if m.loading(p) {
			put(b, x0, y, x1, view.LoadingText(view.ScreenHome), m.th.muted)
		}
		return
	}
	items := m.homeItems()
	pvH := 0
	if m.previewOn() {
		pvH = max((y1-y)/3, 6)
		if y1-y-pvH < 4 {
			pvH = 0
		}
	}
	listEnd := y1 - pvH
	switch {
	case len(h.Projects) == 0 && p.s.Empty != "":
		for _, w := range ui.Wrap(clean(p.s.Empty), x1-x0) {
			if y < listEnd {
				put(b, x0, y, x1, w, term.Style{})
				y++
			}
		}
	case len(items) == 0:
		put(b, x0, y, x1, view.NothingMatches, m.th.muted)
		y++
	}
	idW, noteW := 0, 0
	for _, it := range items {
		hp := h.Projects[it.p]
		idW = max(idW, ui.Width(hp.ID))
		if hp.Note != nil {
			noteW = max(noteW, ui.Width(hp.Note.Name)+2)
		}
	}
	idW, noteW = min(idW, 20), min(noteW, 24)
	if b.W < 100 {
		noteW = 0
	}
	n := listEnd - y
	m.listH = max(n, 1)
	p.sel = min(p.sel, max(len(items)-1, 0))
	if p.sel < p.top {
		p.top = p.sel
	}
	if n > 0 && p.sel >= p.top+n {
		p.top = p.sel - n + 1
	}
	p.top = max(min(p.top, len(items)-n), 0)
	for i := p.top; i < len(items) && y < listEnd; i++ {
		sel := i == p.sel
		l := m.homeLine(h, items[i], idW, noteW, x1-x0-2)
		m.drawRow(b, x0, x1, y, l, sel)
		y++
	}
	if pvH > 0 {
		m.drawHomePreview(b, x0, x1, listEnd, y1)
	}
}

// homeLine is one home line laid out to w columns (after the gutter).
func (m *Model) homeLine(h *view.Home, it homeItem, idW, noteW, w int) line {
	hp := h.Projects[it.p]
	now := m.o.Now()
	switch it.kind {
	case itemWindow:
		st, word := m.th.muted, view.WordMissing
		if it.win.Live {
			st, word = m.tone(view.ToneOK), "running"
		}
		return line{{"    ▫ " + ui.Pad(clean(it.win.Key), 16) + "  ", term.Style{}}, {word, st}}
	case itemConv:
		g, tone := view.ConvGlyph(it.c.State)
		lw := max(w-6-2-8-2-10-2-4, 10)
		return line{{"    ", term.Style{}}, {g + " ", m.tone(tone)}, {ui.Pad(ui.Truncate(clean(it.c.Label), lw), lw) + "  ", term.Style{}},
			{ui.Pad(clean(it.c.Tool), 8) + "  ", m.th.muted}, {ui.Pad(clean(it.c.State), 10) + "  ", m.tone(tone)},
			{view.ShortAge(now.Sub(it.c.At)), m.th.muted}}
	}
	mark := "▸ "
	if m.expanded[hp.ID] {
		mark = "▾ "
	}
	head := line{{mark, m.th.muted}, {ui.Pad(ui.Truncate(clean(hp.ID), idW), idW) + "  ", m.th.strong},
		{ui.Pad(itoa(hp.Live)+"/"+itoa(hp.Total), 5) + " ", m.windowsStyle(hp)}}
	var right line
	if hp.Git != nil {
		br := clean(hp.Git.Branch)
		if hp.Git.Dirty() {
			br += "*"
		}
		right = append(right, seg{ui.Pad(ui.Truncate(br, 14), 14), m.th.muted})
	} else {
		right = append(right, seg{ui.Pad("", 14), term.Style{}})
	}
	if noteW > 0 {
		nt := ""
		if hp.Note != nil {
			nt = "↗ " + clean(hp.Note.Name)
		}
		right = append(right, seg{"  " + ui.Pad(ui.Truncate(nt, noteW), noteW), m.tone(view.ToneInfo)})
	}
	convW := w - width(head) - width(right) - gap
	var mid line
	if len(hp.Convs) == 0 {
		mid = line{{"—", m.th.muted}}
	}
	for i, c := range hp.Convs {
		if i >= inlineConvs {
			break
		}
		g, tone := view.ConvGlyph(c.State)
		if i > 0 {
			mid = append(mid, seg{"   ", term.Style{}})
		}
		mid = append(mid, seg{g + " ", m.tone(tone)}, seg{clean(c.Label) + " ", term.Style{}}, seg{view.ShortAge(now.Sub(c.At)), m.th.muted})
	}
	if extra := len(hp.Convs) - inlineConvs; extra > 0 {
		mid = append(mid, seg{"  +" + itoa(extra), m.th.muted})
	}
	if convW < 8 {
		mid, convW = nil, 0
	}
	return append(append(append(head, fit(mid, max(convW, 0))...), seg{strings.Repeat(" ", gap), term.Style{}}), right...)
}

// windowsStyle is the windows count's style: missing session crit, some
// windows down warn.
func (m *Model) windowsStyle(hp view.HomeProject) term.Style {
	switch {
	case !hp.Running:
		return m.tone(view.ToneCrit)
	case hp.Live < hp.Total:
		return m.tone(view.ToneWarn)
	}
	return m.th.muted
}

// drawHomePreview draws the preview of the selection in rows y0..y1-1
// under a rule naming its key.
func (m *Model) drawHomePreview(b *term.Buffer, x0, x1, y0, y1 int) {
	title := " preview (ctrl-/) "
	rw := x1 - x0 - ui.Width(title)
	b.Put(x0, y0, strings.Repeat("─", max(rw-3, 0))+title+"───", m.th.border)
	it, ok := m.homeSel()
	if !ok {
		return
	}
	ls := m.previewLines(it, x1-x0)
	m.detH = max(y1-y0-1, 1)
	p := m.pane()
	p.dtop = min(p.dtop, max(len(ls)-m.detH, 0))
	for i, l := range ls[min(p.dtop, len(ls)):] {
		if y0+1+i >= y1 {
			break
		}
		putLine(b, x0, y0+1+i, x1, l)
	}
}

// previewLines are the preview of it: a project's cockpit callouts, git
// short status and last conversation; a conversation's last transcript
// lines.
func (m *Model) previewLines(it homeItem, w int) []line {
	hp := m.home().Projects[it.p]
	now := m.o.Now()
	var out []line
	label := func(k string) seg { return seg{k + "  ", m.th.muted} }
	if it.kind == itemConv {
		c := it.c
		g, tone := view.ConvGlyph(c.State)
		out = append(out, line{{g + " ", m.tone(tone)}, {clean(c.Label), m.th.strong},
			{"  " + clean(c.Tool) + " · " + clean(c.State) + " · " + view.ShortAge(now.Sub(c.At)) + " ago", m.th.muted}})
		switch t, asked := m.tails[c.ID]; {
		case m.tailErr[c.ID] != "":
			out = append(out, line{{m.tailErr[c.ID], m.tone(view.ToneWarn)}})
		case !asked || t == nil:
			out = append(out, line{{view.LoadingText(view.ScreenTasks), m.th.muted}})
		case len(t.Lines) == 0:
			out = append(out, line{{"no messages yet", m.th.muted}})
		default:
			ls := t.Lines[max(len(t.Lines)-tailLines, 0):]
			for _, tl := range ls {
				out = append(out, line{{ui.Pad(ui.Truncate(clean(tl.Role), 10), 11), m.th.muted}, {ui.Truncate(clean(tl.Text), w-11), term.Style{}}})
			}
		}
		return out
	}
	if n := hp.Note; n != nil {
		if len(n.Now) > 0 {
			for i, t := range n.Now {
				k := label(view.CalloutNow + ":")
				if i > 0 {
					k.text = strings.Repeat(" ", ui.Width(k.text))
				}
				out = append(out, line{k, {clean(t), term.Style{}}})
			}
		}
		for i, t := range n.Next {
			k := label(view.CalloutNext + ":")
			if i > 0 {
				k.text = strings.Repeat(" ", ui.Width(k.text))
			}
			out = append(out, line{k, {clean(t), term.Style{}}})
		}
		if len(n.Now) == 0 && len(n.Next) == 0 {
			out = append(out, line{label("note:"), {"no Сейчас / Следующий шаг callouts", m.th.muted}})
		}
	} else if m.home().Extras {
		out = append(out, line{label("note:"), {"none in the DevLog registry", m.th.muted}})
	}
	if g := hp.Git; g != nil {
		st := "clean"
		if g.Dirty() {
			st = ui.Plural(g.Changed, "file changed", "files changed")
		}
		out = append(out, line{label("git:"), {clean(g.Branch) + " · " + st, term.Style{}}})
		for _, gl := range g.Lines {
			out = append(out, line{{"      " + clean(gl), m.th.muted}})
		}
	}
	if len(hp.Convs) > 0 {
		last := hp.Convs[0]
		for _, c := range hp.Convs {
			if c.At.After(last.At) {
				last = c
			}
		}
		out = append(out, line{label("last conversation:"), {"\"" + clean(last.Label) + "\"", term.Style{}},
			{" " + view.ShortAge(now.Sub(last.At)) + " ago", m.th.muted}})
	}
	out = append(out, line{label("state:"), {clean(hp.State.Word), m.tone(hp.State.Tone)}, {"  " + clean(hp.Root), m.th.muted}})
	return out
}

// isMapKey reports a printable key the shared map binds (else it starts
// the filter).
func isMapKey(r rune) bool { return strings.ContainsRune(view.MapKeys, r) }

// printable reports a rune that can start the filter.
func printable(r rune) bool { return unicode.IsPrint(r) && r != ' ' }
