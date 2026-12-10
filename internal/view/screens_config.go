package view

import (
	"context"
	"strings"

	"github.com/mrqwer/cairn/internal/confighub"
	"github.com/mrqwer/cairn/internal/ui"
)

// HubTone is the tone of a confighub state word (spec §5.5): in-sync ok,
// pending info, unsupported (and released: cairn let the target go) idle,
// malformed and outside-roots crit, every other word warn. The word itself
// is always shown verbatim.
func HubTone(state string) Tone {
	switch state {
	case confighub.StateInSync:
		return ToneOK
	case confighub.StatePending:
		return ToneInfo
	case confighub.StateUnsupported, confighub.StateReleased:
		return ToneIdle
	case confighub.StateMalformed, confighub.StateOutsideRoots:
		return ToneCrit
	}
	return ToneWarn
}

// toneRank orders tones from calm to severe: a row's state is its most
// severe rendering.
func toneRank(t Tone) int {
	switch t {
	case ToneCrit:
		return 4
	case ToneWarn:
		return 3
	case ToneInfo:
		return 2
	case ToneIdle:
		return 1
	}
	return 0
}

// Agent config actions (spec §5.5). An item is "kind.id" (confighub's
// ref), which never starts with "-".

func configDiffAction(item string) Action {
	return Action{ID: "config.diff", Label: "Diff", Key: "d", Argv: withArg([]string{"config", "diff"}, item), Mode: ModeRead, Web: ModeRead}
}

// configApplyAction applies item, or every item when item is "".
func configApplyAction(item string) Action {
	if item == "" {
		return Action{ID: "config.apply", Label: "Apply", Key: "a", Argv: []string{"config", "apply"},
			Mode: ModeHandoff, Web: ModeConfirm, Preview: []string{"config", "diff", "--json"}, Yes: true}
	}
	return Action{ID: "config.apply", Label: "Apply", Key: "a", Argv: []string{"config", "apply", "--item", item},
		Mode: ModeHandoff, Web: ModeConfirm, Preview: argThen([]string{"config", "diff"}, item, "--json"), Yes: true}
}

func configTrustAction(item string) Action {
	return Action{ID: "config.trust", Label: "Trust", Key: "T", Argv: withArg([]string{"config", "trust"}, item),
		Mode: ModeHandoff, Web: ModeShow, Preview: argThen([]string{"config", "trust"}, item, "--preview", "--json")}
}

func configUntrustAction(item string) Action {
	return Action{ID: "config.untrust", Label: "Untrust", Key: "x", Argv: withArg([]string{"config", "untrust"}, item),
		Mode: ModeRun, Web: ModeConfirm}
}

func configAdoptAction() Action {
	return Action{ID: "config.adopt", Label: "Adopt", Key: "A", Argv: []string{"config", "adopt"}, Mode: ModeHandoff, Web: ModeShow}
}

// itemActions are the keys of item it: diff and apply always, trust when a
// rendering waits for an approval, untrust when one holds it.
func itemActions(it confighub.ItemReport) []Action {
	out := []Action{configDiffAction(it.ID), configApplyAction(it.ID)}
	trust, untrust := false, false
	for _, r := range it.Renderings {
		trust = trust || r.State == confighub.StateUntrusted || (r.Executable && !r.Trusted)
		untrust = untrust || (r.Executable && r.Trusted)
	}
	if trust {
		out = append(out, configTrustAction(it.ID))
	}
	if untrust {
		out = append(out, configUntrustAction(it.ID))
	}
	return out
}

func configScreen(ctx context.Context, src Source, p Params) (Screen, error) {
	s := Screen{ID: ScreenConfig, Title: ScreenConfig.Title(), Subtitle: ConfigSubtitle,
		Columns: []string{"ITEM", "TOOLS"}, LoadedAt: src.Now()}
	h, err := src.Hub(ctx, p.ID != "")
	if err != nil {
		return failed(s, err, FixConfig)
	}
	s.Actions = []Action{configAdoptAction()}
	if h.InventoryCorrupt {
		s.Problems = append(s.Problems, Problem{Msg: "cairn's record of the files it manages (managed.json) cannot be read; nothing is written until it is fixed",
			Fix: FixConfig, Crit: true})
	}
	for _, pr := range h.Problems {
		s.Problems = append(s.Problems, Problem{Msg: Safe(pr.String()), Fix: FixConfig, Crit: !pr.Warn})
	}
	for _, sk := range h.Report.Skipped {
		fix := ui.SafeLine(sk.Fix)
		if fix == "" {
			fix = FixConfig
		}
		s.Problems = append(s.Problems, Problem{Msg: ui.SafeLine(sk.Path) + ": " + Safe(sk.Reason), Fix: fix})
	}
	var sel *confighub.ItemReport
	for i, it := range h.Report.Items {
		r := Row{ID: it.ID, Cells: []string{ui.SafeLine(it.ID), ""}, Sub: ui.SafeLine(it.Layer) + " · " + ui.SafeLine(it.Source),
			Actions: itemActions(it)}
		var tools []string
		for j, rd := range it.Renderings {
			st := State{Word: ui.SafeLine(rd.State), Tone: HubTone(rd.State)}
			r.Pills = append(r.Pills, Pill{Label: ui.SafeLine(rd.Tool) + " " + st.Word, State: st})
			tools = append(tools, ui.SafeLine(rd.Tool)+" "+st.Word)
			if j == 0 || toneRank(st.Tone) > toneRank(r.State.Tone) {
				r.State = st
			}
		}
		r.Cells[1] = strings.Join(tools, ", ")
		s.Rows = append(s.Rows, r)
		if it.ID == p.ID {
			sel = &h.Report.Items[i]
		}
	}
	if len(s.Rows) == 0 {
		s.Empty = ConfigEmpty
	}
	if p.ID != "" {
		if sel == nil {
			s.Problems = append(s.Problems, Problem{Msg: "no config item " + Safe(p.ID), Fix: "cairn config status", Crit: true})
			return s, nil
		}
		s.Detail = itemDetail(*sel)
	}
	return s, nil
}

// itemDetail is item it per rendering: the target (path#key), ownership,
// trusted yes|no, the fix, and the redacted diff as code.
func itemDetail(it confighub.ItemReport) *Detail {
	det := &Detail{Title: ui.SafeLine(it.ID), Actions: itemActions(it),
		Fields: []Field{{"Kind", ui.SafeLine(it.Kind)}, {"Layer", ui.SafeLine(it.Layer)}, {"Source", ui.SafeLine(it.Source)}}}
	for _, r := range it.Renderings {
		target := ui.SafeLine(r.Path)
		if r.Key != "" {
			target += "#" + ui.SafeLine(r.Key)
		}
		st := State{Word: ui.SafeLine(r.State), Tone: HubTone(r.State)}
		lines := []string{"ownership: " + ui.SafeLine(r.Ownership), "trusted: " + yesNo(r.Trusted)}
		if r.Fix != "" {
			lines = append(lines, "fix: "+Safe(r.Fix))
		}
		det.Sections = append(det.Sections, Section{Title: ui.SafeLine(r.Tool) + " " + target, Lines: lines,
			Pills: []Pill{{Label: ui.SafeLine(r.Tool) + " " + st.Word, State: st}}})
		if r.Diff != "" {
			det.Sections = append(det.Sections, Section{Title: DiffTitle, Code: true, Lines: textLines(r.Diff)})
		}
	}
	return det
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
