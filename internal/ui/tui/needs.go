package tui

import (
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// toNeeds is g i: home, the cursor on the first Needs you row (§14).
func (m *Model) toNeeds() Effect {
	eff := Effect{}
	if m.id() != view.ScreenHome {
		eff = m.enter(view.ScreenHome)
	}
	h := m.home()
	if h == nil || len(h.NeedsYou) == 0 || m.o.Pick {
		m.footer, m.warn = view.NothingNeedsYou, false
		return eff
	}
	p := m.panes[view.ScreenHome]
	p.filter = ""
	m.homeSelect(homeKey{kind: itemConv, project: sectKeys[sectNeed], child: h.NeedsYou[0].ID, hasParent: true})
	p.dtop = 0
	return m.withTail(eff)
}

// SetPrompt hands back the prompt a reads (cairn agent approve|deny <id>
// --json: its output and exit code), read number seq. The answer then asks
// y/N, naming the conversation and the command on screen, and runs exactly
// the argv the CLI printed (its token answers that prompt only); a refusal,
// or an approve the CLI does not offer, says why in the footer and runs
// nothing. An answer to an older read, or one that comes back once the user
// moved on (another mode, screen or row), is dropped: a key typed meanwhile
// must never answer a question the user did not see.
func (m *Model) SetPrompt(seq int, a view.Action, out []byte, code int, err error) {
	if len(a.Argv) == 3 {
		delete(m.promptBusy, a.Argv[2])
	}
	c, onIt := m.curConv()
	if seq != m.promptSeq || m.mode != modeNormal || m.prefix != 0 || m.id() != view.ScreenHome ||
		!onIt || c.ID != m.promptConv || len(a.Argv) != 3 || a.Argv[2] != c.ID {
		if seq == m.promptSeq && m.mode == modeNormal && (m.footer == "" || m.footer == view.ReadingAsk) {
			m.footer, m.warn = view.PromptMoved, false
		}
		return
	}
	fail := func(msg string) {
		m.footer, m.warn = ui.SafeLine(msg), true
		m.note(m.footer)
	}
	if err != nil {
		fail(view.Safe(err.Error()))
		return
	}
	pr, why := view.ReadPrompt(out, code, c.ID, a.ID)
	if why != "" {
		fail(why)
		return
	}
	final := a
	final.Argv, final.Preview = pr.Argv[1:], nil
	m.footer = ""
	m.confirm, m.confirmObj, m.mode = &final, ui.SafeLine("\""+pr.Command+"\" in "+view.ConvObject(c)), modeConfirm
	m.confirmAt = m.o.Now()
}
