package tui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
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

// theme is the owner's palette (spec ux-v2 §2.8): truecolor values that
// carry their ANSI fallback (the terminal layer picks), or plain styles
// without colour.
type theme struct {
	text, muted, strong, border, sel term.Style
	ok, warn, crit, info             term.Style
	color                            bool
}

// The palette.
var (
	cText   = term.RGB(0xc5c7cb, term.Default)
	cMuted  = term.RGB(0x777d85, term.BrightBlack)
	cBorder = term.RGB(0x353535, term.BrightBlack)
	cAccent = term.RGB(0x7fa7bd, term.Blue)
	cOK     = term.RGB(0x8fc98a, term.Green)
	cWarn   = term.RGB(0xf6c177, term.Yellow)
	cCrit   = term.RGB(0xeb6f92, term.Red)
	cSelBG  = term.RGB(0x303030, term.BrightBlack)
	cSelFG  = term.RGB(0xe0e0e0, term.BrightWhite)
)

func newTheme(color bool) theme {
	if !color { // NO_COLOR: words, bold and reverse only
		return theme{strong: bold, sel: term.Style{Reverse: true, Bold: true}}
	}
	return theme{color: true, text: term.Style{FG: cText}, muted: term.Style{FG: cMuted}, strong: term.Style{FG: cText, Bold: true},
		border: term.Style{FG: cBorder}, sel: term.Style{FG: cSelFG, BG: cSelBG, Bold: true},
		ok: term.Style{FG: cOK}, warn: term.Style{FG: cWarn}, crit: term.Style{FG: cCrit}, info: term.Style{FG: cAccent}}
}

// tone is the style of a tone: ok green, warn amber, crit red, info the
// accent, idle muted; without colour only the words remain.
func (m *Model) tone(t view.Tone) term.Style {
	switch t {
	case view.ToneOK:
		return m.th.ok
	case view.ToneWarn:
		return m.th.warn
	case view.ToneCrit:
		return m.th.crit
	case view.ToneInfo:
		return m.th.info
	case view.ToneIdle:
		return m.th.muted
	}
	return term.Style{}
}

// dim is muted text (plain without colour).
func (m *Model) dim() term.Style { return m.th.muted }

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

func itoa(n int) string { return strconv.Itoa(n) }

// drawRow draws list line l at row y between the gutter x0 and x1: a
// selected line on the selection colours (reverse without colour), with
// the bar in the gutter.
func (m *Model) drawRow(b *term.Buffer, x0, x1, y int, l line, sel bool) {
	x := x0 + 1
	if sel {
		b.Fill(x, y, x1-x, 1, m.th.sel)
		b.Put(x0, y, bar, withBold(m.tone(view.ToneInfo)))
		l = append(line(nil), l...)
		for i := range l {
			st := m.th.sel
			if fg := l[i].st.FG; fg != term.Default && fg != cMuted && fg != cText {
				st.FG = fg // a state keeps its colour
			}
			l[i].st = st
		}
	}
	putLine(b, x, y, x1, l)
}

// Draw draws the frame into b, sized as the terminal is: the strip, the
// view (home or an admin screen) or an overlay (help, palette, form), the
// log when L opened it, and the footer. Below 80×24 only the sentence
// asking for a bigger window is drawn; everything typed so far is kept
// for when it grows again.
func (m *Model) Draw(b *term.Buffer) {
	b.Fill(0, 0, b.W, b.H, term.Style{})
	if b.W < minW || b.H < minH {
		msg := ui.Truncate(view.TooSmall, b.W)
		b.Put(max((b.W-ui.Width(msg))/2, 0), b.H/2, msg, bold)
		return
	}
	m.wide = b.W >= splitAt
	m.drawStrip(b)
	foot := b.H - 1
	end := foot
	if m.logOn {
		end = foot - logRows - 1
		m.drawLog(b, end)
	}
	switch {
	case m.mode == modeHelp:
		m.drawHelp(b, 1, end)
	case m.mode == modePalette:
		m.drawPalette(b, 1, end)
	case m.mode == modeForm:
		m.drawForm(b, 1, end)
	case m.id() == view.ScreenHome:
		m.drawHome(b, 1, end)
	case m.triage():
		m.drawTriage(b, 1, end)
	default:
		m.drawBody(b, 1, end)
	}
	m.drawFooter(b, foot)
}

// drawStrip is row 0: cairn (and the admin screen with its tabs), what
// needs the user, a non-default tmux server, and the clock on the right.
func (m *Model) drawStrip(b *term.Buffer) {
	l := line{{"cairn", m.th.strong}}
	p := m.pane()
	if m.id() != view.ScreenHome {
		l = append(l, seg{" › ", m.th.muted})
		tabs := p.s != nil && len(p.s.Tabs) > 0 && m.id() != view.ScreenWorkspaces
		if !tabs || !slices.Contains(p.s.Tabs, m.id().Title()) { // a tab named like the screen names it
			l = append(l, seg{m.id().Title(), m.th.strong})
			if tabs {
				l = append(l, seg{"  ", term.Style{}})
			}
		}
		if tabs {
			for i, t := range p.s.Tabs {
				if i > 0 {
					l = append(l, seg{" · ", m.th.muted})
				}
				st := m.th.muted
				if t == p.s.Tab {
					st = term.Style{Bold: true, Underline: true, FG: m.th.text.FG}
				}
				l = append(l, seg{clean(t), st})
			}
		}
		if m.triage() && len(m.picked) > 0 {
			l = append(l, seg{"  " + view.Selected(len(m.picked)), withBold(m.tone(view.ToneInfo))})
		}
		if p.s != nil && p.s.Header != nil {
			l = append(l, seg{"  " + dot + clean(p.s.Header.Label), m.tone(p.s.Header.State.Tone)})
		}
		if p.s != nil && !p.staleAt.IsZero() && m.id() == view.ScreenKnowledge {
			l = append(l, seg{"  " + view.StaleAsOf(p.staleAt), m.th.muted})
		}
		if p.asOf {
			l = append(l, seg{"  " + view.AsOf(p.at), m.tone(view.ToneWarn)})
		}
	} else if p.asOf {
		l = append(l, seg{"  " + view.AsOf(p.at), m.tone(view.ToneWarn)})
	}
	clock := m.o.Now().Format("15:04")
	x1 := b.W - 1 - ui.Width(clock) - gap
	// The parts in priority order, whole ones only: those that do not fit
	// are left out from the right (no part cut in the middle). The Doctor
	// screen does not repeat its own verdict.
	var parts []line
	in := m.nowIn
	in.NoNotes = !m.notesOn()
	for _, pt := range view.StripLine(m.home(), in, m.o.Now()).Parts {
		if pt.Screen == view.ScreenDoctor && m.id() == view.ScreenDoctor {
			continue
		}
		parts = append(parts, line{{" · ", m.th.muted}, {clean(pt.Text), m.tone(pt.Tone)}})
	}
	if m.o.Server != "" {
		parts = append(parts, line{{" · " + view.ServerLabel + " " + clean(m.o.Server), m.th.muted}})
	}
	for _, pt := range parts {
		if width(l)+width(pt) > x1-1 {
			break
		}
		l = append(l, pt...)
	}
	putLine(b, 1, 0, x1, l)
	b.Put(b.W-1-ui.Width(clock), 0, clock, m.th.muted)
}

// drawLog draws the command log from row y: a rule with its title, then
// its last lines.
func (m *Model) drawLog(b *term.Buffer, y int) {
	head := "── " + view.CommandLogTitle + " (L) "
	x := b.Put(1, y, head, m.th.border) + 1
	b.Put(x, y, strings.Repeat("─", max(b.W-1-x, 0)), m.th.border)
	ls := m.log.Lines()
	ls = ls[max(len(ls)-logRows, 0):]
	for i, l := range ls {
		put(b, 1, y+1+i, b.W-1, clean(l), term.Style{})
	}
	if len(ls) == 0 {
		put(b, 1, y+1, b.W-1, view.LogEmpty, m.th.muted)
	}
}

// drawFooter is the last row: the filter line while it is typed, a
// question (y/N, quit), a message after a key or the last log line (a
// toast), a running job, else the keys that matter here.
func (m *Model) drawFooter(b *term.Buffer, y int) {
	warn := withBold(m.tone(view.ToneWarn))
	switch {
	case m.mode == modeFilter: // the end of a long input, where the cursor is
		text, room := "/"+m.pane().filter, b.W/2
		if ui.Width(text) > room {
			text = "…" + tail(text, room-1)
		}
		x := put(b, 1, y, b.W-2, text, bold)
		b.Put(x, y, " ", term.Style{Reverse: true})
		keys := view.FilterKeys
		if m.pane().filter == "" && m.id() == view.ScreenHome {
			keys = view.PickKeys // nothing typed yet: say what typing does
		}
		put(b, x+gap, y, b.W-1, keys, m.th.muted)
		return
	case m.mode == modeConfirm && m.confirm != nil:
		// A long question (the command a prompt runs) wraps upwards over
		// the body, to three lines; past that its middle gives way.
		// The command starts a line of its own.
		ask := view.ConfirmAsk
		if !m.confirmAt.IsZero() {
			ask = view.PromptAsk
		}
		ls := []string{clean(ask(*m.confirm, m.confirmObj))}
		if cmd := clean(m.confirm.Command()); ui.Width(ls[0]) > b.W-2 && strings.HasSuffix(ls[0], "  "+cmd) {
			ls = append(ui.Wrap(strings.TrimSuffix(ls[0], "  "+cmd), b.W-2), ui.Wrap(cmd, b.W-2)...)
		}
		if n := len(ls); n > 3 {
			ls = []string{ls[0], ls[1] + " …", ls[n-1]}
		}
		for i, l := range ls {
			row := y - len(ls) + 1 + i
			b.Fill(0, row, b.W, 1, term.Style{})
			put(b, 1, row, b.W-1, l, warn)
		}
		return
	case m.prefix != 0:
		put(b, 1, y, b.W-1, prefixHint(m.prefix, m.o.Modules), m.th.muted)
		return
	case m.footer != "":
		st := bold
		if m.warn {
			st = warn
		}
		put(b, 1, y, b.W-1, m.footer, st)
		return
	}
	if text, ask := m.busyFooter(); text != "" {
		st := bold
		if ask {
			st = warn
		}
		put(b, 1, y, b.W-1, clean(text), st)
		return
	}
	if m.toast != "" {
		put(b, 1, y, b.W-1, clean(m.toast), m.th.muted)
		return
	}
	if m.mode == modeForm || m.mode == modePalette || m.mode == modeHelp {
		return // the overlay shows its keys
	}
	var es []line
	add := func(k, label string) { es = append(es, line{{k, bold}, {" " + label, m.th.muted}}) }
	acts := m.actions()
	home := m.id() == view.ScreenHome
	homeItems := home && len(m.homeItems()) > 0
	if m.triage() {
		es = m.triageFooter(acts)
	}
	switch _, ok := view.GoAction(acts); {
	case m.triage():
	case ok:
		add("Enter", view.FooterGo)
	case !home && m.pane().s != nil && len(m.items(m.pane())) > 0:
		add("Enter", view.FooterOpen)
	}
	if homeItems {
		add("l/h", view.FooterExpand)
		if _, ok := m.selProject(); ok {
			add("n", view.FooterNew)
		}
	}
	for _, a := range acts {
		if a.Key != "" && a.Disabled == "" && !m.triage() && !view.ControlAction(a.ID) {
			add(clean(a.Key), strings.ToLower(clean(a.Label)))
		}
	}
	switch {
	case m.id() == view.ScreenKnowledge:
		add("/", view.FooterSearch)
	case home && !homeItems && m.pane().filter == "": // nothing to filter yet
	default:
		add("/", view.FooterFilter)
	}
	add(":", view.FooterPalette)
	add("?", view.FooterHelpWord)
	if !home {
		add("q", view.FooterBack)
	}
	// Whole keys only, the palette and help always: those that do not fit
	// are left out (the palette lists them), with no marker that could
	// read as a key.
	tailN := 2
	if !home {
		tailN = 3
	}
	tailN = min(tailN, len(es))
	keep := es[len(es)-tailN:]
	room := b.W - 2 - width(joinKeys(keep, m.th.muted)) - 3
	var head []line
	for _, e := range es[:len(es)-tailN] {
		if width(joinKeys(append(head, e), m.th.muted)) > room {
			continue // a shorter key further on may still fit
		}
		head = append(head, e)
	}
	putLine(b, 1, y, b.W-1, joinKeys(append(head, keep...), m.th.muted))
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
	beside := b.W >= splitAt && m.preview >= 0
	m.split = beside && detail
	switch {
	case beside && detail:
		split := (b.W - 1) * 55 / 100
		m.drawList(b, 0, split, y0, y1)
		for y := y0; y < y1; y++ {
			b.Put(split, y, "│", m.th.border)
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
	switch {
	case p.filter != "" && m.mode != modeFilter:
		head(line{{"/" + clean(p.filter), bold}})
	case p.p.Query != "":
		head(line{{"/" + clean(p.p.Query), bold}})
	}
	for _, pr := range m.screenProblems() {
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
		ls = append(ls, listLine{l: line{{view.MoreBelow, m.dim()}}, item: -1})
	}
	h := y1 - y
	m.listH = max(h, 1)
	top := scrollTo(ls, p.sel, p.top, h)
	p.top = top
	for _, ll := range ls[min(top, len(ls)):] {
		if y >= y1 {
			break
		}
		m.drawRow(b, x0, x1, y, ll.l, ll.sel)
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
		if r.Glyph != "" {
			return []seg{{r.Glyph + " " + c, m.tone(r.State.Tone)}}
		}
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
		if r.Sub != "" { // one row per item: the sub line follows, muted
			if room := w - width(l) - gap; room > 8 {
				l = append(l, seg{"  " + ui.Truncate(clean(r.Sub), room), m.dim()})
			}
		}
		out = append(out, listLine{l: l, item: item, sel: item == sel})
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

// withBold is st in bold.
func withBold(st term.Style) term.Style {
	st.Bold = true
	return st
}

// screenProblems are the problems of the screen on display.
func (m *Model) screenProblems() []view.Problem {
	if p := m.pane(); p.s != nil {
		return p.s.Problems
	}
	return nil
}

// joinKeys is the footer's key entries joined by " · ".
func joinKeys(es []line, sep term.Style) line {
	var l line
	for i, e := range es {
		if i > 0 {
			l = append(l, seg{" · ", sep})
		}
		l = append(l, e...)
	}
	return l
}
