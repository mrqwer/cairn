package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// The home view (spec ux-v2 §3): one row per project, its first two
// conversations inline; l expands a project into its windows and all its
// conversations; the preview below shows the selection.

// item kinds of the home list.
const (
	itemProject = iota
	itemWindow
	itemConv
	itemGroup   // the unassigned conversations' row
	itemOther   // the implicit projects' row (other repos), when declared ones exist
	itemSection // a section's title line (Needs you, Working)
)

// Home's sections above the projects (homeItem.sect).
const (
	sectNone = iota
	sectNeed
	sectWork
)

// homeItem is one line of the home list. p is the index in homeRows,
// -1 for the unassigned group and its conversations and the other repos'
// row.
type homeItem struct {
	kind     int
	p        int
	win      view.HomeWindow
	c        view.HomeConv
	viaLabel bool // a filter matched the row only through these conversations
	sect     int  // the section a title or conversation line belongs to (sectNone: a project's)
}

// homeKey is what a home line is: its kind, its project and the
// conversation id or window key. The selection is kept by it across
// refreshes and re-sorts (an index would move to another item).
type homeKey struct {
	kind      int
	project   string
	child     string
	hasParent bool
}

// unassignedKey is the expand key of the unassigned group (no project id
// can be it).
const unassignedKey = "\x00unassigned"

// otherKey is the expand key of the other repos' group.
const otherKey = "\x00other"

// sectKeys are the keys of the sections' lines (no project id can be one).
var sectKeys = [...]string{sectNeed: "\x00need", sectWork: "\x00work"}

// sectionItems are the Needs you and Working sections (spec v3 §3.3):
// each a title line (never selected: homeFix) and its conversations, left
// out when empty, while a filter is typed and in the picker (both look for
// projects).
func sectionItems(h *view.Home) []homeItem {
	var out []homeItem
	for _, s := range []struct {
		sect int
		cs   []view.HomeConv
	}{{sectNeed, h.NeedsYou}, {sectWork, h.WorkingNow}} {
		if len(s.cs) == 0 {
			continue
		}
		out = append(out, homeItem{kind: itemSection, p: -1, sect: s.sect})
		for _, c := range s.cs {
			out = append(out, homeItem{kind: itemConv, p: -1, c: c, sect: s.sect})
		}
	}
	return out
}

// notesOn reports whether the notes (DevLog) module is on: off, home
// says nothing of DevLog notes or dailies. nil Modules is every module.
func (m *Model) notesOn() bool { return m.o.Modules == nil || m.o.Modules.On(modules.Notes) }

// nested reports whether row p is an implicit project shown inside the
// other repos' group (declared projects exist).
func nested(h *view.Home, p int) bool { return len(h.Projects) > 0 && p >= len(h.Projects) }

// homeRows are the declared projects, then the implicit ones.
func homeRows(h *view.Home) []view.HomeProject {
	return append(slices.Clip(h.Projects), h.Implicit...)
}

// inlineConvs is how many conversations a project row shows; inlineLabel
// caps each one's label.
const (
	inlineConvs = 2
	inlineLabel = 24
	// convCol is the conversations column of a project row: two inline
	// conversations (glyph, label, age) and "+N".
	convCol = 2*(2+inlineLabel+1+3) + 3 + 4
	// treeLabel is the label column of an expanded project's lines.
	treeLabel = 36
)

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

// Filter ranks (lower is better), fzf-style: every query word must match
// inside one field (never across fields); a row's rank is the sum of its
// words' best ranks.
const (
	rankIDPrefix = iota // the project id starts with the word
	rankIDSub           // the id holds it
	rankIDFuzzy         // the id holds its letters in order
	rankNote            // the DevLog note's name or the git branch
	rankLabel           // a conversation's label (rows matched only so list those conversations)
	rankNone
)

// wordRank is the best rank of one (lower-case) query word on project hp.
func wordRank(hp view.HomeProject, w string) int {
	id := strings.ToLower(hp.ID)
	switch {
	case strings.HasPrefix(id, w):
		return rankIDPrefix
	case strings.Contains(id, w):
		return rankIDSub
	case fuzzy(id, w):
		return rankIDFuzzy
	}
	if hp.Note != nil && fuzzy(hp.Note.Name, w) || hp.Git != nil && fuzzy(hp.Git.Branch, w) {
		return rankNote
	}
	return rankNone
}

// projectRank is hp's rank for the words ws (false: some word matches no
// field of the project itself).
func projectRank(hp view.HomeProject, ws []string) (int, bool) {
	sum := 0
	for _, w := range ws {
		r := wordRank(hp, w)
		if r == rankNone {
			return 0, false
		}
		sum += r
	}
	return sum, true
}

// labelMatches are the conversations of cs whose label holds every word
// (all inside that one label).
func labelMatches(cs []view.HomeConv, ws []string) []view.HomeConv {
	var out []view.HomeConv
	for _, c := range cs {
		if fuzzy(c.Label, strings.Join(ws, " ")) {
			out = append(out, c)
		}
	}
	return out
}

// mixedMatches are the conversations of hp a query matches when not all
// its words match the project: the words that match the project's
// fields count as such ("jobwatch djinni": the project, then a
// conversation of it), the rest must all be in one label; when that finds
// none, every word must be in the label. rank is the row's rank.
func mixedMatches(hp view.HomeProject, ws []string) ([]view.HomeConv, int) {
	sum := 0
	var rest []string
	for _, w := range ws {
		if r := wordRank(hp, w); r != rankNone {
			sum += r
		} else {
			rest = append(rest, w)
		}
	}
	if len(rest) < len(ws) {
		if cs := labelMatches(hp.Convs, rest); len(cs) > 0 {
			return cs, sum + rankLabel*len(rest)
		}
	}
	return labelMatches(hp.Convs, ws), rankLabel * len(ws)
}

// homeItems are the home list's lines: the projects and, under an
// expanded one, its windows and conversations; last the unassigned
// conversations' row (collapsed until l). With a filter the projects that
// match come best first (projectRank); a project or the unassigned row
// that matches only through conversation labels lists just those
// conversations under it.
func (m *Model) homeItems() []homeItem {
	h := m.home()
	if h == nil {
		return nil
	}
	ws := strings.Fields(strings.ToLower(m.panes[view.ScreenHome].filter))
	type ranked struct {
		rank  int
		items []homeItem
	}
	rowsOf := func(hps []view.HomeProject, off int) []ranked {
		var rows []ranked
		for j, hp := range hps {
			i := off + j
			r, ok := projectRank(hp, ws)
			if ok || len(ws) == 0 {
				its := []homeItem{{kind: itemProject, p: i}}
				if m.expanded[hp.ID] {
					for _, w := range hp.Windows {
						its = append(its, homeItem{kind: itemWindow, p: i, win: w})
					}
					for _, c := range hp.Convs {
						its = append(its, homeItem{kind: itemConv, p: i, c: c})
					}
				}
				rows = append(rows, ranked{r, its})
				continue
			}
			cs, rank := mixedMatches(hp, ws)
			if len(cs) == 0 {
				continue
			}
			its := []homeItem{{kind: itemProject, p: i, viaLabel: true}}
			for _, c := range cs {
				its = append(its, homeItem{kind: itemConv, p: i, c: c})
			}
			rows = append(rows, ranked{rank, its})
		}
		slices.SortStableFunc(rows, func(a, b ranked) int { return a.rank - b.rank })
		return rows
	}
	var out []homeItem
	if len(ws) == 0 && !m.o.Pick {
		out = sectionItems(h)
	}
	for _, r := range rowsOf(h.Projects, 0) {
		out = append(out, r.items...)
	}
	// The implicit projects: under the other repos' row (collapsed until
	// l, open while a filter matches some) once a declared one exists.
	implicit := rowsOf(h.Implicit, len(h.Projects))
	if len(h.Projects) > 0 && len(implicit) > 0 {
		out = append(out, homeItem{kind: itemOther, p: -1, viaLabel: len(ws) > 0})
		if len(ws) == 0 && !m.expanded[otherKey] {
			implicit = nil
		}
	}
	for _, r := range implicit {
		out = append(out, r.items...)
	}
	if len(h.Unassigned) == 0 {
		return out
	}
	cs, via := h.Unassigned, false
	if len(ws) > 0 {
		if cs, via = labelMatches(h.Unassigned, ws), true; len(cs) == 0 {
			return out
		}
	}
	out = append(out, homeItem{kind: itemGroup, p: -1, viaLabel: via})
	if via || m.expanded[unassignedKey] {
		for _, c := range cs {
			out = append(out, homeItem{kind: itemConv, p: -1, c: c})
		}
	}
	return out
}

// filterSel puts the home cursor on the best match after the filter
// changed: the first line, or the first conversation under it when that
// row matched only through its conversations' labels.
func (m *Model) filterSel() {
	p := m.pane()
	p.sel, p.top = 0, 0
	if m.id() != view.ScreenHome {
		return
	}
	if items := m.homeItems(); len(items) > 1 && items[0].viaLabel {
		p.sel = 1
	}
}

// projOf is the project of a home line (false for the unassigned ones
// and the other repos' row).
func (m *Model) projOf(it homeItem) (view.HomeProject, bool) {
	h := m.home()
	if h == nil || it.p < 0 || it.p >= len(h.Projects)+len(h.Implicit) {
		return view.HomeProject{}, false
	}
	return homeRows(h)[it.p], true
}

// keyOf is the identity of a home line.
func (m *Model) keyOf(it homeItem) homeKey {
	k := homeKey{kind: it.kind, project: unassignedKey}
	if it.kind == itemOther {
		k.project = otherKey
	}
	if it.sect != sectNone {
		k.project = sectKeys[it.sect]
	}
	if hp, ok := m.projOf(it); ok {
		k.project = hp.ID
	}
	switch it.kind {
	case itemWindow:
		k.child, k.hasParent = it.win.Key, true
	case itemConv:
		k.child, k.hasParent = it.c.ID, true
	}
	return k
}

// homeSel is the selected home line.
func (m *Model) homeSel() (homeItem, bool) {
	items := m.homeItems()
	p := m.panes[view.ScreenHome]
	homeFix(p, items, 1)
	if p.sel < len(items) {
		return items[p.sel], true
	}
	return homeItem{}, false
}

// homeFix keeps the home selection off section titles: it moves from a
// title in direction dir (±1), and the other way when there is no row
// there.
func homeFix(p *pane, items []homeItem, dir int) {
	p.sel = min(max(p.sel, 0), max(len(items)-1, 0))
	for _, d := range []int{dir, -dir} {
		for i := p.sel; i >= 0 && i < len(items); i += d {
			if items[i].kind != itemSection {
				p.sel = i
				return
			}
		}
	}
}

// homeSelect moves the home selection to the line k (else, for a window
// or conversation that is gone, to its project's row or the group's).
func (m *Model) homeSelect(k homeKey) {
	p := m.panes[view.ScreenHome]
	items := m.homeItems()
	parent := -1
	for i, it := range items {
		x := m.keyOf(it)
		if x == k {
			p.sel = i
			return
		}
		if k.hasParent && x.project == k.project && (x.kind == itemProject || x.kind == itemGroup || x.kind == itemOther || x.kind == itemSection) {
			parent = i
		}
	}
	if parent >= 0 {
		p.sel = parent
	}
	p.sel = min(p.sel, max(len(items)-1, 0))
}

// selProject is the project of the selection: on home its row (a
// section row's conversation's declared project), on the
// Workspaces screen the row's id, on a conversation its project.
func (m *Model) selProject() (view.HomeProject, bool) {
	if m.id() == view.ScreenHome {
		it, ok := m.homeSel()
		if hp, ok := m.projOf(it); ok && !hp.Implicit {
			return hp, true
		}
		if h := m.home(); ok && it.sect != sectNone && it.kind == itemConv && h != nil {
			for _, hp := range h.Projects { // a section row: its conversation's project
				if hp.ID == it.c.Project {
					return hp, true
				}
			}
		}
		return view.HomeProject{}, false
	}
	if m.triage() {
		c, ok := m.triageCur()
		if !ok || c.Project == "" {
			return view.HomeProject{}, false
		}
		if h := m.home(); h != nil {
			for _, hp := range h.Projects {
				if hp.ID == c.Project {
					return hp, true
				}
			}
		}
		return view.HomeProject{ID: c.Project}, true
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
// edit, plan, apply), an implicit project's (promote), a conversation's
// (resume, rename, account, archive); a window goes to its project; the
// group rows have none.
func (m *Model) homeActions() []view.Action {
	it, ok := m.homeSel()
	if !ok {
		return nil
	}
	if it.kind == itemConv {
		return append(view.ConvActions(it.c), view.AnswerActions(it.c)...)
	}
	hp, ok := m.projOf(it)
	if !ok {
		return nil
	}
	if hp.Implicit {
		return []view.Action{view.PromoteAction(hp.Root)}
	}
	return view.ProjectActions(hp.ID, hp.Rev, hp.Changes, hp.State.Word != view.WordUnknown)
}

// homeToggle expands (open true) or collapses the selected project or
// the unassigned group; on a child line collapse goes to its parent.
func (m *Model) homeToggle(open bool) Effect {
	it, ok := m.homeSel()
	if !ok || it.sect != sectNone { // the sections are always open
		return Effect{}
	}
	k := m.keyOf(it)
	m.expanded[k.project] = open
	if !open && k.hasParent {
		kind := itemProject
		if it.p < 0 {
			kind = itemGroup
		}
		if k.project == otherKey {
			kind = itemOther
		}
		m.homeSelect(homeKey{kind: kind, project: k.project})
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

// SetSize tells the model the terminal's size before a frame, so a key
// pressed before the first frame (Ctrl-/) knows the width.
func (m *Model) SetSize(w, _ int) { m.wide = w >= splitAt }

// selConv is the selected conversation of the home preview (shown).
func (m *Model) selConv() (view.HomeConv, bool) {
	if m.triage() && m.previewOn() {
		return m.triageCur()
	}
	if m.id() != view.ScreenHome || !m.previewOn() {
		return view.HomeConv{}, false
	}
	it, ok := m.homeSel()
	if !ok || it.kind != itemConv {
		return view.HomeConv{}, false
	}
	return it.c, true
}

// curConv is the conversation the cursor is on: home's line or the
// triage view's current row.
func (m *Model) curConv() (view.HomeConv, bool) {
	if m.triage() {
		return m.triageCur()
	}
	if it, ok := m.homeSel(); ok && m.id() == view.ScreenHome && it.kind == itemConv {
		return it.c, true
	}
	return view.HomeConv{}, false
}

// tailReq is the transcript load of the selected conversation's preview,
// when it is shown and not loaded yet. The loop waits tailSettle before
// it reads (TailWanted), so moving over a list reads only where the
// cursor stops.
func (m *Model) tailReq() []LoadReq {
	c, ok := m.selConv()
	if !ok {
		return nil
	}
	if _, ok := m.tails[c.ID]; ok {
		return nil
	}
	if _, ok := m.tailErr[c.ID]; ok {
		return nil
	}
	m.tails[c.ID] = nil // asked
	return []LoadReq{{Screen: screenTail, Params: view.Params{ID: c.ID}}}
}

// tailCheck is the timer's check of the selected conversation's
// transcript: reread when its size or time changed (Params.More 1 marks
// a check, Query is the stamp it was read at).
func (m *Model) tailCheck() []LoadReq {
	c, ok := m.selConv()
	if !ok || m.tails[c.ID] == nil || m.tailBusy[c.ID] || m.o.Now().Sub(m.tailAt) < tailEvery {
		return nil
	}
	m.tailAt, m.tailBusy[c.ID] = m.o.Now(), true
	return []LoadReq{{Screen: screenTail, Params: view.Params{ID: c.ID, More: 1, Query: m.tailStamp[c.ID]}}}
}

// TailWanted reports whether the preview still shows conversation id
// once a first read settled; else the ask is dropped (asked again when
// the cursor comes back).
func (m *Model) TailWanted(id string) bool {
	if c, ok := m.selConv(); ok && c.ID == id {
		return true
	}
	if t, ok := m.tails[id]; ok && t == nil {
		delete(m.tails, id)
	}
	return false
}

// screenTail is the pseudo screen of a conversation preview's load.
const screenTail view.ScreenID = "home:tail"

// Conversation preview timing: a first read waits tailSettle for the
// cursor to stop; the transcript is checked every tailEvery (the tmux
// timer) and reread only when it changed.
const (
	tailLines  = 8
	tailSettle = 150 * time.Millisecond
	tailEvery  = 2 * time.Second
)

// Tail is a conversation preview's read: the lines, the transcript's
// stamp, and Same when a check found it unchanged (nothing reread).
type Tail struct {
	T     view.TailJSON
	Stamp string
	Same  bool
}

// FetchTail reads the transcript a conversation preview asked for (req
// of screenTail); like Fetch it may run beside the model. A check (More
// 1) reads only the stamp when it did not change.
func (m *Model) FetchTail(ctx context.Context, req LoadReq) (t Tail, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("reading the transcript failed: %v", r)
		}
	}()
	stamp, err := m.src.TranscriptStamp(ctx, req.Params.ID)
	if err != nil {
		return Tail{}, err
	}
	if req.Params.More == 1 && stamp == req.Params.Query {
		return Tail{Stamp: stamp, Same: true}, nil
	}
	tl, err := m.src.Transcript(ctx, req.Params.ID, tailLines)
	return Tail{T: tl, Stamp: stamp}, err
}

// MarkSeen marks conversation id read (it leaves Needs you's finished
// turns); like Fetch it runs beside the model.
func (m *Model) MarkSeen(ctx context.Context, id string) {
	defer func() { _ = recover() }()
	_ = m.src.MarkSeen(ctx, id)
}

// seenAfter is how long a preview is on screen before it marks its
// conversation read: scrolling past a row does not.
const seenAfter = time.Second

// dwell is the unread conversation whose preview has been shown, its
// transcript loaded, for seenAfter (to mark read), else "". A turn that
// ends while the cursor stays starts the second again (its At changed).
func (m *Model) dwell() string {
	c, ok := m.selConv()
	key := c.ID + "@" + c.At.String()
	now := m.o.Now()
	switch {
	case !ok:
		m.seenID = ""
	case key != m.seenID:
		m.seenID, m.seenSince = key, now
	case c.Unread && m.seenDone != key && m.tails[c.ID] != nil && now.Sub(m.seenSince) >= seenAfter:
		m.seenDone = key
		return c.ID
	}
	return ""
}

// SetTail hands back a conversation preview's transcript.
func (m *Model) SetTail(id string, t Tail, err error) {
	delete(m.tailBusy, id)
	switch {
	case err != nil:
		delete(m.tails, id)
		m.tailErr[id] = view.Safe(err.Error())
	case t.Same:
	default:
		delete(m.tailErr, id)
		tl := t.T
		m.tails[id], m.tailStamp[id] = &tl, t.Stamp
	}
}

// drawHome draws the home list from row y0 to y1-1 and the preview: on
// the right from previewRight columns (fzf style), else right under the
// last list line down to the bottom.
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
	var head []string // what stands for an empty list
	switch {
	case len(h.Projects) == 0 && len(h.Implicit) == 0 && len(h.Unassigned) == 0 && p.s.Empty != "":
		head = ui.Wrap(clean(p.s.Empty), x1-x0)
	case len(items) == 0:
		head = []string{view.NothingMatches}
	}
	need := len(head) + len(items)
	avail := y1 - y
	lx1, listEnd := x1, y1
	pvx0, pvy0, beside := -1, -1, false
	switch {
	case !m.previewOn() || len(items) == 0: // nothing to preview
	case b.W >= previewRight:
		lx1 = (b.W - 1) * 60 / 100
		for yy := y; yy < y1; yy++ {
			b.Put(lx1, yy, "│", m.th.border)
		}
		pvx0, pvy0, beside = lx1+2, y, true
	default: // right under the last list line, down to the bottom
		rows := max(need, 1)
		if avail-rows < minPreview+1 { // a long list: the preview keeps a third
			rows = avail - max(avail/3, minPreview+1)
		}
		if rows >= 1 && avail-rows >= minPreview+1 {
			listEnd = y + rows
			pvx0, pvy0 = x0, listEnd
		}
	}
	for _, w := range head {
		if y < listEnd {
			put(b, x0, y, lx1, w, term.Style{})
			y++
		}
	}
	m.drawHomeList(b, h, items, x0, lx1, y, listEnd)
	if pvx0 >= 0 {
		m.drawHomePreview(b, pvx0, x1, pvy0, y1, !beside)
	}
}

// Home preview geometry: on the right from previewRight columns; below
// the list it keeps at least minPreview lines.
const (
	previewRight = 160
	minPreview   = 6
)

// drawHomeList draws the home lines in columns x0..x1-1, rows y..y1-1.
func (m *Model) drawHomeList(b *term.Buffer, h *view.Home, items []homeItem, x0, x1, y, y1 int) {
	p := m.pane()
	idW, noteW := 0, 0
	for _, it := range items {
		if hp, ok := m.projOf(it); ok {
			idW = max(idW, ui.Width(hp.ID))
			if hp.Note != nil {
				noteW = max(noteW, ui.Width(hp.Note.Name)+2)
			}
		}
	}
	idW, noteW = min(idW, 20), min(noteW, 24)
	if x1-x0 < 90 { // an 80-column list keeps its room for the conversations
		noteW = 0
	}
	n := y1 - y
	m.listH = max(n, 1)
	homeFix(p, items, 1)
	if p.sel < p.top {
		p.top = p.sel
	}
	if n > 0 && p.sel >= p.top+n {
		p.top = p.sel - n + 1
	}
	p.top = max(min(p.top, len(items)-n), 0)
	for i := p.top; i < len(items) && y < y1; i++ {
		l := m.homeLine(h, items[i], idW, noteW, x1-x0-2)
		m.drawRow(b, x0, x1, y, l, i == p.sel)
		y++
	}
}

// treeLine is a line under an expanded row: mark, label, then the kind
// (tool, or "window"), the state and the age in shared columns.
func (m *Model) treeLine(mark seg, label, kind, state string, st term.Style, age string, w int) line {
	lw := max(min(treeLabel, w-4-2-2-8-2-10-2-4), 10)
	return line{{"    ", term.Style{}}, mark, {ui.Pad(ui.Truncate(clean(label), lw), lw) + "  ", term.Style{}},
		{ui.Pad(clean(kind), 8) + "  ", m.th.muted}, {ui.Pad(clean(state), 10) + "  ", st}, {age, m.th.muted}}
}

// homeLine is one home line laid out to w columns (after the gutter).
func (m *Model) homeLine(h *view.Home, it homeItem, idW, noteW, w int) line {
	now := m.o.Now()
	if it.sect != sectNone {
		return m.sectLine(h, it, w)
	}
	switch it.kind {
	case itemWindow:
		st, word := m.th.muted, view.WordMissing
		if it.win.Live {
			st, word = m.tone(view.ToneOK), "running"
		}
		return m.treeLine(seg{"▫ ", m.th.muted}, it.win.Key, view.WindowKind, word, st, "", w)
	case itemConv:
		g, tone := it.c.Glyph()
		if nested(h, it.p) {
			return append(line{{"  ", term.Style{}}}, m.treeLine(seg{g + " ", m.tone(tone)}, markLabel(it.c), it.c.Tool, it.c.State, m.tone(tone), view.ShortAge(now.Sub(it.c.At)), w-2)...)
		}
		return m.treeLine(seg{g + " ", m.tone(tone)}, markLabel(it.c), it.c.Tool, it.c.State, m.tone(tone), view.ShortAge(now.Sub(it.c.At)), w)
	case itemGroup:
		mark := "▸ "
		if m.expanded[unassignedKey] {
			mark = "▾ "
		}
		return line{{mark, m.th.muted}, {view.UnassignedRow(len(h.Unassigned)), m.th.muted}}
	case itemOther:
		mark := "▸ "
		if m.expanded[otherKey] {
			mark = "▾ "
		}
		return line{{mark, m.th.muted}, {view.OtherReposRow(len(h.Implicit)), m.th.muted}}
	}
	hp := homeRows(h)[it.p]
	mark := "▸ "
	if m.expanded[hp.ID] {
		mark = "▾ "
	}
	idSt, win := m.th.strong, seg{ui.Pad(itoa(hp.Live)+"/"+itoa(hp.Total), 5) + " ", m.windowsStyle(hp)}
	if hp.Implicit { // no windows of its own: the glyph stands in the windows column
		idSt, win = term.Style{}, seg{ui.Pad(view.ImplicitGlyph, 5) + " ", m.th.muted}
	}
	if nested(h, it.p) { // a repository inside the other repos' group
		mark = "  " + mark
	}
	head := line{{mark, m.th.muted}, {ui.Pad(ui.Truncate(clean(hp.ID), idW), idW) + "  ", idSt}, win}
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
	convW := min(convCol, w-width(head)-width(right)-gap)
	var mid line
	if len(hp.Convs) == 0 {
		mid = line{{"—", m.th.muted}}
	}
	for i, c := range hp.Convs {
		if i >= inlineConvs {
			break
		}
		g, tone := c.Glyph()
		if i > 0 {
			mid = append(mid, seg{"   ", term.Style{}})
		}
		mid = append(mid, seg{g + " ", m.tone(tone)}, seg{ui.Truncate(clean(markLabel(c)), inlineLabel) + " ", term.Style{}},
			seg{view.ShortAge(now.Sub(c.At)), m.th.muted})
	}
	if extra := len(hp.Convs) - inlineConvs; extra > 0 {
		mid = append(mid, seg{"  +" + itoa(extra), m.th.muted})
	}
	if convW < 8 {
		mid, convW = nil, 0
	}
	return append(append(append(head, fit(mid, max(convW, 0))...), seg{strings.Repeat(" ", gap), term.Style{}}), right...)
}

// sectLine is a line of home's sections: a title, or a conversation as
// glyph · tool@account · project · label · what it waits on (Needs you) ·
// how long it waited, or how long ago it was active (Working).
func (m *Model) sectLine(h *view.Home, it homeItem, w int) line {
	if it.kind == itemSection {
		title, n := view.NeedsYouTitle, len(h.NeedsYou)
		if it.sect == sectWork {
			title, n = view.WorkingNowTitle, len(h.WorkingNow)
		}
		return line{{view.SectionRow(title, n), m.th.strong}}
	}
	c := it.c
	g, tone := c.Glyph()
	pr := c.Project
	if pr == "" {
		pr = view.Unassigned
	}
	colW := min(max(w/6, 10), 22) // tool@account and project grow with the width
	lw := min(treeLabel-8, max((w-2-2-2*(colW+2)-6)/2, 10))
	l := line{{"  ", term.Style{}}, {g + " ", m.tone(tone)},
		{ui.Pad(ui.Truncate(clean(view.ToolAt(c)), colW), colW) + "  ", m.th.muted},
		{ui.Pad(ui.Truncate(clean(pr), colW), colW) + "  ", m.th.muted},
		{ui.Pad(ui.Truncate(clean(markLabel(c)), lw), lw) + "  ", term.Style{}}}
	// Working rows show the context use here (spec v3 §8.4).
	what, st := "", m.th.muted
	if it.sect == sectWork {
		what = view.CtxLine(c.Ctx)
		if t := c.Ctx.Tone(); t != view.ToneIdle {
			st = m.tone(t)
		}
	}
	if it.sect == sectNeed {
		what = view.NeedWhat(c)
		if c.Waiting == view.WaitingPermission {
			st = m.tone(view.ToneWarn)
		}
	}
	// The account with headroom when this one is at 90 % (spec v3 §8.6).
	if c.Route != nil {
		if h := c.Route.Text() + "  "; w-width(l)-ui.Width(h)-2-4 >= 8 {
			l = append(l, seg{h, m.tone(view.ToneWarn)})
		}
	}
	if ww := w - width(l) - 2 - 4; ww >= 8 {
		l = append(l, seg{ui.Pad(ui.Truncate(clean(what), ww), ww) + "  ", st})
	}
	return append(l, seg{view.ShortAge(m.o.Now().Sub(c.At)), m.th.muted})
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

// previewRule draws the rule above a preview below the list, naming its
// key.
func (m *Model) previewRule(b *term.Buffer, x0, x1, y int) {
	title := " preview (ctrl-/) "
	rw := x1 - x0 - ui.Width(title)
	b.Put(x0, y, strings.Repeat("─", max(rw-3, 0))+title+"───", m.th.border)
}

// drawHomePreview draws the preview of the selection in columns x0..x1-1,
// rows y0..y1-1: below the list (rule) under a rule naming its key.
func (m *Model) drawHomePreview(b *term.Buffer, x0, x1, y0, y1 int, rule bool) {
	it, ok := m.homeSel()
	if it.kind == itemConv && ok {
		m.drawConvPreview(b, it.c, x0, x1, y0, y1, rule)
		return
	}
	if rule {
		m.previewRule(b, x0, x1, y0)
		y0++
	}
	if !ok {
		return
	}
	ls := m.previewLines(it, x1-x0)
	m.detH = max(y1-y0, 1)
	p := m.pane()
	p.dtop = min(p.dtop, max(len(ls)-m.detH, 0))
	for i, l := range ls[min(p.dtop, len(ls)):] {
		if y0+i >= y1 {
			break
		}
		putLine(b, x0, y0+i, x1, l)
	}
}

// drawConvPreview draws conversation c's preview: its head lines stay,
// below them the end of the transcript; J/K scroll up from that end (the
// pane's dtop counts the lines hidden below).
func (m *Model) drawConvPreview(b *term.Buffer, c view.HomeConv, x0, x1, y0, y1 int, rule bool) {
	if rule {
		m.previewRule(b, x0, x1, y0)
		y0++
	}
	head, body := m.convHead(c), m.convBody(c, x1-x0)
	m.detH = max(y1-y0, 1)
	p := m.pane()
	bh := max(m.detH-len(head), 1)
	p.dtop = min(p.dtop, max(len(body)-bh, 0))
	end := len(body) - p.dtop
	ls := append(append([]line(nil), head...), body[max(end-bh, 0):end]...)
	for i, l := range ls {
		if y0+i >= y1 {
			break
		}
		putLine(b, x0, y0+i, x1, l)
	}
}

// markLabel is a conversation's label after its marks (◆ important, ◇
// open), if any.
func markLabel(c view.HomeConv) string {
	if g := view.TriageGlyph(c); g != "" {
		return g + " " + c.Label
	}
	return c.Label
}

// convHead is the head of a conversation's preview: its glyph, label,
// tool, project, state and age, then its first prompt when the label is
// another text.
func (m *Model) convHead(c view.HomeConv) []line {
	now := m.o.Now()
	g, tone := c.Glyph()
	pr := c.Project
	if pr == "" {
		pr = view.Unassigned
	}
	out := []line{{{g + " ", m.tone(tone)}, {clean(markLabel(c)), m.th.strong},
		{"  " + clean(c.Tool) + " · " + clean(pr) + " · " + clean(c.State) + " · " + view.ShortAge(now.Sub(c.At)) + " ago", m.th.muted}}}
	if c.Title != "" && c.Title != c.Label {
		out = append(out, line{{view.FirstPromptLabel + "  ", m.th.muted}, {clean(c.Title), term.Style{}}})
	}
	return out
}

// convBody is the transcript part of a conversation's preview: its last
// messages, wrapped to w.
func (m *Model) convBody(c view.HomeConv, w int) []line {
	var out []line
	switch t, asked := m.tails[c.ID]; {
	case m.tailErr[c.ID] != "":
		out = append(out, line{{m.tailErr[c.ID], m.tone(view.ToneWarn)}})
	case !asked || t == nil:
		out = append(out, line{{view.LoadingTranscript, m.th.muted}})
	case len(t.Lines) == 0:
		out = append(out, line{{view.NoMessages, m.th.muted}})
	default:
		ls := t.Lines[max(len(t.Lines)-tailLines, 0):]
		for _, tl := range ls { // wrapped: the preview shows the end of the last messages
			for i, wl := range ui.Wrap(clean(tl.Text), max(w-11, 10)) {
				role := ""
				if i == 0 {
					role = ui.Truncate(clean(tl.Role), 10)
				}
				out = append(out, line{{ui.Pad(role, 11), m.th.muted}, {wl, term.Style{}}})
			}
		}
	}
	return out
}

// previewLines are the preview of it: a project's cockpit callouts, git
// short status, drift and last conversation; a conversation's last
// transcript lines; the unassigned group's count.
func (m *Model) previewLines(it homeItem, w int) []line {
	now := m.o.Now()
	var out []line
	label := func(k string) seg { return seg{k + "  ", m.th.muted} }
	if it.kind == itemConv {
		return append(m.convHead(it.c), m.convBody(it.c, w)...)
	}
	hp, ok := m.projOf(it)
	if !ok {
		if it.kind == itemOther {
			return []line{{{view.OtherReposHelp(len(m.home().Implicit)), m.th.muted}}}
		}
		return []line{{{view.UnassignedHelp(len(m.home().Unassigned)), m.th.muted}}}
	}
	lastConv := func() []line {
		if len(hp.Convs) == 0 {
			return nil
		}
		last := hp.Convs[0]
		for _, c := range hp.Convs {
			if c.At.After(last.At) {
				last = c
			}
		}
		return []line{{label("last conversation:"), {"\"" + clean(last.Label) + "\"", term.Style{}},
			{" " + view.ShortAge(now.Sub(last.At)) + " ago", m.th.muted}}}
	}
	if hp.Implicit {
		out = append(out, line{label("root:"), {clean(hp.Root), term.Style{}}})
		out = append(out, m.boardLines(hp, w)...)
		out = append(out, lastConv()...)
		out = append(out, line{{view.ImplicitHelp, m.th.muted}})
		for i, wl := range ui.Wrap(view.PromoteAction(hp.Root).Command(), max(w-10, 20)) {
			k := label("promote:")
			if i > 0 {
				k.text = strings.Repeat(" ", ui.Width(k.text))
			}
			out = append(out, line{k, {wl, m.th.muted}})
		}
		return out
	}
	callout := func(name string, ts []string) {
		for i, t := range ts {
			k := label(name + ":")
			if i > 0 {
				k.text = strings.Repeat(" ", ui.Width(k.text))
			}
			out = append(out, line{k, {clean(t), term.Style{}}})
		}
	}
	if n := hp.Note; n != nil {
		callout(view.CalloutNow, n.Now)
		callout(view.CalloutNext, n.Next)
		if len(n.Now) == 0 && len(n.Next) == 0 {
			out = append(out, line{label("note:"), {"no Сейчас / Следующий шаг callouts", m.th.muted}})
		}
	} else if m.home().Extras && m.notesOn() {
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
	if hp.Changes > 0 {
		out = append(out, line{label("drift:"), {view.DriftLine(hp.Changes), m.tone(view.ToneWarn)},
			{"  cairn sync " + clean(hp.ID) + " --plan", m.th.muted}})
	}
	out = append(out, m.boardLines(hp, w)...)
	out = append(out, lastConv()...)
	if hp.Changes > 0 { // the state is the drift
		return append(out, line{label("root:"), {clean(hp.Root), m.th.muted}})
	}
	out = append(out, line{label("state:"), {clean(hp.State.Word), m.tone(hp.State.Tone)}, {"  " + clean(hp.Root), m.th.muted}})
	return out
}
