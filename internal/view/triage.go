package view

import (
	"context"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/ui"
)

// ScreenTriage is the conversation triage view (a TUI screen, like home):
// every conversation with its marks, to put each in a project, rename,
// mark and archive them, many at once.
const ScreenTriage ScreenID = "triage"

// Triage tabs: the quick filters. The current project's tab is
// TabProjectPrefix and its id (Params.ID), shown when one is known.
const (
	TabProjectPrefix = "project "
	TabOpen          = conv.MarkOpen
	TabImportant     = conv.MarkImportant
	TabArchived      = conv.StateArchived
)

// Action ids of the triage view.
const (
	ActionMove      = "agents.move"
	ActionImportant = "agents.mark.important"
	ActionOpen      = "agents.mark.open"
	ActionUnarchive = "agents.unarchive"
	ActionArchive   = "agents.archive"
)

// Triage is the triage view's data: the conversations of its rows (by
// id) and the projects a move can go to.
type Triage struct {
	Convs    map[string]HomeConv
	Projects []string
}

// TriageGlyph is the marker column of c: ◆ important, ◇ open.
func TriageGlyph(c HomeConv) string {
	g := ""
	if c.Important {
		g += conv.GlyphImportant
	}
	if c.Open {
		g += conv.GlyphOpen
	}
	return g
}

// triageTabs are the quick filters; project is the current project ("":
// none).
func triageTabs(project string) []string {
	ts := []string{TabAll}
	if project != "" {
		ts = append(ts, TabProjectPrefix+project)
	}
	return append(ts, Unassigned, TabOpen, TabImportant, TabArchived)
}

// triageKeep reports whether c is on tab.
func triageKeep(tab, project string, c HomeConv) bool {
	if tab == TabArchived {
		return c.Archived
	}
	if c.Archived {
		return false
	}
	switch {
	case strings.HasPrefix(tab, TabProjectPrefix):
		return c.Project == project
	case tab == Unassigned:
		return c.Project == ""
	case tab == TabOpen:
		return c.Open
	case tab == TabImportant:
		return c.Important
	}
	return true
}

// triageScreen lists every conversation (removed ones aside), newest
// first, on the tab p.Tab; p.ID is the current project.
func triageScreen(ctx context.Context, src Source, p Params) (Screen, error) {
	s := Screen{ID: ScreenTriage, Title: ScreenTriage.Title(), Subtitle: TriageSubtitle, Tabs: triageTabs(p.ID), Tab: TabAll,
		Columns: []string{"", "CONVERSATION", "TOOL", "PROJECT", "STATE", "AGE"}, LoadedAt: src.Now()}
	for _, t := range s.Tabs {
		if strings.EqualFold(p.Tab, t) {
			s.Tab = t
		}
	}
	d, err := src.Tasks(ctx)
	if err != nil {
		return failed(s, err, FixAgents)
	}
	t := &Triage{Convs: map[string]HomeConv{}}
	if wd, err := src.Workspace(ctx); err == nil {
		t.Projects = NewTaskProjects(wd)
	} else if cancelled(err) {
		return Screen{}, err
	}
	now := src.Now()
	var cs []HomeConv
	for _, c := range d.Convs {
		state := d.States[c.ID]
		if state == "" {
			state = StateOf(c)
		}
		hc := HomeConv{ID: c.ID, Label: d.Label(c), Tool: ui.SafeLine(c.Tool), Project: ui.SafeLine(c.Project), State: state,
			At: d.LastActive(c), Live: LiveState(state), Accounts: d.AccountTools[c.Tool],
			Title: d.Titles[c.ID].Title, Open: conv.Open(c), Important: conv.Important(c), Archived: convArchived(d, c)}
		if hc.Archived {
			hc.State = conv.StateArchived
		}
		if triageKeep(s.Tab, p.ID, hc) {
			cs = append(cs, hc)
		}
	}
	slices.SortStableFunc(cs, func(a, b HomeConv) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, c := range cs {
		t.Convs[c.ID] = c
		pr := c.Project
		if pr == "" {
			pr = "—"
		}
		s.Rows = append(s.Rows, Row{ID: c.ID, Cells: []string{TriageGlyph(c), c.Label, c.Tool, pr, c.State, ShortAge(now.Sub(c.At))},
			State: State{c.State, ConvTone(c.State)}, Actions: TriageActions(c, []HomeConv{c})})
	}
	if len(s.Rows) == 0 {
		s.Empty = TriageEmpty
	}
	s.Triage = t
	return s, nil
}

// TriageActions are the actions of the triage view: resume (Enter) and
// rename (r) of the current conversation cur, then move (m), important
// (*), open (o), archive (d) and unarchive (u) of the targets (the
// selection, else cur). A mark that every target has is cleared.
func TriageActions(cur HomeConv, targets []HomeConv) []Action {
	ids := make([]string, len(targets))
	allImp, allOpen, anyLive, anyArch := true, true, false, false
	for i, c := range targets {
		ids[i] = c.ID
		allImp, allOpen = allImp && c.Important, allOpen && c.Open
		anyLive, anyArch = anyLive || !c.Archived, anyArch || c.Archived
	}
	with := func(words ...string) []string { return append(append([]string(nil), words...), ids...) }
	imp := Action{ID: ActionImportant, Label: "Mark important", Key: "*", Argv: append(with("agents", "mark"), conv.MarkImportant), Mode: ModeRun, Web: ModeShow}
	if allImp {
		imp.Label, imp.Argv = "Unmark important", append(with("agents", "mark"), "-"+conv.MarkImportant)
	}
	open := Action{ID: ActionOpen, Label: "Mark open", Key: "o", Argv: append(with("agents", "mark"), conv.MarkOpen), Mode: ModeRun, Web: ModeShow}
	if allOpen {
		open.Label, open.Argv = "Mark done", append(with("agents", "mark"), "done")
	}
	as := []Action{resumeAction(cur.ID), RenameAction(cur.ID),
		{ID: ActionMove, Label: "Move to project", Key: "m", Argv: with("agents", "move"), Mode: ModeRun, Web: ModeShow}, imp, open}
	if anyLive {
		as = append(as, Action{ID: ActionArchive, Label: "Archive conversation", Key: "d", Argv: with("agents", "archive"), Mode: ModeRun, Web: ModeConfirm})
	}
	if anyArch {
		as = append(as, Action{ID: ActionUnarchive, Label: "Unarchive", Key: "u", Argv: with("agents", "unarchive"), Mode: ModeRun, Web: ModeShow})
	}
	return as
}

// MoveTo is a move action completed with its project ("" is none).
func MoveTo(a Action, project string) Action {
	if project == "" {
		project = "none"
	}
	return a.WithFlag("--project=" + project)
}

// ConvsObject is how a question names n conversations.
func ConvsObject(n int) string { return ui.Plural(n, "conversation", "conversations") }
