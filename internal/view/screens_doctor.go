package view

import (
	"context"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/ui"
)

// DoctorTone is the tone of a doctor status word as the CLI prints it: ok,
// warn, CRIT, ? (could not tell: it needs attention) and skip (not
// applicable here).
func DoctorTone(status string) Tone {
	switch status {
	case "ok":
		return ToneOK
	case "CRIT":
		return ToneCrit
	case "skip":
		return ToneIdle
	}
	return ToneWarn
}

// DoctorWord is the verdict of rs: broken when any check is crit, needs
// attention when any is warn or unknown, else all ok.
func DoctorWord(rs []DoctorResult) string {
	word := VerdictOK
	for _, r := range rs {
		switch DoctorTone(r.Status) {
		case ToneCrit:
			return VerdictBroken
		case ToneWarn:
			word = VerdictAttention
		}
	}
	return word
}

// doctorJumps map a check id prefix to the screen with its fixing action.
var doctorJumps = []struct {
	prefix string
	screen ScreenID
}{
	{"workspace.", ScreenWorkspaces},
	{"agents.", ScreenTasks},
}

// DoctorJump is the screen that has the action fixing check checkID;
// false when there is none (Enter then shows the fix command).
func DoctorJump(checkID string) (ScreenID, bool) {
	for _, j := range doctorJumps {
		if strings.HasPrefix(checkID, j.prefix) {
			return j.screen, true
		}
	}
	return "", false
}

// doctorScreen runs every doctor check, only when asked (Fetch: on entry
// and r, never on a timer). LoadedAt is when they ran (zero: not run), so a
// surface shows the result's age.
func doctorScreen(ctx context.Context, src Source, p Params) (Screen, error) {
	s := Screen{ID: ScreenDoctor, Title: ScreenDoctor.Title(), Subtitle: DoctorSubtitle, Columns: []string{"CHECK", "STATE"}}
	if !p.Fetch {
		s.Empty = DoctorNotRun
		return s, nil
	}
	s.LoadedAt = src.Now()
	rs, err := src.Doctor(ctx, "")
	if err != nil {
		return failed(s, err, FixDoctor)
	}
	if len(rs) > 0 { // no verdict beside "No checks ran."
		word := DoctorWord(rs)
		s.Header = &Pill{Label: word, State: State{word, VerdictTone(word)}}
	}
	var sel *DoctorResult
	for i, r := range rs {
		s.Rows = append(s.Rows, checkRow(r))
		if p.ID != "" && r.ID == p.ID {
			sel = &rs[i]
		}
	}
	if len(s.Rows) == 0 {
		s.Empty = DoctorEmpty
	}
	if sel != nil {
		word := ui.SafeLine(sel.Status)
		s.Detail = &Detail{Title: Safe(sel.Title), Fields: []Field{{"State", word}, {"Check", ui.SafeLine(sel.ID)},
			{"Evidence", Safe(sel.Evidence)}, {"Fix", Safe(sel.Fix)}}}
	}
	return s, nil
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
