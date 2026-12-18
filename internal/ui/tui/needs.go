package tui

import (
	"slices"
	"strings"
	"time"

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
	if a.ID == view.ActionStop {
		m.setStopPrompt(seq, a, out, code, err)
		return
	}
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

// setStopPrompt is SetPrompt for a project stop: a its plan (cairn
// project stop <id> --plan). The y/N question names what the plan found
// at risk (a pane running a program, the session this UI runs in); then
// only Shift+Y answers it and the stop runs with --force. A plan that
// comes back once the cursor left the project is dropped.
func (m *Model) setStopPrompt(seq int, a view.Action, out []byte, code int, err error) {
	obj := m.confirmObject(a)
	if seq != m.promptSeq || m.mode != modeNormal || m.prefix != 0 || obj == "" {
		if seq == m.promptSeq && m.mode == modeNormal && (m.footer == "" || m.footer == view.ReadingStop) {
			m.footer, m.warn = view.StopMoved, false
		}
		return
	}
	switch {
	case err != nil:
		m.footer, m.warn = ui.SafeLine(view.Safe(err.Error())), true
		m.note(m.footer)
		return
	case code != 0:
		m.footer, m.warn = ui.SafeLine(view.CLIReason(out, view.WebPreviewFailed)), true
		m.note(m.footer)
		return
	}
	final := a
	final.Preview = nil
	m.footer = ""
	m.confirm, m.confirmObj, m.mode, m.confirmAt = &final, obj, modeConfirm, time.Time{}
	if !view.StopRisky(out) {
		return
	}
	var risks []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, view.StopUnsaved) || strings.HasPrefix(l, view.StopOwn) {
			risks = append(risks, l)
		}
	}
	final.Argv = append(slices.Clone(a.Argv), "--force")
	m.confirmObj = ui.SafeLine(obj + " (" + strings.Join(risks, "; ") + ")")
	m.confirmAt = m.o.Now()
}
