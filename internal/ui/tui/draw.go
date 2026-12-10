package tui

import (
	"slices"
	"strings"

	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/view"
)

// Frame geometry (spec §5.1, §7).
const (
	minW, minH = 80, 24
	splitAt    = 120 // list|detail side by side from this width
	logRows    = 6   // command log lines under its rule
	gap        = 2   // between columns
	maxCol     = 48  // widest a column grows before others get room
	minCol     = 4
	bar        = "▌"
	dot        = "● "
)

// seg is a run of text in one style.
type seg struct {
	text string
	st   term.Style
}

// line is one drawn line of segments.
type line []seg

var (
	blanks   = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")
	codeTabs = strings.NewReplacer("\t", "    ", "\n", " ", "\r", " ")
)

// clean makes data one safe line (defence in depth: view already did),
// keeping the spacing view put between its parts.
func clean(s string) string { return blanks.Replace(ui.SafeText(s)) }

// cleanCode keeps a code line's indentation: tabs become four spaces.
func cleanCode(s string) string { return codeTabs.Replace(ui.SafeText(s)) }

// tone is the style of a tone: ok green, warn yellow, crit red, info blue,
// idle dim; without colour only the words remain.
func (m *Model) tone(t view.Tone) term.Style {
	if !m.o.Color {
		return term.Style{}
	}
	switch t {
	case view.ToneOK:
		return term.Style{FG: term.Green}
	case view.ToneWarn:
		return term.Style{FG: term.Yellow}
	case view.ToneCrit:
		return term.Style{FG: term.Red}
	case view.ToneInfo:
		return term.Style{FG: term.Blue}
	case view.ToneIdle:
		return term.Style{Dim: true}
	}
	return term.Style{}
}

// dim is muted text (plain without colour).
func (m *Model) dim() term.Style { return term.Style{Dim: m.o.Color} }

var bold = term.Style{Bold: true}

// put draws s (one safe line) at x of row y, cut to end before column x1,
// and returns the column after it.
func put(b *term.Buffer, x, y, x1 int, s string, st term.Style) int {
	if x >= x1 {
		return x
	}
	return x + b.Put(x, y, ui.Truncate(s, x1-x), st)
}

// putLine draws l at x of row y up to x1.
func putLine(b *term.Buffer, x, y, x1 int, l line) int {
	for _, sg := range l {
		x = put(b, x, y, x1, sg.text, sg.st)
	}
	return x
}

func width(l line) int {
	n := 0
	for _, sg := range l {
		n += ui.Width(sg.text)
	}
	return n
}

// Draw draws the frame into b, sized as the terminal is. Below 80×24 only
// the sentence asking for a bigger window is drawn; everything typed so
// far is kept for when it grows again.
func (m *Model) Draw(b *term.Buffer) {
	b.Fill(0, 0, b.W, b.H, term.Style{})
	if b.W < minW || b.H < minH {
		msg := ui.Truncate(view.TooSmall, b.W)
		b.Put(max((b.W-ui.Width(msg))/2, 0), b.H/2, msg, bold)
		return
	}
	m.drawNav(b)
	m.drawNow(b)
	m.drawTitle(b)
	b.Put(1, 3, strings.Repeat("─", b.W-2), m.dim())
	foot := b.H - 1
	if m.mode == modeHelp {
		m.drawHelp(b, 4, foot)
		m.drawFooter(b, foot)
		return
	}
	end := foot
	if m.logOn {
		end = foot - logRows - 1
		m.drawLog(b, end)
	}
	if m.mode == modeForm {
		m.drawForm(b, 4, end)
	} else {
		m.drawBody(b, 4, end)
	}
	m.drawFooter(b, foot)
}

// drawNav is row 0: cairn, the screens with the current one reversed, and
// a non-default tmux server. When the names do not fit, only the current
// screen keeps its name.
func (m *Model) drawNav(b *term.Buffer) {
	entries := func(short bool) line {
		l := line{{"cairn", bold}, {"  ", term.Style{}}}
		for i, id := range view.Screens {
			if i > 0 {
				l = append(l, seg{" ", term.Style{}})
			}
			n := string(rune('1' + i))
			switch {
			case i == m.cur:
				l = append(l, seg{n + " " + id.Title(), term.Style{Reverse: true}})
			case short:
				l = append(l, seg{n, m.dim()})
			default:
				l = append(l, seg{n + " " + id.Title(), term.Style{}})
			}
		}
		if m.o.Server != "" {
			l = append(l, seg{" · " + view.ServerLabel + " " + clean(m.o.Server), m.dim()})
		}
		return l
	}
	l := entries(false)
	if width(l) > b.W-2 {
		l = entries(true)
	}
	putLine(b, 1, 0, b.W-1, l)
}

// drawNow is row 1: the Now line, each part in its tone.
func (m *Model) drawNow(b *term.Buffer) {
	if !m.nowSet { // not "all quiet" before anything was checked
		put(b, 1, 1, b.W-1, view.NowLoading, m.dim())
		return
	}
	if len(m.now.Parts) == 0 {
		put(b, 1, 1, b.W-1, m.now.String(), m.tone(view.ToneOK))
		return
	}
	var l line
	for i, p := range m.now.Parts {
		if i > 0 {
			l = append(l, seg{" · ", m.dim()})
		}
		l = append(l, seg{clean(p.Text), m.tone(p.Tone)})
	}
	putLine(b, 1, 1, b.W-1, l)
}

// drawTitle is row 2: title, subtitle (dim), and on the right the screen's
// header pill and "as of" when a refresh failed.
func (m *Model) drawTitle(b *term.Buffer) {
	p := m.pane()
	title, sub := m.id().Title(), ""
	var right line
	if s := p.s; s != nil {
		if s.Title != "" {
			title = clean(s.Title)
		}
		sub = clean(s.Subtitle)
		if s.Header != nil {
			right = append(right, seg{dot + clean(s.Header.Label), m.tone(s.Header.State.Tone)})
		}
		if !p.staleAt.IsZero() && m.id() == view.ScreenKnowledge {
			if len(right) > 0 {
				right = append(right, seg{"  ", term.Style{}})
			}
			right = append(right, seg{view.StaleAsOf(p.staleAt), m.dim()})
		}
		if p.asOf {
			if len(right) > 0 {
				right = append(right, seg{"  ", term.Style{}})
			}
			right = append(right, seg{view.AsOf(p.at), m.tone(view.ToneWarn)})
		}
	}
	x1 := b.W - 1
	if len(right) > 0 {
		x1 = b.W - 1 - width(right)
		putLine(b, x1, 2, b.W-1, right)
		x1 -= gap
	}
	x := put(b, 1, 2, x1, title, bold)
	if sub != "" {
		put(b, x+gap, 2, x1, sub, m.dim())
	}
}

// drawLog draws the command log from row y: a rule with its title, then
// its last lines.
func (m *Model) drawLog(b *term.Buffer, y int) {
	head := "── " + view.CommandLogTitle + " "
	x := b.Put(1, y, head, m.dim()) + 1
	b.Put(x, y, strings.Repeat("─", max(b.W-1-x, 0)), m.dim())
	ls := m.log.Lines()
	ls = ls[max(len(ls)-logRows, 0):]
	for i, l := range ls {
		put(b, 1, y+1+i, b.W-1, clean(l), term.Style{})
	}
}

// drawFooter is the last row: the filter line while it is typed, a
// message after an action key, else the keys of the selection and, right
// aligned, the default action's command.
func (m *Model) drawFooter(b *term.Buffer, y int) {
	switch {
	case m.mode == modeFilter: // the end of a long input, where the cursor is
		text, room := "/"+m.input, b.W-3
		if ui.Width(text) > room {
			text = "…" + tail(text, room-1)
		}
		x := put(b, 1, y, b.W-2, text, bold)
		b.Put(x, y, " ", term.Style{Reverse: true})
		return
	case m.footer != "":
		st := bold
		if m.warn {
			st = m.tone(view.ToneWarn)
			st.Bold = true
		}
		put(b, 1, y, b.W-1, m.footer, st)
		return
	}
	if text, ask := m.busyFooter(); text != "" {
		st := bold
		if ask {
			st = m.tone(view.ToneWarn)
			st.Bold = true
		}
		put(b, 1, y, b.W-1, clean(text), st)
		return
	}
	if m.mode == modeForm {
		return // the form shows its keys
	}
	acts := m.actions()
	right := ""
	if a, ok := defaultAction(acts); ok {
		right = clean(a.Command())
	}
	// The screen's own keys first, as the spec's frame shows them.
	var own, rest []view.Action
	for _, a := range acts {
		if p := m.pane(); p.s != nil && slices.ContainsFunc(p.s.Actions, func(s view.Action) bool { return s.ID == a.ID }) {
			own = append(own, a)
		} else {
			rest = append(rest, a)
		}
	}
	var entries []line
	for _, a := range append(own, rest...) {
		e := line{{clean(a.Key), bold}, {" " + clean(a.Label), term.Style{}}}
		if a.Disabled != "" { // a word, not only a colour (§7)
			e = line{{clean(a.Key), m.dim()}, {" " + clean(a.Label) + " " + view.NotAvailable, m.dim()}}
		}
		entries = append(entries, e)
	}
	for _, k := range m.viewKeys() {
		entries = append(entries, line{{k.Key, bold}, {" " + k.Label, term.Style{}}})
	}
	hints := []string{view.FooterFilter, view.FooterHelp}
	if m.id() == view.ScreenKnowledge {
		hints[0] = view.FooterSearch
	}
	if p := m.pane(); p.s != nil && p.s.More {
		hints = append([]string{view.FooterMore}, hints...)
	}
	var hl line
	for _, h := range hints {
		hl = append(hl, seg{" · ", m.dim()}, seg{h, m.dim()})
	}
	x1 := b.W - 1
	if right != "" {
		rw := min(ui.Width(right), b.W/2)
		x1 = b.W - 1 - rw
		put(b, x1, y, b.W-1, right, term.Style{})
		x1 -= gap
	}
	// Whole keys only: those that do not fit are in help.
	avail := x1 - 1 - width(hl)
	var l line
	for i, e := range entries {
		sep := line{}
		if i > 0 {
			sep = line{{" · ", m.dim()}}
		}
		more := 0
		if i < len(entries)-1 {
			more = ui.Width(" · …")
		}
		if width(l)+width(sep)+width(e)+more > avail {
			l = append(l, seg{" · …", m.dim()})
			break
		}
		l = append(append(l, sep...), e...)
	}
	if len(l) == 0 {
		hl = hl[1:]
	}
	x := putLine(b, 1, y, x1, l)
	putLine(b, x, y, x1, hl)
}

// defaultAction is the command shown on the right of the footer: the first
// enabled action that changes something, else the first enabled one.
func defaultAction(as []view.Action) (view.Action, bool) {
	for _, a := range as {
		if a.Disabled == "" && a.Mode != view.ModeRead {
			return a, true
		}
	}
	for _, a := range as {
		if a.Disabled == "" {
			return a, true
		}
	}
	return view.Action{}, false
}

// drawBody draws rows y0..y1-1: the list and, from 120 columns, the detail
// beside it; below that the detail replaces the list once opened.
func (m *Model) drawBody(b *term.Buffer, y0, y1 int) {
	p := m.pane()
	if p.s == nil {
		m.listH = y1 - y0
		if m.loading(p) {
			put(b, 1, y0, b.W-1, view.LoadingText(m.id()), m.dim())
		}
		return
	}
	detail := m.hasDetail(p)
	m.split = b.W >= splitAt && detail
	switch {
	case b.W >= splitAt && detail:
		split := (b.W - 1) * 55 / 100
		m.drawList(b, 0, split, y0, y1)
		for y := y0; y < y1; y++ {
			b.Put(split, y, "│", m.dim())
		}
		m.drawDetail(b, split+2, b.W-1, y0, y1)
	case p.detail && detail:
		m.drawDetail(b, 1, b.W-1, y0, y1)
	default:
		m.drawList(b, 0, b.W-1, y0, y1)
	}
}

// loading reports whether p waited loadingAfter for data it does not have.
func (m *Model) loading(p *pane) bool {
	return p.pending && m.o.Now().Sub(p.since) >= loadingAfter
}

// hasDetail reports whether the detail area is drawn: a detail was opened
// (Enter), or the screen has one of its own (Host's sleep policy).
func (m *Model) hasDetail(p *pane) bool {
	if p.detail {
		return true
	}
	return p.s.Detail != nil && p.p.ID == "" && !hasRowDetail(m.id(), p.s.Tab)
}

// listLine is a line of the list: a row's first or sub line, or a heading.
type listLine struct {
	l    line
	item int // the selectable item it belongs to, -1 for a heading
	sel  bool
}

// drawList draws the list in columns x0..x1-1 (x0 is the gutter of the
// selection bar): tabs, the filter, problems, then the rows or what stands
// for them (loading, empty sentence), and the panels.
func (m *Model) drawList(b *term.Buffer, x0, x1, y0, y1 int) {
	p := m.pane()
	s := p.s
	x := x0 + 1
	y := y0
	head := func(l line) {
		if y < y1 {
			putLine(b, x, y, x1, l)
			y++
		}
	}
	if len(s.Tabs) > 0 && m.id() != view.ScreenWorkspaces {
		var l line
		for i, t := range s.Tabs {
			if i > 0 {
				l = append(l, seg{" · ", m.dim()})
			}
			st := term.Style{}
			if t == s.Tab {
				st = term.Style{Bold: true, Underline: true}
			}
			l = append(l, seg{clean(t), st})
		}
		head(l)
	}
	switch {
	case p.filter != "":
		head(line{{"/" + clean(p.filter), bold}})
	case p.p.Query != "":
		head(line{{"/" + clean(p.p.Query), bold}})
	}
	for _, pr := range s.Problems {
		for _, l := range m.problemLines(pr, x1-x) {
			head(l)
		}
	}
	rows := m.rows(p)
	items := m.items(p)
	switch {
	case len(items) == 0 && m.loading(p):
		head(line{{view.LoadingText(m.id()), m.dim()}})
	case len(s.Rows) == 0 && s.Empty != "":
		for _, w := range ui.Wrap(clean(s.Empty), x1-x) {
			head(line{{w, term.Style{}}})
		}
	case len(rows) == 0 && len(s.Rows) > 0:
		head(line{{view.NothingMatches, term.Style{}}})
	}
	var ls []listLine
	if len(rows) > 0 && len(s.Columns) > 0 {
		ws := m.colWidths(s.Columns, rows, x1-x)
		ls = append(ls, listLine{l: m.cells(s.Columns, ws, nil, m.dim(), m.dim()), item: -1})
		ls = append(ls, m.rowLines(rows, ws, 0, x1-x, p.sel)...)
	} else if len(rows) > 0 {
		ls = append(ls, m.rowLines(rows, nil, 0, x1-x, p.sel)...)
	}
	n := len(rows)
	for _, pn := range s.Panels {
		pr := filtered(pn.Rows, p.filter)
		if len(pr) == 0 {
			continue
		}
		ls = append(ls, listLine{l: line{{clean(pn.Title), bold}}, item: -1})
		ls = append(ls, m.rowLines(pr, m.colWidths(nil, pr, x1-x), n, x1-x, p.sel)...)
		n += len(pr)
	}
	if s.More {
		ls = append(ls, listLine{l: line{{view.FooterMore, m.dim()}}, item: -1})
	}
	h := y1 - y
	m.listH = max(h, 1)
	top := scrollTo(ls, p.sel, p.top, h)
	p.top = top
	for _, ll := range ls[min(top, len(ls)):] {
		if y >= y1 {
			break
		}
		if ll.sel {
			b.Fill(x, y, x1-x, 1, term.Style{Reverse: true})
			b.Put(x0, y, bar, bold)
			for i := range ll.l {
				ll.l[i].st.Reverse = true
			}
		}
		putLine(b, x, y, x1, ll.l)
		y++
	}
}

// scrollTo is the first list line to draw so that item sel shows in h
// rows, moving as little as possible from top (a line index).
func scrollTo(ls []listLine, sel, top, h int) int {
	first, last := -1, -1
	for i, l := range ls {
		if l.item == sel {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 || h <= 0 {
		return 0
	}
	// Keep a heading right above the first item with it.
	if first > 0 && ls[first-1].item == -1 && (first < 2 || ls[first-2].item != sel-1 || ls[first-2].item == -1) {
		first--
	}
	top = min(top, first)
	if last-top+1 > h {
		top = last - h + 1
	}
	return max(min(top, max(len(ls)-h, 0)), 0)
}

// problemLines are a problem's lines, wrapped to w: a crit one after the
// error pill, a warning in its tone, and the fix after the message (on a
// line of its own when it does not fit). At most three lines of message.
func (m *Model) problemLines(pr view.Problem, w int) []line {
	lead, st := seg{dot + view.WordWarn + "  ", m.tone(view.ToneWarn)}, term.Style{}
	if pr.Crit {
		lead = seg{dot + view.WordError + "  ", m.tone(view.ToneCrit)}
	}
	indent := ui.Width(lead.text)
	msg := ui.Wrap(clean(pr.Msg), max(w-indent, 10))
	if len(msg) > 3 {
		msg = append(msg[:2], ui.Truncate(strings.Join(msg[2:], " "), w-indent))
	}
	if len(msg) == 0 {
		msg = []string{""}
	}
	var out []line
	for i, t := range msg {
		first := lead
		if i > 0 {
			first = seg{strings.Repeat(" ", indent), term.Style{}}
		}
		out = append(out, line{first, {t, st}})
	}
	if pr.Fix != "" {
		fix := seg{"fix: " + clean(pr.Fix), m.dim()}
		last := out[len(out)-1]
		if width(last)+gap+ui.Width(fix.text) <= w {
			out[len(out)-1] = append(last, seg{"  ", term.Style{}}, fix)
		} else {
			out = append(out, line{{strings.Repeat(" ", indent), term.Style{}}, fix})
		}
	}
	return out
}

// colWidths sizes the columns of rows (headers cols) to fit w: each as
// wide as its widest cell up to maxCol, the widest shrunk first.
func (m *Model) colWidths(cols []string, rows []view.Row, w int) []int {
	n := len(cols)
	for _, r := range rows {
		n = max(n, len(r.Cells))
	}
	ws := make([]int, n)
	for i, c := range cols {
		ws[i] = ui.Width(clean(c))
	}
	for _, r := range rows {
		for i, c := range r.Cells {
			ws[i] = max(ws[i], min(width(m.cellSegs(&r, c, term.Style{})), maxCol))
		}
	}
	total := func() int {
		t := gap * max(n-1, 0)
		for _, x := range ws {
			t += x
		}
		return t
	}
	for total() > w {
		big := 0
		for i := range ws {
			if ws[i] > ws[big] {
				big = i
			}
		}
		if ws[big] <= minCol {
			break
		}
		ws[big]--
	}
	return ws
}

// pillSegs are the segments of cell c of r when it is drawn as pills: the
// row's state word or a pill's label as one pill, or the labels of all its
// pills joined by ", " (the tools of a config item) as each pill. nil when
// c is plain text.
func (m *Model) pillSegs(r *view.Row, c string) []seg {
	if r == nil || c == "" {
		return nil
	}
	if c == r.State.Word {
		return []seg{{dot + c, m.tone(r.State.Tone)}}
	}
	labels := make([]string, len(r.Pills))
	for i, p := range r.Pills {
		if p.Label == c {
			return []seg{{dot + c, m.tone(p.State.Tone)}}
		}
		labels[i] = p.Label
	}
	if len(r.Pills) < 2 || c != strings.Join(labels, ", ") {
		return nil
	}
	var out []seg
	for i, p := range r.Pills {
		if i > 0 {
			out = append(out, seg{"  ", term.Style{}})
		}
		out = append(out, seg{dot + clean(p.Label), m.tone(p.State.Tone)})
	}
	return out
}

// cellSegs is cell c of r as segments: pills, else the text in style st.
func (m *Model) cellSegs(r *view.Row, c string, st term.Style) []seg {
	c = clean(c)
	if ps := m.pillSegs(r, c); ps != nil {
		return ps
	}
	return []seg{{c, st}}
}

// fit is l cut to w columns (the last segment that crosses w ends in "…")
// and padded with spaces to exactly w.
func fit(l line, w int) line {
	var out line
	used := 0
	for _, sg := range l {
		sw := ui.Width(sg.text)
		if used+sw > w {
			out = append(out, seg{ui.Truncate(sg.text, w-used), sg.st})
			break
		}
		out = append(out, sg)
		used += sw
	}
	if used = width(out); used < w {
		out = append(out, seg{strings.Repeat(" ", w-used), term.Style{}})
	}
	return out
}

// cells lays texts out in columns ws (nil: one after another), the first
// in style first, the rest in st; cells of r that are pills are drawn so.
func (m *Model) cells(texts []string, ws []int, r *view.Row, first, st term.Style) line {
	var l line
	for i, t := range texts {
		cs := st
		if i == 0 {
			cs = first
		}
		segs := m.cellSegs(r, t, cs)
		if ws != nil && i >= len(ws) {
			break
		}
		if i > 0 {
			l = append(l, seg{strings.Repeat(" ", gap), term.Style{}})
		}
		if ws == nil {
			l = append(l, segs...)
			continue
		}
		l = append(l, fit(segs, ws[i])...)
	}
	return l
}

// rowLines are the lines of rows (items from first on): the cells and
// the pills not shown as cells, then the sub line, dim and indented.
func (m *Model) rowLines(rows []view.Row, ws []int, first, w, sel int) []listLine {
	var out []listLine
	for i, r := range rows {
		item := first + i
		l := m.cells(r.Cells, ws, &r, bold, term.Style{})
		joined := m.pillsInCells(&r)
		for _, pl := range r.Pills {
			if joined || slices.Contains(r.Cells, pl.Label) {
				continue
			}
			l = append(l, seg{"  " + dot + clean(pl.Label), m.tone(pl.State.Tone)})
		}
		out = append(out, listLine{l: l, item: item, sel: item == sel})
		if r.Sub != "" {
			out = append(out, listLine{l: line{{"  " + ui.Truncate(clean(r.Sub), w-2), m.dim()}}, item: item, sel: item == sel})
		}
	}
	return out
}

// pillsInCells reports whether a cell of r draws all its pills (their
// labels joined).
func (m *Model) pillsInCells(r *view.Row) bool {
	for _, c := range r.Cells {
		if len(m.pillSegs(r, clean(c))) > 1 {
			return true
		}
	}
	return false
}

// drawDetail draws the open detail in columns x0..x1-1 from row y0,
// scrolled by the pane's detail offset; while another row's detail loads
// it says so after loadingAfter.
func (m *Model) drawDetail(b *term.Buffer, x0, x1, y0, y1 int) {
	p := m.pane()
	m.detH = max(y1-y0, 1)
	d := p.s.Detail
	if d == nil || p.dataP.ID != p.p.ID {
		if m.loading(p) {
			put(b, x0, y0, x1, view.LoadingText(m.id()), m.dim())
		}
		return
	}
	ls := m.detailLines(d, p.s, x1-x0)
	p.dtop = min(p.dtop, max(len(ls)-(y1-y0), 0))
	for i, l := range ls[p.dtop:] {
		if y0+i >= y1 {
			break
		}
		putLine(b, x0, y0+i, x1, l)
	}
}

// detailLines lays out d at width w: title, window tabs (a project),
// fields, then each section with its banner, title, pills and lines (code
// kept as it is, text wrapped).
func (m *Model) detailLines(d *view.Detail, s *view.Screen, w int) []line {
	out := []line{{{clean(d.Title), bold}}}
	if s.ID == view.ScreenWorkspaces && len(s.Tabs) > 0 {
		var l line
		for i, t := range s.Tabs {
			if i > 0 {
				l = append(l, seg{" · ", m.dim()})
			}
			st := term.Style{}
			if t == s.Tab {
				st = term.Style{Bold: true, Underline: true}
			}
			l = append(l, seg{clean(t), st})
		}
		out = append(out, l)
	}
	lw := 0
	for _, f := range d.Fields {
		lw = max(lw, ui.Width(clean(f.Label)))
	}
	for _, f := range d.Fields {
		label := ui.Pad(clean(f.Label), lw) + "  "
		vals := ui.Wrap(clean(f.Value), max(w-lw-gap, 10))
		if len(vals) == 0 {
			vals = []string{""}
		}
		for i, v := range vals {
			if i > 0 {
				label = strings.Repeat(" ", lw+gap)
			}
			out = append(out, line{{label, m.dim()}, {v, term.Style{}}})
		}
	}
	project := s.ID == view.ScreenWorkspaces && s.Detail == d
	for _, sec := range d.Sections {
		if project && (sec.Title == view.ConfigFileTitle) != m.pane().toml {
			continue // t: the TOML, or the layout and plan
		}
		out = append(out, line{})
		if sec.Banner != nil {
			out = append(out, line{{dot + clean(sec.Banner.Word), m.tone(sec.Banner.Tone)}})
		}
		if sec.Title != "" {
			out = append(out, line{{clean(sec.Title), bold}})
		}
		if len(sec.Pills) > 0 {
			var l line
			for i, pl := range sec.Pills {
				if i > 0 {
					l = append(l, seg{"  ", term.Style{}})
				}
				l = append(l, seg{dot + clean(pl.Label), m.tone(pl.State.Tone)})
			}
			out = append(out, l)
		}
		if sec.Layout != nil {
			if box := m.boxes(sec.Layout, w); box != nil {
				out = append(out, box...)
				continue
			}
		}
		for _, t := range sec.Lines {
			if sec.Code {
				out = append(out, line{{"  " + cleanCode(t), m.dim()}})
				continue
			}
			t = clean(t)
			if ui.Width(t) <= w { // as view spaced it
				out = append(out, line{{t, term.Style{}}})
				continue
			}
			for _, wl := range ui.Wrap(t, w) {
				out = append(out, line{{wl, term.Style{}}})
			}
		}
	}
	return out
}

// tail is the end of s at most n columns wide.
func tail(s string, n int) string {
	rs := []rune(s)
	for i := range rs {
		if t := string(rs[i:]); ui.Width(t) <= n {
			return t
		}
	}
	return ""
}
