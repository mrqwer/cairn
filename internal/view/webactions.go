package view

import (
	"context"
	"errors"

	"github.com/mrqwer/cairn/internal/ui"
)

// ErrNotWebAction is WebAction's answer for an id the web never runs: an
// action whose web mode is show (trust, adopt, restore, open, host apply,
// prune) or no action at all.
var ErrNotWebAction = errors.New("not an action cairn web runs")

// WebAction is action id of the web's allowlist (the actions whose Web is
// confirm, spec §5) built from its parameters p as its screen builds it,
// so the web runs the argv a screen shows (WebArgv) and nothing else. The
// caller validated p: ids that exist, values that are never flags. The
// parameter names are project, task, conv, note, item and event; a new
// task also has title, tool and checkout (worktree or here), a finish
// mode (merge, pr or abandon). An undo that gives approvals back, or
// whose regrants cannot be checked, comes back with WebDisabled set, as on
// the History screen.
func WebAction(ctx context.Context, src Source, id string, p map[string]string) (Action, error) {
	switch id {
	case "ws.up":
		return upAction(), nil
	case "ws.apply":
		// The preview (plan P --json) shows what it changes; the label's
		// count is the screen's, not needed here.
		return applyAction(p["project"], 1, true), nil
	case "ws.keep":
		return keepAction(p["project"]), nil
	case ActionNewTask:
		return newTaskAction().WithNewTask(p["project"], p["tool"], "--"+p["checkout"], p["title"]), nil
	case "agents.resume":
		return resumeAction(p["conv"]), nil
	case ActionFinish:
		return finishAction(p["task"]).WithFlag("--" + p["mode"]), nil
	case "agents.archive":
		return archiveAction(p["conv"]), nil
	case "knowledge.confirm":
		return confirmNoteAction(p["note"]), nil
	case "knowledge.archive":
		return archiveNoteAction(p["note"]), nil
	case "config.apply":
		return configApplyAction(p["item"]), nil
	case "config.untrust":
		return configUntrustAction(p["item"]), nil
	case "history.undo":
		ev := p["event"]
		regrants, err := src.Regrants(ctx, []string{ev})
		if cancelled(err) {
			return Action{}, err
		}
		return undoAction(ev, regrants[ev], err != nil), nil
	}
	return Action{}, ErrNotWebAction
}

// WithNewTask is the new-task action a completed with its form: project,
// tool, checkout (an Isolations flag) and the title, which follows "--"
// so it is never read as a flag.
func (a Action) WithNewTask(project, tool, checkout, title string) Action {
	a.Argv = append(append([]string(nil), a.Argv...), "--project", project, "--tool", tool, checkout, "--", ui.SafeLine(title))
	return a
}
