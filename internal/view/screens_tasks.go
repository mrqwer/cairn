package view

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// TaskPill is the state of task t (spec §5.3, first match): a waiting
// conversation; an open task whose project session is known to be gone;
// a working or starting conversation; in review; done or abandoned; else
// stopped. states are its conversations' state words. Without a known
// session list (tmux unreadable) "session lost" is never derived.
func TaskPill(t task.Task, states []string, sessionPresent, sessionKnown bool) State {
	has := func(words ...string) bool {
		for _, s := range states {
			for _, w := range words {
				if s == w {
					return true
				}
			}
		}
		return false
	}
	switch {
	case has(conv.StateWaiting):
		return State{WordWaitingForYou, ToneWarn}
	case t.Status == task.StatusOpen && sessionKnown && !sessionPresent:
		return State{WordSessionLost, ToneCrit}
	case has(conv.StateWorking, conv.StateStarting):
		return State{WordWorking, ToneInfo}
	case t.Status == task.StatusReview:
		return State{WordInReview, ToneInfo}
	case t.Status == task.StatusDone:
		return State{task.StatusDone, ToneOK}
	case t.Status == task.StatusAbandoned:
		return State{task.StatusAbandoned, ToneIdle}
	}
	return State{WordStopped, ToneIdle}
}

// TaskPillOf is TaskPill of t with its conversations and session from d.
func TaskPillOf(d TasksData, t task.Task) State {
	var states []string
	for _, c := range d.Convs {
		if c.Task == t.ID {
			states = append(states, d.States[c.ID])
		}
	}
	return TaskPill(t, states, d.Sessions[t.Project], d.SnapErr == nil && d.Sessions != nil)
}

// ConvTone is the tone of a conversation state word.
func ConvTone(state string) Tone {
	switch state {
	case conv.StateWaiting:
		return ToneWarn
	case conv.StateWorking, conv.StateStarting, conv.StateQueued:
		return ToneInfo
	case conv.StateIdle, conv.StateDone:
		return ToneOK
	case conv.StateFailed:
		return ToneCrit
	}
	return ToneIdle
}

// Tasks actions (spec §5.3).

// Ids of the actions a form completes before they run: the new task
// (title, project, tool, checkout) and the finish (its mode).
const (
	ActionNewTask = "task.new"
	ActionFinish  = "task.finish"
	// ActionSwitch moves a conversation to another account (a form asks
	// for the account).
	ActionSwitch = "agents.switch"
)

func switchAction(convID string) Action {
	return Action{ID: ActionSwitch, Label: "Switch account", Key: "a", Argv: withArg([]string{"agent", "switch"}, convID), Mode: ModeRun, Web: ModeShow}
}

func newTaskAction() Action {
	return Action{ID: ActionNewTask, Label: "New task", Key: "", Argv: []string{"task", "new"}, Mode: ModeHandoff, Web: ModeConfirm}
}

func taskOpenAction(slug string) Action {
	return Action{ID: "task.open", Label: "Open in terminal", Key: "", Argv: withArg([]string{"task", "open"}, slug), Mode: ModeExec, Web: ModeShow}
}

// ActionResume resumes (or jumps to) a conversation.
const ActionResume = "agents.resume"

func resumeAction(convID string) Action {
	return Action{ID: ActionResume, Label: "Resume conversation", Key: "", Argv: withArg([]string{"agent", "open"}, convID), Mode: ModeRun, Web: ModeConfirm}
}

func reviewAction(slug string) Action {
	return Action{ID: "task.review", Label: "Review diff", Key: "", Argv: withArg([]string{"task", "review"}, slug), Mode: ModeHandoff, Web: ModeShow}
}

// FinishModes are the flags one of which a finish needs (a form picks it:
// Action.WithFlag).
var FinishModes = []string{"--merge", "--pr", "--abandon"}

func finishAction(slug string) Action {
	return Action{ID: ActionFinish, Label: "Finish", Key: "", Argv: withArg([]string{"task", "finish"}, slug), Mode: ModeHandoff, Web: ModeConfirm,
		Preview: argThen([]string{"task", "finish"}, slug, "--dry-run", "--json"), NotUndoable: true, Yes: true}
}

func recordAction(slug string) Action {
	return Action{ID: "task.record", Label: "Write record", Key: "", Argv: argThen([]string{"task", "record"}, slug, "--edit"), Mode: ModeHandoff, Web: ModeShow}
}

func archiveAction(convID string) Action {
	return Action{ID: "agents.archive", Label: "Archive conversation", Key: "d", Argv: withArg([]string{"agent", "archive"}, convID), Mode: ModeRun, Web: ModeConfirm}
}

// convArchived reports an archived conversation.
func convArchived(d TasksData, c conv.Conversation) bool {
	return c.ArchivedAt != nil || d.States[c.ID] == conv.StateArchived
}

// convActions are the keys of a conversation.
func convActions(d TasksData, c conv.Conversation, st State) []Action {
	r := resumeAction(c.ID)
	if st.Word == WordSessionLost {
		r.Disabled = SessionGone
	}
	out := []Action{r}
	if !convArchived(d, c) {
		out = append(out, withRev(RenameAction(c.ID), conv.Rev(c)), withRev(archiveAction(c.ID), conv.Rev(c)))
	}
	return out
}

// taskConvs are t's conversations, newest activity first.
func taskConvs(d TasksData, t task.Task) []conv.Conversation {
	var cs []conv.Conversation
	for _, c := range d.Convs {
		if c.Task == t.ID {
			cs = append(cs, c)
		}
	}
	sort.SliceStable(cs, func(i, j int) bool { return d.LastActive(cs[i]).After(d.LastActive(cs[j])) })
	return cs
}

// taskActions are the keys of task t in state st.
func taskActions(d TasksData, t task.Task, st State, cs []conv.Conversation) []Action {
	var out []Action
	live := t.Status == task.StatusOpen || t.Status == task.StatusReview
	if live {
		out = append(out, taskOpenAction(t.Slug))
	}
	if len(cs) > 0 {
		out = append(out, convActions(d, cs[0], st)...)
	}
	if live {
		out = append(out, reviewAction(t.Slug), finishAction(t.Slug))
	}
	return append(out, recordAction(t.Slug))
}

// checkout is "path (branch)" of t's checkout.
func checkout(t task.Task) string {
	if len(t.Repos) == 0 {
		return ""
	}
	r := t.Repos[0]
	where := MainCheckout
	if r.Worktree != "" {
		where = ui.SafeLine(r.Worktree)
	}
	if r.Branch != "" {
		where += " (" + ui.SafeLine(r.Branch) + ")"
	}
	return where
}

func tasksScreen(ctx context.Context, src Source, p Params) (Screen, error) {
	s := Screen{ID: ScreenTasks, Title: ScreenTasks.Title(), Subtitle: TasksSubtitle,
		Tabs: []string{TabTasks, TabConversations, TabUsage}, Tab: TabTasks, LoadedAt: src.Now()}
	for _, tb := range s.Tabs {
		if strings.EqualFold(p.Tab, tb) {
			s.Tab = tb
		}
	}
	s.Actions = []Action{newTaskAction()}
	if s.Tab == TabUsage {
		return usageTab(ctx, src, s, p)
	}
	d, err := src.Tasks(ctx)
	if err != nil {
		return failed(s, err, FixAgents)
	}
	if d.SnapErr != nil {
		s.Problems = append(s.Problems, tmuxProblem(d.SnapErr))
	}
	if s.Tab == TabConversations {
		return conversationsTab(d, s), nil
	}
	now := src.Now()
	s.Columns = []string{"TASK", "STATE"}
	ts := append([]task.Task(nil), d.Tasks...)
	sort.SliceStable(ts, func(i, j int) bool { return ts[i].CreatedAt.After(ts[j].CreatedAt) })
	for _, t := range ts {
		st := TaskPillOf(d, t)
		cs := taskConvs(d, t)
		s.Rows = append(s.Rows, Row{ID: t.ID, Cells: []string{Safe(t.Title), st.Word}, State: st,
			Sub: taskSub(t, cs, now), Actions: taskActions(d, t, st, cs)})
	}
	if len(s.Rows) == 0 {
		s.Empty = TasksEmpty
	}
	if p.ID != "" {
		var t *task.Task
		for i := range ts {
			if ts[i].ID == p.ID || ts[i].Slug == p.ID {
				t = &ts[i]
			}
		}
		if t == nil {
			s.Problems = append(s.Problems, Problem{Msg: "no task " + Safe(p.ID), Fix: "cairn task ls", Crit: true})
			return s, nil
		}
		det, err := taskDetail(ctx, src, d, *t)
		if err != nil {
			return Screen{}, err
		}
		s.Detail = det
	}
	return s, nil
}

// taskSub is "agent · project · worktree|main checkout · age".
func taskSub(t task.Task, cs []conv.Conversation, now time.Time) string {
	var parts []string
	at := t.CreatedAt
	if len(cs) > 0 {
		parts = append(parts, ui.SafeLine(cs[0].Tool))
		if cs[0].LastActivityAt.After(at) {
			at = cs[0].LastActivityAt
		}
	}
	where := MainCheckout
	if len(t.Repos) > 0 && t.Repos[0].Worktree != "" {
		where = "worktree"
	}
	parts = append(parts, ui.SafeLine(t.Project), where, Ago(now, at))
	return strings.Join(parts, " · ")
}

// taskDetail is the detail of task t: agent, project, checkout,
// conversations, the files it changed (read-only git) and the last lines of
// the newest conversation.
func taskDetail(ctx context.Context, src Source, d TasksData, t task.Task) (*Detail, error) {
	st := TaskPillOf(d, t)
	cs := taskConvs(d, t)
	det := &Detail{Title: Safe(t.Title), Actions: taskActions(d, t, st, cs)}
	agent := ""
	var names []string
	for _, c := range cs {
		names = append(names, Safe(d.Label(c))+" ("+d.States[c.ID]+")")
	}
	if len(cs) > 0 {
		agent = ui.SafeLine(cs[0].Tool)
	}
	det.Fields = []Field{{"State", st.Word}, {"Agent", agent}, {"Project", ui.SafeLine(t.Project)},
		{"Checkout", checkout(t)}, {"Conversations", strings.Join(names, ", ")}}
	if st.Word == WordSessionLost {
		det.Sections = append(det.Sections, Section{Banner: &st, Lines: []string{SessionGone}})
	}
	files, err := src.ChangedFiles(ctx, t)
	if cancelled(err) {
		return nil, err
	}
	changed := Section{Title: ChangedFilesTitle}
	switch {
	case err != nil:
		changed.Lines = []string{"cannot read the changed files: " + Safe(err.Error())}
	case len(files) == 0:
		changed.Lines = []string{NoChangedFiles}
	default:
		changed.Lines = SafeAll(files)
	}
	det.Sections = append(det.Sections, changed)
	if len(cs) == 0 {
		det.Sections = append(det.Sections, Section{Title: "Conversation", Lines: []string{NoTranscript}})
		return det, nil
	}
	tail, err := src.Transcript(ctx, cs[0].ID, DefaultTailLines)
	if cancelled(err) {
		return nil, err
	}
	sec := Section{Title: "Conversation " + Safe(d.Label(cs[0])), Code: true}
	switch {
	case err != nil:
		sec.Code = false
		sec.Lines = []string{"cannot read the transcript: " + Safe(err.Error())}
	case len(tail.Lines) == 0:
		sec.Code = false
		sec.Lines = []string{ui.SafeLine(tail.Note)}
	default:
		for _, l := range tail.Lines {
			sec.Lines = append(sec.Lines, Safe(l.Role)+": "+Safe(l.Text))
		}
	}
	det.Sections = append(det.Sections, sec)
	return det, nil
}

// conversationsTab is agents ls: name, tool, project, task and state, the
// risky mark spelled out.
func conversationsTab(d TasksData, s Screen) Screen {
	s.Columns = []string{"NAME", "TOOL", "PROJECT", "TASK", "STATE"}
	slug := map[string]string{}
	for _, t := range d.Tasks {
		slug[t.ID] = t.Slug
	}
	pill := map[string]State{}
	for _, t := range d.Tasks {
		pill[t.ID] = TaskPillOf(d, t)
	}
	cs := append([]conv.Conversation(nil), d.Convs...)
	sort.SliceStable(cs, func(i, j int) bool { return d.LastActive(cs[i]).After(d.LastActive(cs[j])) })
	for _, c := range cs {
		if convArchived(d, c) {
			continue
		}
		word := d.States[c.ID]
		st := State{word, ConvTone(word)}
		tk := slug[c.Task]
		if tk == "" {
			tk = c.Task
		}
		tool := c.Tool
		if c.Account != "" {
			tool += "@" + c.Account
		}
		r := Row{ID: c.ID, Cells: []string{Safe(d.Label(c)), ui.SafeLine(tool), ui.SafeLine(c.Project), ui.SafeLine(tk), word},
			State: st, Actions: convActions(d, c, pill[c.Task])}
		if d.AccountTools[c.Tool] {
			sw := withRev(switchAction(c.ID), conv.Rev(c))
			if h := d.Routes.Hint(c.Tool, c.Account); h != nil {
				sw.Value = h.Account
				r.Pills = append(r.Pills, Pill{Label: h.Text(), State: State{h.Text(), ToneWarn}})
			}
			r.Actions = append(r.Actions, sw)
		}
		if c.Risk {
			r.Pills = append(r.Pills, Pill{Label: RiskyMark, State: State{RiskyMark, ToneWarn}})
		}
		s.Rows = append(s.Rows, r)
	}
	if len(s.Rows) == 0 {
		s.Empty = ConversationsEmpty
	}
	return s
}

// usageTab is agents usage --by project, run only when asked (Fetch);
// every figure is labelled an estimate.
func usageTab(ctx context.Context, src Source, s Screen, p Params) (Screen, error) {
	s.Columns = []string{"PROJECT", "CONVERSATIONS", "TOKENS (" + UsageLabel + ")", "COST (" + UsageLabel + ")"}
	if !p.Fetch {
		s.Empty = UsageNotLoaded
		return s, nil
	}
	u, err := src.Usage(ctx, "project")
	if err != nil {
		return failed(s, err, FixUsage)
	}
	est := Pill{Label: UsageLabel, State: State{UsageLabel, ToneIdle}}
	for _, g := range u.Groups {
		key := ui.SafeLine(g.Key)
		if key == "" {
			key = "-"
		}
		s.Rows = append(s.Rows, Row{ID: key, Cells: []string{key, itoa(g.Conversations), fmt.Sprintf("%d", g.Tokens), fmt.Sprintf("$%.2f", g.CostUSD)},
			Pills: []Pill{est}})
	}
	for _, w := range u.Warnings {
		s.Problems = append(s.Problems, Problem{Msg: Safe(w), Fix: FixUsage})
	}
	if len(s.Rows) == 0 {
		s.Empty = UsageEmpty
	}
	return s, nil
}

// NewTaskProjects are the ids of the projects a new task can start in:
// the active ones, in config order (the new-task form's choices).
func NewTaskProjects(d WorkspaceData) []string {
	var out []string
	if d.WS == nil {
		return nil
	}
	for _, p := range d.WS.Projects {
		if p.Status == workspace.StatusActive || p.Status == "" {
			out = append(out, p.ID)
		}
	}
	return out
}
