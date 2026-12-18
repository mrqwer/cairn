package view

import (
	"context"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/ui"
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
		Columns: []string{"", "CONVERSATION", "TOOL", "PROJECT", "STATE", "CTX", "⟲", "AGE"}, LoadedAt: src.Now()}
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
	wd, werr := src.Workspace(ctx)
	if werr == nil {
		t.Projects = NewTaskProjects(wd)
	} else if cancelled(werr) {
		return Screen{}, werr
	}
	now := src.Now()
	var cs []HomeConv
	for _, hc := range AllConvs(d) {
		if werr == nil && wd.WS != nil {
			_, _, hc.Bound = BindingOf(wd.WS, hc.ID)
		}
		if triageKeep(s.Tab, p.ID, hc) {
			cs = append(cs, hc)
		}
	}
	for _, c := range cs {
		t.Convs[c.ID] = c
		pr := c.Project
		if pr == "" {
			pr = "—"
		}
		g, tone := c.Glyph()
		s.Rows = append(s.Rows, Row{ID: c.ID, Cells: []string{TriageGlyph(c), c.Label, c.Tool, pr, c.State, c.Ctx.CtxCell(), c.Ctx.CompactCell(), ShortAge(now.Sub(c.At))},
			State: State{c.State, tone}, Glyph: g, Pills: ctxPills(c.Ctx), Actions: TriageActions(c, []HomeConv{c})})
	}
	if len(s.Rows) == 0 {
		s.Empty = TriageEmpty
	}
	s.Triage = t
	return s, nil
}

// AllConvs are the conversations of d as the triage view shows them
// (archived ones too, with the archived state), newest first; ties by id.
func AllConvs(d TasksData) []HomeConv {
	cs := make([]HomeConv, 0, len(d.Convs))
	for _, c := range d.Convs {
		state := d.States[c.ID]
		if state == "" {
			state = StateOf(c)
		}
		hc := HomeConv{ID: c.ID, Label: d.Label(c), Tool: ui.SafeLine(c.Tool), Project: ui.SafeLine(c.Project), State: state,
			At: d.LastActive(c), Live: LiveState(state), Accounts: d.AccountTools[c.Tool],
			Title: d.Titles[c.ID].Title, Open: conv.Open(c), Important: conv.Important(c), Archived: convArchived(d, c),
			Task: c.Task, Account: ui.SafeLine(c.Account), Rev: conv.Rev(c), Cwd: c.Cwd,
			Observed: d.Observed[c.ID], Ctx: CtxOf(d.Ctx, c.ID), Route: d.Routes.Hint(c.Tool, c.Account)}
		if hc.Archived {
			hc.State = conv.StateArchived
		}
		cs = append(cs, hc)
	}
	slices.SortStableFunc(cs, func(a, b HomeConv) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return cs
}

// TriageActions are the actions of the triage view: resume (Enter) and
// rename (r) of the current conversation cur, then move (m), important
// (*), open (o), archive (d) and unarchive (u) of the targets (the
// selection, else cur). A mark that every target has is cleared.
func TriageActions(cur HomeConv, targets []HomeConv) []Action {
	ids, revs := make([]string, len(targets)), make([]string, len(targets))
	var live, arch, liveRevs, archRevs []string
	allImp, allOpen := true, true
	for i, c := range targets {
		ids[i], revs[i] = c.ID, c.Rev
		allImp, allOpen = allImp && c.Important, allOpen && c.Open
		if c.Archived {
			arch, archRevs = append(arch, c.ID), append(archRevs, c.Rev)
		} else {
			live, liveRevs = append(live, c.ID), append(liveRevs, c.Rev)
		}
	}
	with := func(words ...string) []string { return append(append([]string(nil), words...), ids...) }
	imp := Action{ID: ActionImportant, Label: "Mark important", Key: "*", Argv: append(with("agent", "mark"), conv.MarkImportant), Mode: ModeRun, Web: ModeShow}
	if allImp {
		imp.Label, imp.Argv = "Unmark important", append(with("agent", "mark"), "-"+conv.MarkImportant)
	}
	open := Action{ID: ActionOpen, Label: "Mark open", Key: "o", Argv: append(with("agent", "mark"), conv.MarkOpen), Mode: ModeRun, Web: ModeShow}
	if allOpen {
		open.Label, open.Argv = "Mark done", append(with("agent", "mark"), "done")
	}
	as := []Action{resumeAction(cur.ID), withRev(RenameAction(cur.ID), cur.Rev),
		withRev(Action{ID: ActionMove, Label: "Move to project", Key: "m", Argv: with("agent", "move"), Mode: ModeRun, Web: ModeShow}, revs...),
		withRev(imp, revs...), withRev(open, revs...)}
	// Archive and unarchive name only the targets they change (an
	// archived one keeps its archive time).
	if len(live) > 0 {
		label := "Archive conversation"
		if len(live) > 1 {
			label = "Archive"
		}
		as = append(as, withRev(Action{ID: ActionArchive, Label: label, Key: "d", Argv: append([]string{"agent", "archive"}, live...), Mode: ModeRun, Web: ModeConfirm}, liveRevs...))
	}
	if len(arch) > 0 {
		as = append(as, withRev(Action{ID: ActionUnarchive, Label: "Unarchive", Key: "u", Argv: append([]string{"agent", "unarchive"}, arch...), Mode: ModeRun, Web: ModeShow}, archRevs...))
	}
	return as
}

// TriageShort are the triage keys' short footer words, in the order the
// footer keeps them when it is narrow.
var TriageShort = []KeyHelp{{"m", "move"}, {"*", "important"}, {"o", "open"}, {"d", "archive"},
	{"Enter", "go"}, {"Space", "select"}, {"r", "rename"}, {"u", "unarchive"}, {"x", "clear selection"}}

// maxNamed is how many conversations a question names before "+n more".
const maxNamed = 3

// ConvsObject is how a question names several conversations: their count
// and the first labels in quotes ("3 conversations: "a", "b", "c" +2
// more"); one conversation is ConvObject.
func ConvsObject(cs []HomeConv) string {
	if len(cs) == 1 {
		return ConvObject(cs[0])
	}
	var names []string
	for i, c := range cs {
		if i == maxNamed {
			names = append(names, "+"+itoa(len(cs)-maxNamed)+" more")
			break
		}
		names = append(names, "\""+c.Label+"\"")
	}
	return ui.Plural(len(cs), "conversation", "conversations") + ": " + strings.Join(names, ", ")
}

// Selected is the triage strip's count of the selected conversations.
func Selected(n int) string { return itoa(n) + " selected" }

// MoveTo is a move action completed with its project ("" is none).
func MoveTo(a Action, project string) Action {
	if project == "" {
		project = "none"
	}
	return a.WithFlag("--project=" + project)
}
