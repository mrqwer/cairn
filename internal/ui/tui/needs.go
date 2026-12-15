package tui

import (
	"bytes"
	"encoding/json"
	"slices"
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
// --json: its output and exit code). The answer then asks y/N, naming the
// command on screen, and runs exactly the argv the CLI printed (its token
// answers that prompt only); a refusal, or an approve the CLI does not
// offer, says why in the footer and runs nothing.
func (m *Model) SetPrompt(a view.Action, out []byte, code int, err error) {
	fail := func(msg string) {
		m.footer, m.warn = ui.SafeLine(msg), true
		m.note(m.footer)
	}
	switch {
	case err != nil:
		fail(view.Safe(err.Error()))
		return
	case code != 0:
		msg := view.PromptGone
		for _, l := range strings.Split(string(out), "\n") {
			if l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "cairn:")); l != "" {
				msg = l
				break
			}
		}
		fail(msg)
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
	// Only the answer to this conversation, as the CLI printed it.
	if len(argv) != 6 || !slices.Equal(argv[:3], []string{"cairn", "agent", verb}) || !slices.Contains(a.Argv, argv[3]) || argv[4] != "--prompt" {
		if verb == "approve" && len(j.Deny) > 0 {
			fail(view.ApproveOff)
			return
		}
		fail(view.PromptGone)
		return
	}
	final := a
	final.Argv, final.Preview = argv[1:], nil
	obj := "\"" + j.Command + "\""
	if it, ok := m.homeSel(); ok && it.kind == itemConv && it.c.ID == j.ID {
		obj += " (" + view.ToolAt(it.c) + " · " + it.c.Label + ")"
	}
	m.footer = ""
	m.confirm, m.confirmObj, m.mode = &final, ui.SafeLine(obj), modeConfirm
}
