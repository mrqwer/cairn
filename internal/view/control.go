package view

import (
	"strings"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
)

// The control surface (spec v4 "Control surface"): every action on a
// conversation, a project's windows and its tmux session, as one key in
// the terminal UI and one button in the web. Each runs an existing cairn
// command; the destructive ones ask y/N (Web confirm) first.

// Action ids of the control surface.
const (
	ActionRestart        = "agents.restart"
	ActionRm             = "agents.rm"
	ActionPurge          = "agents.purge"
	ActionStop           = "project.stop"
	ActionWindowAdd      = "project.window.add"
	ActionWindowRm       = "project.window.rm"
	ActionWindowRename   = "project.window.rename"
	ActionProjectRename  = "project.rename"
	ActionProjectArchive = "project.archive"
)

// RestartAction restarts conversation c's tool in its pane (the same
// conversation resumes); one that does not run is opened there. Its label
// names a state the restart cuts off (a turn, a permission prompt), so
// the y/N question does; the UI asked, so it runs with --yes.
func RestartAction(c HomeConv) Action {
	label := "Restart conversation"
	switch {
	case c.State == conv.StateWorking:
		label += " (now working)"
	case c.State == conv.StateWaiting && c.Waiting == WaitingPermission:
		label += " (waiting on a permission prompt)"
	}
	return Action{ID: ActionRestart, Label: label, Key: "X", Argv: argThen([]string{"agent", "restart"}, c.ID, "--yes"), Mode: ModeRun, Web: ModeConfirm}
}

// RmAction removes conversation id's record (undoable; the transcript
// stays where its tool keeps it).
func RmAction(id string) Action {
	return Action{ID: ActionRm, Label: "Delete conversation", Key: "D", Argv: withArg([]string{"agent", "rm"}, id), Mode: ModeRun, Web: ModeConfirm}
}

// PurgeAction removes conversation id and moves its transcript to cairn's
// trash (undoable: cairn undo puts it back).
func PurgeAction(id string) Action {
	return Action{ID: ActionPurge, Label: "Delete with transcript", Argv: argThen([]string{"agent", "rm"}, id, "--purge", "--yes"),
		Mode: ModeRun, Web: ModeConfirm}
}

// StopAction closes project id's tmux session (only one cairn manages):
// the preview says what it closes. Not undoable; cairn open starts it.
func StopAction(id string) Action {
	return Action{ID: ActionStop, Label: "Stop the project's tmux session", Key: "s", Argv: argThen([]string{"project", "stop"}, id, "--yes"),
		Mode: ModeRun, Web: ModeConfirm, NotUndoable: true, Preview: argThen([]string{"project", "stop"}, id, "--plan")}
}

// WindowAddAction adds a window to project id: a form appends its name.
func WindowAddAction(id string) Action {
	return Action{ID: ActionWindowAdd, Label: "New window", Key: "w", Argv: withArg([]string{"project", "window", "add"}, id), Mode: ModeRun, Web: ModeShow}
}

// WindowRmAction removes a window of project id (its live window is closed
// when only idle shells run in it): a form appends the window.
func WindowRmAction(id string) Action {
	return Action{ID: ActionWindowRm, Label: "Close window", Key: "W", Argv: withArg([]string{"project", "window", "rm"}, id), Mode: ModeRun, Web: ModeConfirm}
}

// WindowRenameAction renames a window of project id: a form appends the
// window and its new name.
func WindowRenameAction(id string) Action {
	return Action{ID: ActionWindowRename, Label: "Rename window", Argv: withArg([]string{"project", "window", "rename"}, id), Mode: ModeRun, Web: ModeShow}
}

// ProjectRenameAction renames project id (its config, session and
// conversations; undoable): a form appends the new id.
func ProjectRenameAction(id string) Action {
	return Action{ID: ActionProjectRename, Label: "Rename project", Key: "r", Argv: withArg([]string{"project", "rename"}, id), Mode: ModeRun, Web: ModeShow}
}

// ProjectArchiveAction archives project id: cairn stops managing it; its
// tmux session is left as it is (undoable).
func ProjectArchiveAction(id string) Action {
	return Action{ID: ActionProjectArchive, Label: "Archive project", Key: "d", Argv: withArg([]string{"project", "archive"}, id), Mode: ModeRun, Web: ModeConfirm}
}

// ControlProjectActions are the window and session actions of project id,
// most used first: new window, rename window, close window, stop the
// session, rename and archive the project.
func ControlProjectActions(id string) []Action {
	return []Action{WindowAddAction(id), WindowRenameAction(id), WindowRmAction(id), StopAction(id), ProjectRenameAction(id), ProjectArchiveAction(id)}
}

// FormFirst reports an action a form completes before its y/N question
// (the window to close): the question then names it.
func FormFirst(id string) bool {
	switch id {
	case ActionWindowAdd, ActionWindowRm, ActionWindowRename, ActionProjectRename:
		return true
	}
	return false
}

// ControlAction reports an action of the control surface: the footer
// leaves their keys out (help and the palette list them).
func ControlAction(id string) bool {
	switch id {
	case ActionRestart, ActionRm, ActionPurge, ActionStop, ActionWindowAdd, ActionWindowRm, ActionWindowRename, ActionProjectRename, ActionProjectArchive:
		return true
	}
	return false
}

// Lines of "cairn project stop --plan" that make the stop risky: a pane
// that runs a program (unsaved work there is lost) and the session the
// command runs in. The y/N question repeats them; the web asks for the
// project id typed, the terminal UI for Shift+Y.
const (
	StopUnsaved = "unsaved work: "
	StopOwn     = "you are in this session: "
)

// StopRisky reports a stop preview that names unsaved work or the
// caller's own session.
func StopRisky(preview []byte) bool {
	for _, l := range strings.Split(string(preview), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, StopUnsaved) || strings.HasPrefix(l, StopOwn) {
			return true
		}
	}
	return false
}
