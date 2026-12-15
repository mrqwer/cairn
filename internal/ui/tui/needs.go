package tui

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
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
	switch {
	case err != nil:
		fail(view.Safe(err.Error()))
		return
	case code != 0:
		fail(cliReason(out, view.PromptGone))
		return
	}
	var j struct {
		ID      string   `json:"id"`
		Tool    string   `json:"tool"`
		Command string   `json:"command"`
		Approve []string `json:"approve"`
		Deny    []string `json:"deny"`
	}
	if i, k := bytes.IndexByte(out, '{'), bytes.LastIndexByte(out, '}'); i < 0 || k < i || json.Unmarshal(out[i:k+1], &j) != nil {
		fail(view.PromptGone)
		return
	}
	argv, verb := j.Approve, "approve"
	if a.ID == view.ActionDeny {
		argv, verb = j.Deny, "deny"
	}
	// Only the answer to this conversation, word by word as the CLI printed it.
	if j.ID != c.ID || len(argv) != 6 || argv[0] != "cairn" || argv[1] != "agent" || argv[2] != verb ||
		argv[3] != j.ID || argv[4] != "--prompt" || argv[5] == "" {
		if verb == "approve" && len(j.Approve) == 0 && len(j.Deny) > 0 {
			fail(view.ApproveOff)
			return
		}
		fail(view.PromptGone)
		return
	}
	final := a
	final.Argv, final.Preview = argv[1:], nil
	m.footer = ""
	m.confirm, m.confirmObj, m.mode = &final, ui.SafeLine("\""+j.Command+"\" in "+view.ConvObject(c)), modeConfirm
	m.confirmAt = m.o.Now()
}

// cliReason is the first line of a cairn command's output without its
// "cairn:" prefix (why it refused), else def.
func cliReason(out []byte, def string) string {
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "cairn:")); l != "" {
			return l
		}
	}
	return def
}
