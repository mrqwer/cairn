package view

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/ui"
)

// KnowledgePage is how many notes one page of the Knowledge list shows.
const KnowledgePage = 500

// maxSkipProblems bounds the skipped notes listed one by one.
const maxSkipProblems = 3

// TabAll is the chip that shows every type.
const TabAll = "all"

// KnowledgeChips are the type chips of the Knowledge screen (spec §5.4).
var KnowledgeChips = []string{TabAll, knowledge.TypeDecision, knowledge.TypeRunbook, knowledge.TypeHowTo,
	knowledge.TypeRecord, knowledge.TypeIncident, knowledge.TypeNote}

// Knowledge actions (spec §5.4).

func confirmNoteAction(ref string) Action {
	return Action{ID: "knowledge.confirm", Label: "Still true", Key: "c", Argv: withArg([]string{"knowledge", "confirm"}, ref),
		Mode: ModeRun, Web: ModeConfirm}
}

func editNoteAction(ref string) Action {
	return Action{ID: "knowledge.edit", Label: "Edit", Key: "e", Argv: withArg([]string{"knowledge", "edit"}, ref),
		Mode: ModeHandoff, Web: ModeShow}
}

func archiveNoteAction(ref string) Action {
	return Action{ID: "knowledge.archive", Label: "Archive", Key: "z", Argv: withArg([]string{"knowledge", "archive"}, ref),
		Mode: ModeRun, Web: ModeConfirm}
}

// noteActions are the keys of a note; confirm only when it is stale.
func noteActions(ref string, stale bool) []Action {
	var out []Action
	if stale {
		out = append(out, confirmNoteAction(ref))
	}
	return append(out, editNoteAction(ref), archiveNoteAction(ref))
}

func knowledgeScreen(ctx context.Context, src Source, p Params) (Screen, error) {
	s := Screen{ID: ScreenKnowledge, Title: ScreenKnowledge.Title(), Subtitle: KnowledgeSubtitle,
		Tabs: KnowledgeChips, Tab: TabAll, Columns: []string{"NOTE"}, LoadedAt: src.Now()}
	for _, tb := range s.Tabs {
		if strings.EqualFold(p.Tab, tb) {
			s.Tab = tb
		}
	}
	var f knowledge.Filter
	if s.Tab != TabAll {
		f.Type = s.Tab
	}
	var (
		sums  []knowledge.Summary
		skips []knowledge.Skip
		err   error
	)
	query := strings.TrimSpace(p.Query)
	if query != "" {
		var kj KnowledgeJSON
		kj, err = src.FindNotes(ctx, query)
		for _, h := range kj.Hits {
			sums = append(sums, h.Summary)
		}
		skips = kj.Skipped
	} else {
		sums, skips, err = src.Notes(ctx, f)
	}
	if err != nil {
		return failed(s, err, FixKnowledge)
	}
	for i, sk := range knowledge.RedactedSkips(skips) {
		if i == maxSkipProblems {
			s.Problems = append(s.Problems, Problem{Msg: ui.Plural(len(skips)-i, "more note", "more notes") + " skipped", Fix: FixKnowledge})
			break
		}
		s.Problems = append(s.Problems, Problem{Msg: "skipped " + Safe(sk.Ref) + ": " + Safe(sk.Reason), Fix: FixKnowledge})
	}
	if f.Type != "" {
		kept := sums[:0:0]
		for _, sm := range sums {
			if sm.Type == f.Type {
				kept = append(kept, sm)
			}
		}
		sums = kept
	}
	limit := KnowledgePage * (max(p.More, 0) + 1)
	if len(sums) > limit {
		sums, s.More = sums[:limit], true
	}
	for _, sm := range sums {
		r := Row{ID: sm.Ref, Cells: []string{Safe(sm.Title)},
			Sub: ui.SafeLine(sm.Type) + " · " + ui.SafeLine(sm.Project), Actions: noteActions(sm.Ref, sm.Stale)}
		if sm.Stale {
			r.Pills = []Pill{stalePill()}
		}
		s.Rows = append(s.Rows, r)
	}
	st, err := src.Staleness(ctx, f)
	if cancelled(err) {
		return Screen{}, err
	}
	if err != nil {
		s.Problems = append(s.Problems, Problem{Msg: "cannot check which notes are stale: " + Safe(err.Error()), Fix: FixKnowledge})
	} else {
		s = WithStaleness(s, st)
	}
	if len(s.Rows) == 0 {
		s.Empty = NothingMatches
		if query == "" && s.Tab == TabAll {
			root, err := src.NotesRoot(ctx)
			if cancelled(err) {
				return Screen{}, err
			}
			s.Empty = knowledgeEmpty(root)
		}
	}
	if p.ID != "" {
		det, stale, err := noteDetail(ctx, src, p.ID)
		if cancelled(err) {
			return Screen{}, err
		}
		if err != nil {
			s.Problems = append(s.Problems, Problem{Msg: Safe(err.Error()), Fix: "cairn knowledge ls", Crit: true})
			return s, nil
		}
		if stale == nil {
			stale = staleWhy(st)[p.ID]
		}
		if stale != nil {
			b := State{StaleMark, ToneWarn}
			det.Sections = append([]Section{{Banner: &b, Lines: []string{"Check if still true: " + *stale}}}, det.Sections...)
		}
		det.Actions = noteActions(p.ID, stale != nil)
		s.Detail = det
	}
	return s, nil
}

// staleWhy maps each stale note of st to why it is stale.
func staleWhy(st KnowledgeStatusJSON) map[string]*string {
	out := map[string]*string{}
	for _, it := range st.Items {
		why := Safe(it.StaleWhy)
		out[it.Ref] = &why
	}
	return out
}

// WithStaleness is s (a Knowledge list) with the check pill on each note
// st reports stale, and confirm among its keys: the list can be shown
// before the staleness load finishes.
func WithStaleness(s Screen, st KnowledgeStatusJSON) Screen {
	stale := staleWhy(st)
	rows := make([]Row, len(s.Rows))
	for i, r := range s.Rows {
		if stale[r.ID] != nil {
			r.Pills = []Pill{stalePill()}
			r.Actions = noteActions(r.ID, true)
		}
		rows[i] = r
	}
	s.Rows = rows
	n := st.Stale
	s.StaleCount = &n
	return s
}

func stalePill() Pill { return Pill{Label: StaleMark, State: State{StaleMark, ToneWarn}} }

// noteDetail is the detail of note ref: type, project and times, the body
// (redacted), and its anchors with their state words; stale is why the note
// is stale, nil when it is not.
func noteDetail(ctx context.Context, src Source, ref string) (*Detail, *string, error) {
	n, err := src.Note(ctx, ref)
	if errors.Is(err, knowledge.ErrNotFound) {
		return nil, nil, fmt.Errorf("no note %s", ref)
	}
	if err != nil {
		return nil, nil, err
	}
	det := &Detail{Title: Safe(n.Title), Fields: []Field{{"Type", ui.SafeLine(n.Type)}, {"Project", ui.SafeLine(n.Project)},
		{"Updated", absTime(n.Updated)}}}
	det.Sections = append(det.Sections, Section{Title: NoteTitle, Code: true, Lines: textLines(n.Body)})
	var anchors []string
	for _, a := range n.Anchors {
		line := anchorTarget(a) + "  " + ui.SafeLine(a.State)
		if a.Why != "" {
			line += "  " + Safe(a.Why)
		}
		anchors = append(anchors, line)
	}
	det.Sections = append(det.Sections, Section{Title: AnchoredTitle, Lines: anchors})
	var stale *string
	if n.Stale {
		why := Safe(n.StaleWhy)
		stale = &why
	}
	return det, stale, nil
}

// anchorTarget is "project:path[:start-end][ symbol]".
func anchorTarget(a knowledge.AnchorState) string {
	t := ui.SafeLine(a.Target)
	switch len(a.Lines) {
	case 1:
		t += fmt.Sprintf(":%d", a.Lines[0])
	case 2:
		t += fmt.Sprintf(":%d-%d", a.Lines[0], a.Lines[1])
	}
	if a.Symbol != "" {
		t += " " + ui.SafeLine(a.Symbol)
	}
	return t
}

// textLines is free text as the lines of a text view: redacted and made
// safe, trailing newlines dropped.
func textLines(s string) []string {
	s = strings.TrimRight(ui.SafeText(index.Redact(ui.SafeText(s))), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
