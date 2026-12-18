package tui

import (
	"strings"

	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// palEntry is one line of the command palette: "verb object", its key
// ("" without one), what it runs (the CLI command), and either an action
// or a view change.
type palEntry struct {
	label, key, right string
	act               *view.Action
	do                func() Effect
}

// openPalette is : or Ctrl-P: every action of the selection and the
// screen, the new conversations and the note of the selected project, the
// global actions, the jumps to every screen and the view's own toggles.
func (m *Model) openPalette() {
	var es []palEntry
	seen := map[string]bool{}
	addAct := func(a view.Action, object, key string) {
		label := view.PaletteLabel(a, object)
		if seen[label] {
			return
		}
		seen[label] = true
		right := a.Command()
		if a.Disabled != "" {
			right = "(" + a.Disabled + ")"
		}
		act := a
		if key == "" {
			key = a.Key
		}
		es = append(es, palEntry{label: label, key: key, right: right, act: &act})
	}
	object := m.selObject()
	acts := m.actions()
	// The essentials first (spec v4 "Control surface"): go there, a new
	// conversation, then the selection's other actions (rename, restart,
	// windows, session, archive, delete), then the rest.
	goAct, hasGo := view.GoAction(acts)
	if hasGo {
		addAct(goAct, object, "Enter")
	}
	hp, hasProject := m.selProject()
	if hasProject {
		for _, nt := range view.NewTools {
			if t := view.NewTool(nt.Key, m.o.Tools); t != "" {
				addAct(view.NewConvAction(hp.ID, t), hp.ID, "n "+string(nt.Key))
			}
		}
	}
	for _, a := range acts {
		addAct(a, object, "")
	}
	if hasProject {
		if hp.Note != nil && m.o.Modules.On(modules.Notes) {
			path := hp.Note.Path
			es = append(es, palEntry{label: "open note · " + hp.Note.Name, key: "N", right: "$EDITOR " + path,
				do: func() Effect { return m.openNote() }})
		}
	}
	// Rarely needed (spec v4): the module actions and screens come last.
	var later []view.PaletteAction
	for _, g := range view.GlobalActions() {
		switch {
		case g.Module == "":
			addAct(g.Action, g.Object, "")
		case m.o.Modules.On(g.Module):
			later = append(later, g)
		}
	}
	if m.id() != view.ScreenHome {
		es = append(es, palEntry{label: "go home", key: "q", do: func() Effect { return m.enter(view.ScreenHome) }})
	}
	if !m.triage() {
		es = append(es, palEntry{label: "show triage", key: view.JumpKey(view.ScreenTriage), right: view.RefreshCommand(view.ScreenTriage, ""),
			do: func() Effect { return m.enter(view.ScreenTriage) }})
	}
	var laterScreens []palEntry
	for _, id := range view.Screens {
		mod := id.Module()
		if mod != "" && !m.o.Modules.On(mod) {
			continue
		}
		to := id
		e := palEntry{label: "show " + strings.ToLower(id.Title()), key: view.JumpKey(id), right: view.RefreshCommand(id, ""),
			do: func() Effect { return m.enter(to) }}
		if mod != "" {
			laterScreens = append(laterScreens, e)
			continue
		}
		es = append(es, e)
	}
	es = append(es,
		palEntry{label: "toggle preview", key: "Ctrl-/", do: func() Effect { m.togglePreview(); return m.withTail(Effect{}) }},
		palEntry{label: "refresh now", key: "Ctrl-L", do: m.refresh},
		palEntry{label: "show command log", key: "L", do: func() Effect { m.logOn = !m.logOn; return Effect{} }},
		palEntry{label: "help", key: "?", do: func() Effect { m.mode = modeHelp; return Effect{} }},
	)
	for _, g := range later {
		addAct(g.Action, g.Object, "")
	}
	es = append(es, laterScreens...)
	m.pal, m.psel, m.input, m.mode = es, 0, "", modePalette
}

// selObject is the selection as the palette names it: a project's id, a
// conversation's label, an admin row's first cell.
func (m *Model) selObject() string {
	if m.triage() {
		return m.triageObject(view.Action{})
	}
	if m.id() == view.ScreenHome {
		it, ok := m.homeSel()
		switch {
		case !ok:
			return ""
		case it.kind == itemConv:
			return it.c.Label
		}
		hp, _ := m.projOf(it)
		return hp.ID
	}
	p := m.pane()
	items := m.items(p)
	if p.sel < len(items) && len(items[p.sel].Cells) > 0 {
		return ui.SafeLine(items[p.sel].Cells[0])
	}
	return ""
}

// palShown are the palette entries that pass its filter.
// Entries whose label holds every typed word come first, then those
// whose command does, then the fuzzy matches; each tier keeps its order.
func (m *Model) palShown() []palEntry {
	var tiers [3][]palEntry
	for _, e := range m.pal {
		switch {
		case words(e.label, m.input):
			tiers[0] = append(tiers[0], e)
		case words(e.label+" "+e.key+" "+e.right, m.input):
			tiers[1] = append(tiers[1], e)
		case fuzzy(e.label+"\x00"+e.right, m.input):
			tiers[2] = append(tiers[2], e)
		}
	}
	return append(append(tiers[0], tiers[1]...), tiers[2]...)
}

// words reports whether every word of pat is in hay (any case).
func words(hay, pat string) bool {
	hay = strings.ToLower(hay)
	for _, w := range strings.Fields(strings.ToLower(pat)) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// paletteKey types into the palette's filter, moves, runs (Enter) or
// closes it (Esc).
func (m *Model) paletteKey(k term.Key) Effect {
	shown := m.palShown()
	switch k.Code {
	case term.KeyEsc:
		m.mode, m.pal, m.input = modeNormal, nil, ""
	case term.KeyDown, term.KeyCtrlN:
		m.psel = min(m.psel+1, max(len(shown)-1, 0))
	case term.KeyUp, term.KeyCtrlP:
		m.psel = max(m.psel-1, 0)
	case term.KeyBackspace:
		if rs := []rune(m.input); len(rs) > 0 {
			m.input, m.psel = string(rs[:len(rs)-1]), 0
		}
	case term.KeyPaste:
		m.input, m.psel = m.input+safeTitle(k.Paste), 0
	case term.KeyRune:
		if !k.Alt {
			m.input, m.psel = m.input+safeTitle(string(k.Rune)), 0
		}
	case term.KeyEnter:
		m.mode, m.pal, m.input = modeNormal, nil, ""
		if m.psel >= len(shown) {
			return Effect{}
		}
		e := shown[m.psel]
		if e.act != nil {
			return m.goThere(*e.act)
		}
		return e.do()
	}
	return Effect{}
}

// drawPalette draws the palette in rows y0..y1-1: its filter line, then
// the entries in three columns: label, key, what each runs.
func (m *Model) drawPalette(b *term.Buffer, y0, y1 int) {
	x := put(b, 1, y0, b.W-1, ": ", m.tone(view.ToneInfo))
	x = put(b, x, y0, b.W-1, clean(m.input), bold)
	b.Put(x, y0, " ", term.Style{Reverse: true})
	put(b, x+gap, y0, b.W-1, view.PaletteKeys, m.th.muted)
	shown := m.palShown()
	h := y1 - y0 - 1
	top := max(m.psel-h+1, 0)
	lw := 0
	for _, e := range shown {
		lw = max(lw, ui.Width(clean(e.label)))
	}
	lw = min(lw, (b.W-4)/2)
	const kw = 7 // the longest key: "Ctrl-/", "Enter"
	for i := top; i < len(shown) && y0+1+i-top < y1; i++ {
		e := shown[i]
		l := line{{ui.Pad(ui.Truncate(clean(e.label), lw), lw) + "  ", term.Style{}},
			{ui.Pad(clean(e.key), kw) + " ", bold}, {clean(e.right), m.th.muted}}
		m.drawRow(b, 0, b.W-1, y0+1+i-top, l, i == m.psel)
	}
	if len(shown) == 0 {
		put(b, 1, y0+1, b.W-1, view.NothingMatches, m.th.muted)
	}
}
