package view

import (
	"context"
	"time"

	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// HistoryPage is how many events one page of the History list shows.
const HistoryPage = 200

// absTime is a time in a detail: absolute, with its zone.
func absTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02 15:04:05 MST")
}

// History actions (spec §5.6). Event ids are digits (history's own).

// undoAction undoes event id. One that gives approvals back (regrants) is
// asked about by the CLI on a terminal, so the TUI hands off and the web
// refuses, as the CLI refuses without a terminal; so does one whose
// regrants could not be checked (unchecked).
func undoAction(id string, regrants []string, unchecked bool) Action {
	a := Action{ID: "history.undo", Label: "Undo", Key: "", Argv: withArg([]string{"undo"}, id), Mode: ModeRun, Web: ModeConfirm,
		Preview: argThen([]string{"history", "show"}, id, "--json")}
	switch {
	case unchecked:
		a.Mode = ModeHandoff
		a.WebDisabled = undoRegrantsUnchecked(id)
	case len(regrants) > 0:
		a.Mode = ModeHandoff
		a.WebDisabled = undoRegrants(id, regrants)
	}
	return a
}

func restoreAction(id string) Action {
	return Action{ID: "history.restore", Label: "Restore", Key: "", Argv: withArg([]string{"history", "restore"}, id),
		Mode: ModeHandoff, Web: ModeShow}
}

// undoable reports an event undo can be offered for: not undone, and not
// itself an undo or a restore (as a bare cairn undo judges).
func undoable(e HistoryEvent) bool {
	return !e.Undone && e.Kind != history.KindUndo && e.Kind != history.KindRestore && !history.RecordOnly(e.Kind)
}

// eventActions are the keys of event e; regrants nil means they could not
// be checked.
func eventActions(e HistoryEvent, regrants map[string][]string) []Action {
	var out []Action
	if undoable(e) {
		out = append(out, undoAction(e.ID, regrants[e.ID], regrants == nil))
	}
	if history.RecordOnly(e.Kind) {
		return out
	}
	return append(out, restoreAction(e.ID))
}

func historyScreen(ctx context.Context, src Source, p Params) (Screen, error) {
	s := Screen{ID: ScreenHistory, Title: ScreenHistory.Title(), Subtitle: HistorySubtitle,
		Columns: []string{"TIME", "CHANGE"}, LoadedAt: src.Now()}
	limit := HistoryPage * (max(p.More, 0) + 1)
	hj, err := src.History(ctx, limit+1)
	if err != nil {
		return failed(s, err, FixHistory)
	}
	evs := hj.Events
	if len(evs) > limit {
		evs, s.More = evs[:limit], true
	}
	var ids []string
	for _, e := range evs {
		if undoable(e) {
			ids = append(ids, e.ID)
		}
	}
	if p.ID != "" {
		ids = append(ids, p.ID)
	}
	regrants := map[string][]string{}
	if len(ids) > 0 {
		regrants, err = src.Regrants(ctx, ids)
		if cancelled(err) {
			return Screen{}, err
		}
		if err != nil {
			// Unchecked regrants (nil): every undo hands off to the CLI,
			// which asks.
			s.Problems = append(s.Problems, Problem{Msg: "cannot tell which undo gives approvals back: " + Safe(err.Error()), Fix: FixHistory})
			regrants = nil
		} else if regrants == nil {
			regrants = map[string][]string{}
		}
	}
	now := src.Now()
	for _, e := range evs {
		r := Row{ID: e.ID, Cells: []string{Ago(now, e.TS), Safe(e.Summary)}, Sub: Safe(e.Kind), Actions: eventActions(e, regrants)}
		if e.Undone {
			r.Pills = append(r.Pills, Pill{Label: WordUndone, State: State{WordUndone, ToneIdle}})
		}
		if e.Latest {
			r.Pills = append(r.Pills, Pill{Label: WordLatest, State: State{WordLatest, ToneInfo}})
		}
		s.Rows = append(s.Rows, r)
	}
	if len(s.Rows) == 0 {
		s.Empty = HistoryEmpty
	}
	if p.ID != "" {
		sh, err := src.HistoryShow(ctx, p.ID)
		if cancelled(err) {
			return Screen{}, err
		}
		if err != nil {
			s.Problems = append(s.Problems, Problem{Msg: Safe(err.Error()), Fix: FixHistory, Crit: true})
			return s, nil
		}
		s.Detail = eventDetail(sh, regrants)
	}
	return s, nil
}

// eventDetail is history show of one event: its time (absolute), kind and
// origin, and each file's redacted diff.
func eventDetail(sh HistoryShowJSON, regrants map[string][]string) *Detail {
	e := sh.HistoryEvent
	det := &Detail{Title: Safe(e.Summary), Actions: eventActions(e, regrants),
		Fields: []Field{{"Time", absTime(e.TS)}, {"Kind", Safe(e.Kind)}, {"Event", ui.SafeLine(e.ID)}}}
	if e.Origin != "" {
		det.Fields = append(det.Fields, Field{"Origin", Safe(e.Origin)})
	}
	for _, f := range sh.Files {
		det.Sections = append(det.Sections, Section{Title: ui.SafeLine(f.Path), Code: true, Lines: textLines(f.Diff)})
	}
	return det
}
