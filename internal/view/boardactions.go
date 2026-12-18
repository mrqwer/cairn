package view

import "github.com/mrqwer/cairn/v4/internal/board"

// The board's actions (docs/guide/board.md): every surface runs the same
// cairn todo and cairn note commands. A task is named "<project>/<id>".

// Board action ids.
const (
	ActionTodoAdd    = "todo.add"
	ActionTodoStart  = "todo.start"
	ActionTodoDone   = "todo.done"
	ActionTodoReopen = "todo.reopen"
	ActionTodoEdit   = "todo.edit"
	ActionTodoRm     = "todo.rm"
	ActionNoteEdit   = "note.edit"
)

// Board keys of the terminal UI on a project: T adds a task, E edits the
// notes; the rest are in the palette.
const (
	KeyTodoAdd  = "T"
	KeyNoteEdit = "E"
)

// todoVerbs are the status changes: action id → cairn todo verb, label.
var todoVerbs = map[string][2]string{
	ActionTodoStart:  {"start", "Start task"},
	ActionTodoDone:   {"done", "Mark task done"},
	ActionTodoReopen: {"reopen", "Reopen task"},
	ActionTodoRm:     {"rm", "Remove task"},
}

// TodoAddAction adds a task to project's board: a form asks the title
// (WithTitle).
func TodoAddAction(project string) Action {
	return Action{ID: ActionTodoAdd, Label: "Add task", Argv: []string{"todo", "add", project}, Mode: ModeRun, Web: ModeShow}
}

// TodoAction is start, done, reopen or rm (id) of task taskID of
// project's board (false for another id). The terminal UI runs them at
// once (all undoable) and asks before rm; the web runs them after
// showing the command (webRun).
func TodoAction(id, project, taskID string) (Action, bool) {
	v, ok := todoVerbs[id]
	if !ok {
		return Action{}, false
	}
	a := Action{ID: id, Label: v[1], Argv: []string{"todo", v[0], project + "/" + taskID}, Mode: ModeRun, Web: ModeShow}
	if id == ActionTodoRm {
		a.Web = ModeConfirm // the terminal UI asks y/N first
	}
	return a, true
}

// TodoEditAction changes a task's title: a form asks it (WithTitle).
func TodoEditAction(project, taskID string) Action {
	return Action{ID: ActionTodoEdit, Label: "Edit task title", Argv: []string{"todo", "edit", project + "/" + taskID}, Mode: ModeRun, Web: ModeShow}
}

// WithTitle is a board action with the title a form asked for, after
// "--" so it is never read as a flag.
func (a Action) WithTitle(title string) Action {
	a.Argv = append(append(append([]string(nil), a.Argv...), "--"), title)
	return a
}

// NoteEditAction opens project's notes in $EDITOR (the terminal's; the
// web edits them in place).
func NoteEditAction(project string) Action {
	return Action{ID: ActionNoteEdit, Label: "Edit project notes", Argv: []string{"note", project}, Mode: ModeHandoff, Web: ModeShow}
}

// BoardActions are the palette's actions on board b of project: start
// the next todos, finish what is in progress, reopen the last done, and
// edit or remove the open ones. object names each task ("#3 fix login").
func BoardActions(project string, b *BoardView) (as []Action, objects []string) {
	if b == nil {
		return nil, nil
	}
	add := func(a Action, t board.Task) {
		as, objects = append(as, a), append(objects, "#"+t.ID+" "+t.Title)
	}
	for _, t := range b.Doing {
		a, _ := TodoAction(ActionTodoDone, project, t.ID)
		add(a, t)
	}
	for _, t := range b.Next {
		a, _ := TodoAction(ActionTodoStart, project, t.ID)
		add(a, t)
	}
	for _, t := range b.Done {
		a, _ := TodoAction(ActionTodoReopen, project, t.ID)
		add(a, t)
	}
	for _, t := range append(append([]board.Task(nil), b.Doing...), b.Next...) {
		add(TodoEditAction(project, t.ID), t)
		a, _ := TodoAction(ActionTodoRm, project, t.ID)
		add(a, t)
	}
	return as, objects
}
