package view

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/ui"
)

// ErrNotWebAction is WebAction's answer for an id the web never runs: an
// action whose web mode is show (adopt, restore, open,
// prune) or no action at all.
var ErrNotWebAction = errors.New("not an action cairn web runs")

// WebAction is action id of the web's allowlist (the actions whose Web is
// confirm, spec §5) built from its parameters p as its screen builds it,
// so the web runs the argv a screen shows (WebArgv) and nothing else. The
// caller validated p: ids that exist, values that are never flags. The
// parameter names are project, task, conv, note, item and event (a reply
// also has text, the line it types); a new
// task also has title, tool and checkout (worktree or here), a finish
// mode (merge, pr or abandon). An undo that gives approvals back, or
// whose regrants cannot be checked, comes back with WebDisabled set, as on
// the History screen.
//
// p["rev"] holds the revisions the page showed (comma separated), one per
// conversation of p["convs"] (or of p["conv"]), else the one of the file
// the action writes (the project's, or cairn.toml for a default account
// without a project). The action passes those of the items it changes
// with --expect-rev (WithPageRevs); without p["rev"] it passes none (the
// screen's own revisions are left out: they are not what the page saw).
func WebAction(ctx context.Context, src Source, id string, p map[string]string) (Action, error) {
	a, err := webAction(ctx, src, id, p)
	if err != nil {
		return a, err
	}
	return WithPageRevs(a, p)
}

// ErrRevCount is WebAction's answer for p["rev"] that does not pair up
// with the conversations given.
var ErrRevCount = errors.New("rev: want one revision per conversation, in the same order")

// WithPageRevs is a with the revisions of p["rev"] (see WebAction) in
// place of its own.
func WithPageRevs(a Action, p map[string]string) (Action, error) {
	a.Rev = nil
	if p["rev"] == "" {
		return a, nil
	}
	revs := strings.Split(p["rev"], ",")
	ids := strings.Split(p["convs"], ",")
	if p["convs"] == "" {
		ids = []string{p["conv"]}
	}
	if ids[0] == "" { // a project's or cairn.toml's file
		if len(revs) != 1 {
			return a, ErrRevCount
		}
		a.Rev = revs
		return a, nil
	}
	if len(revs) != len(ids) {
		return a, ErrRevCount
	}
	byID := make(map[string]string, len(ids))
	for i, id := range ids {
		byID[id] = revs[i]
	}
	for _, w := range a.Argv {
		if r, ok := byID[w]; ok {
			a.Rev = append(a.Rev, r)
			delete(byID, w)
		}
	}
	return a, nil
}

func webAction(ctx context.Context, src Source, id string, p map[string]string) (Action, error) {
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
		if p["convs"] == "" && p["conv"] == "" {
			return Action{ID: id, Label: "Archive conversation", Disabled: NoConversation}, nil
		}
		if p["convs"] == "" {
			return archiveAction(p["conv"]), nil
		}
		ts, err := convTargets(ctx, src, p)
		if err != nil {
			return Action{}, err
		}
		for _, a := range TriageActions(ts[0], ts) {
			if a.ID == id {
				return a, nil
			}
		}
		return Action{ID: id, Label: "Archive", Disabled: NothingToArchive}, nil
	case ActionRename:
		return webRun(RenameAction(p["conv"]).WithArg(p["name"])), nil
	case ActionMove, ActionImportant, ActionOpen, ActionUnarchive:
		ts, err := convTargets(ctx, src, p)
		if err != nil {
			return Action{}, err
		}
		for _, a := range TriageActions(ts[0], ts) {
			if a.ID == id {
				if id == ActionMove {
					to := p["project"]
					if to == "none" {
						to = ""
					}
					a = MoveTo(a, to)
				}
				return webRun(a), nil
			}
		}
		return Action{ID: id, Label: "Unarchive", Disabled: NothingArchived}, nil
	case ActionReply:
		c, ok, err := FindHomeConv(ctx, src, p["conv"])
		if err != nil {
			return Action{}, err
		}
		for _, a := range AnswerActions(c) {
			if ok && a.ID == ActionReply {
				return webRun(a.WithArg(p["text"])), nil
			}
		}
		return Action{ID: id, Label: "Reply", Disabled: ReplyOff}, nil
	case ActionRestart:
		c := HomeConv{ID: p["conv"]}
		if src != nil { // its state names what the restart cuts off
			hc, ok, err := FindHomeConv(ctx, src, c.ID)
			if err != nil {
				return Action{}, err
			}
			if ok {
				c = hc
			}
		}
		return RestartAction(c), nil
	case ActionRm:
		return RmAction(p["conv"]), nil
	case ActionPurge:
		return PurgeAction(p["conv"]), nil
	case ActionStop:
		return StopAction(p["project"]), nil
	case ActionWindowAdd:
		return webRun(WindowAddAction(p["project"]).WithArg(p["name"])), nil
	case ActionWindowRm:
		return WindowRmAction(p["project"]).WithArg(p["window"]), nil
	case ActionWindowRename:
		return webRun(WindowRenameAction(p["project"]).WithArg(p["window"]).WithArg(p["name"])), nil
	case ActionProjectRename:
		return webRun(ProjectRenameAction(p["project"]).WithArg(p["name"])), nil
	case ActionProjectArchive:
		return ProjectArchiveAction(p["project"]), nil
	case ActionNewConv:
		return webRun(NewConvAction(p["project"], p["tool"])), nil
	case "ws.open":
		return webRun(openAction(p["project"])), nil
	case "ws.plan":
		return webRun(planAction(p["project"])), nil
	case ActionNote:
		return webRun(NoteAction(p["project"])), nil
	case ActionClean:
		return CleanAction(p["project"]), nil
	case ActionDoctor:
		return webRun(DoctorAction()), nil
	case "ws.edit":
		return webRun(editAction(p["project"])), nil
	case ActionSwitch:
		return webRun(switchAction(p["conv"]).WithFlag("--account=" + p["account"])), nil
	case ActionAccountAdd, ActionAccountLogin, ActionAccountDefault:
		return webRun(AccountAction(id, p["tool"], p["account"], p["project"])), nil
	case ActionHooksInstall:
		return HooksInstallAction(p["tool"], p["account"]), nil
	case ActionTodoAdd:
		return webRun(TodoAddAction(p["project"]).WithTitle(p["title"])), nil
	case ActionTodoEdit:
		return webRun(TodoEditAction(p["project"], p["id"]).WithTitle(p["title"])), nil
	case ActionTodoStart, ActionTodoDone, ActionTodoReopen, ActionTodoRm:
		a, _ := TodoAction(id, p["project"], p["id"])
		return webRun(a), nil
	case "history.undo":
		return undoAction(p["event"]), nil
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

// webRun is a, which the terminal UI runs at once (a key, no question),
// as the web runs it: after the page showed its command (ModeConfirm).
func webRun(a Action) Action {
	a.Web = ModeConfirm
	return a
}

// NothingToArchive: a bulk archive whose targets are all archived.
const NothingToArchive = "every one of these conversations is archived already"

// convTargets are the conversations of p["convs"] (ids separated by
// commas, the caller checked them) or p["conv"], as the triage view holds
// them (marks, archived), in the order given.
func convTargets(ctx context.Context, src Source, p map[string]string) ([]HomeConv, error) {
	ids := strings.Split(p["convs"], ",")
	if p["convs"] == "" {
		ids = []string{p["conv"]}
	}
	d, err := src.Tasks(ctx)
	if err != nil {
		return nil, err
	}
	all := AllConvs(d)
	var out []HomeConv
	for _, id := range ids {
		if i := slices.IndexFunc(all, func(c HomeConv) bool { return c.ID == id }); i >= 0 {
			out = append(out, all[i])
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no such conversation")
	}
	return out, nil
}

// Action ids of the web's home: clean, doctor.
const (
	ActionClean  = "agents.clean"
	ActionDoctor = "doctor"
)

// NoteAction opens project's DevLog note (cairn open --note): in a tmux
// popup inside tmux, in $EDITOR on a terminal, else it prints the path.
func NoteAction(project string) Action {
	return Action{ID: ActionNote, Label: "Open note", Key: "N", Argv: argThen([]string{"open"}, project, "--note"), Mode: ModeHandoff, Web: ModeShow}
}

// CleanAction archives (never deletes) the empty conversations nobody
// curated, of project ("" every one, "none" those without one): its
// preview is the same command without --yes, which lists them and
// changes nothing.
func CleanAction(project string) Action {
	argv := []string{"agent", "clean"}
	if project != "" {
		argv = append(argv, "--project="+project)
	}
	return Action{ID: ActionClean, Label: "Clean empty conversations", Argv: argv, Mode: ModeRun, Web: ModeConfirm, Yes: true,
		Preview: append([]string(nil), argv...)}
}

// DoctorAction runs cairn doctor: problems only.
func DoctorAction() Action {
	return Action{ID: ActionDoctor, Label: "Doctor", Argv: []string{"doctor"}, Mode: ModeRead, Web: ModeRead}
}

// The account actions of the web's Accounts view.
const (
	ActionAccountAdd     = "accounts.add"
	ActionAccountLogin   = "accounts.login"
	ActionAccountDefault = "accounts.default"
)

// AccountAction is account id of tool: add it (without the login, which
// needs a terminal: accounts.login runs it next, in a tmux window when
// the command has none), log in again, or make it the tool's default in
// project ("" everywhere).
func AccountAction(id, tool, name, project string) Action {
	switch id {
	case ActionAccountAdd:
		return Action{ID: id, Label: "Add account", Argv: []string{"account", "add", tool, name, "--no-login"}, Mode: ModeRun, Web: ModeConfirm}
	case ActionAccountLogin:
		return Action{ID: id, Label: "Log in", Argv: []string{"account", "login", tool, name}, Mode: ModeHandoff, Web: ModeConfirm}
	}
	argv := []string{"account", "default", tool, name}
	if project != "" {
		argv = append(argv, "--project", project)
	}
	return Action{ID: ActionAccountDefault, Label: "Default account", Argv: argv, Mode: ModeRun, Web: ModeConfirm}
}

// ActionHooksInstall is the Harness screen's I: cairn's hooks in a tool's
// own settings (spec §8.2).
const ActionHooksInstall = "harness.install"

// HooksInstallAction installs cairn's hooks for tool on account ("" or
// main: the tool's own directory): the preview is the same command with
// --plan, which prints the diff and writes nothing.
func HooksInstallAction(tool, account string) Action {
	argv := []string{"agent", "hooks", "install", "--tool", tool}
	if account != "" && account != "main" {
		argv = append(argv, "--account", account)
	}
	return Action{ID: ActionHooksInstall, Label: "Install hooks", Key: "I", Argv: argv, Mode: ModeRun, Web: ModeConfirm, Yes: true,
		Preview: append(append([]string(nil), argv...), "--plan")}
}
