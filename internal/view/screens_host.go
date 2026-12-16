package view

import (
	"context"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/ui"
)

// hostApplyAction applies the host settings: it needs root, so sudo asks in
// the real terminal (handoff) and the web only shows the command.
func hostApplyAction() Action {
	return Action{ID: "host.apply", Label: "Apply", Key: "", Argv: []string{"host", "apply"}, Mode: ModeHandoff, Web: ModeShow}
}

// checkRow is a doctor check as a row: title and status word, the evidence
// and fix below.
func checkRow(r DoctorResult) Row {
	var sub []string
	if r.Evidence != "" {
		sub = append(sub, Safe(r.Evidence))
	}
	if r.Fix != "" {
		sub = append(sub, "fix: "+Safe(r.Fix))
	}
	word := ui.SafeLine(r.Status)
	return Row{ID: ui.SafeLine(r.ID), Cells: []string{Safe(r.Title), word}, State: State{word, DoctorTone(r.Status)},
		Sub: strings.Join(sub, " · ")}
}

// hostScreen is the sleep policy (read-only text, as the slider is until
// U5), the files cairn would write, and the host checks. The plan detects
// the machine and runs the sleep checks, so the plan, its blockers and the
// checks load only when asked (Fetch: entry and r, never a poller's
// reload); without it the sleep policy comes from the settings.
func hostScreen(ctx context.Context, src Source, p Params) (Screen, error) {
	s := Screen{ID: ScreenHost, Title: ScreenHost.Title(), Subtitle: HostSubtitle, Columns: []string{"CHECK", "STATE"},
		LoadedAt: src.Now()}
	det := &Detail{Title: SleepPolicyTitle}
	s.Detail = det
	// Apply is offered once the screen loaded and, with the plan known,
	// only when it has something to write or root's copy is stale.
	offer := func() {
		s.Actions, det.Actions = []Action{hostApplyAction()}, []Action{hostApplyAction()}
	}
	if !p.Fetch {
		ss, err := src.Settings(ctx)
		if err != nil {
			return failed(s, err, FixSettings)
		}
		for _, st := range ss {
			if strings.HasPrefix(st.Key, "host.sleep.") {
				det.Fields = append(det.Fields, Field{ui.SafeLine(st.Key), Safe(st.Value)})
			}
		}
		det.Sections = append(det.Sections, Section{Title: HostFilesTitle, Lines: []string{HostFilesNotLoaded}})
		offer()
		s.Empty = HostChecksNotRun
		return s, nil
	}
	hp, err := src.HostPlan(ctx)
	if err != nil {
		return failed(s, err, FixHost)
	}
	for _, b := range hp.Blockers {
		s.Problems = append(s.Problems, Problem{Msg: HostRefused + Safe(b), Fix: FixHost, Crit: true})
	}
	if hp.Stale {
		s.Problems = append(s.Problems, Problem{Msg: HostStale, Fix: FixHostApply})
	}
	pending := hp.Stale
	for _, a := range append(append([]HostActionJSON(nil), hp.Actions...), hp.Root...) {
		pending = pending || a.Pending
	}
	if pending {
		offer()
	}
	for _, st := range hp.Sleep {
		det.Fields = append(det.Fields, Field{ui.SafeLine(st.Key), Safe(st.Value)})
	}
	det.Sections = append(det.Sections, Section{Title: HostFilesTitle, Lines: []string{HostFilesNote}})
	files := 0
	for _, a := range append(append([]HostActionJSON(nil), hp.Actions...), hp.Root...) {
		if a.Kind != "WriteFile" || !a.Pending {
			continue
		}
		files++
		det.Sections = append(det.Sections, Section{Title: ui.SafeLine(a.Path), Code: true, Lines: textLines(a.Content)})
	}
	if files == 0 {
		det.Sections[0].Lines = []string{HostNoFiles}
	}
	rs, err := src.Doctor(ctx, "host")
	if cancelled(err) {
		return Screen{}, err
	}
	if err != nil {
		s.Problems = append(s.Problems, Problem{Msg: "cannot run the host checks: " + Safe(err.Error()), Fix: FixHost, Crit: true})
		return s, nil
	}
	for _, r := range rs {
		s.Rows = append(s.Rows, checkRow(r))
	}
	if len(s.Rows) == 0 {
		s.Empty = DoctorEmpty
	}
	return s, nil
}
