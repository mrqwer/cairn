package view

import "strings"

// The one key map of every view (spec ux-v2 §4). A screen's action may
// carry a key only when the key means the same verb here (ActionKeys);
// every other action is reached through the command palette. / filters.

// KeyMap is the shared key map, in help order.
var KeyMap = []KeyHelp{
	{"Enter", "go there: open the project, resume the conversation"},
	{"j k ↓ ↑", "move"},
	{"g g  G", "top / bottom"},
	{"Ctrl-D Ctrl-U", "half a page down / up"},
	{"/", "filter (fuzzy); Esc clears it, a second Esc closes"},
	{"l → / h ←", "expand / collapse"},
	{"Ctrl-/", "toggle the preview"},
	{"n u c i a", "new conversation: claude / codex / agy / on an account"},
	{"N", "open the project's DevLog note in $EDITOR"},
	{"r", "rename the conversation, or the project"},
	{"a", "switch the conversation's account"},
	{"d", "archive the conversation or project (asks y/N; undoable)"},
	{"X D", "restart the conversation in its pane / delete it (ask y/N)"},
	{"w W s", "project: new window / close a window / stop its session (y/N)"},
	{"y / ! R", "approve a prompt once / deny it (Y confirms) / reply one line"},
	{"Space", "triage: select a conversation (the keys below act on all selected)"},
	{"x", "triage: clear the selection (also Esc when no filter is set)"},
	{"/ … Enter", "triage: keep the filter and go back to the list (Space selects)"},
	{"m", "triage: move to a project (pick it)"},
	{"* o", "triage: mark important / open (again: clear)"},
	{"u", "triage: unarchive"},
	{"e", "edit the project config"},
	{": Ctrl-P", "command palette: every action and its command"},
	{"g d h t k c s o w", "jump: doctor history tasks knowledge config settings host workspaces"},
	{"g a", "jump: triage (every conversation)"},
	{"g i", "jump: Needs you on home"},
	{"Tab Shift-Tab", "next / previous tab of a screen"},
	{"J K", "scroll the preview or detail"},
	{"Ctrl-L / L", "refresh now / command log"},
	{"?", "help (type to search)"},
	{"q Esc", "back; on home, close"},
}

// MapKeys are the printable keys the map binds outside the filter (/
// starts the filter; other letters do nothing there).
const MapKeys = "jkgGlhnNradeLJKq?:/mou*xy!RXDswW"

// ActionKeys are, per key, the actions that may carry it: the verb the
// key means on every view.
var ActionKeys = map[string][]string{
	"e": {"ws.edit", "knowledge.edit"},
	"d": {ActionArchive, "knowledge.archive", ActionProjectArchive},
	"a": {ActionSwitch},
	"r": {ActionRename, ActionProjectRename},
	"X": {ActionRestart},
	"D": {ActionRm},
	"s": {ActionStop},
	"w": {ActionWindowAdd},
	"W": {ActionWindowRm},
	"m": {ActionMove},
	"*": {ActionImportant},
	"o": {ActionOpen},
	"u": {ActionUnarchive},
	"y": {ActionApprove},
	"!": {ActionDeny},
	"R": {ActionReply},
}

// KeyAllowed reports whether action id may carry key: "" always, else a
// key of the map that means its verb.
func KeyAllowed(key, id string) bool {
	if key == "" {
		return true
	}
	for _, a := range ActionKeys[key] {
		if a == id {
			return true
		}
	}
	return false
}

// GoActions are the actions Enter runs on a row ("go there"), in the
// order they are looked for.
var GoActions = []string{"ws.open", "task.open", "agents.resume"}

// GoAction is the action Enter runs among as.
func GoAction(as []Action) (Action, bool) {
	for _, id := range GoActions {
		for _, a := range as {
			if a.ID == id && a.Disabled == "" {
				return a, true
			}
		}
	}
	return Action{}, false
}

// Jumps are the g-jumps: g then the key opens the screen.
var Jumps = []struct {
	Key    rune
	Screen ScreenID
}{
	{'d', ScreenDoctor}, {'h', ScreenHistory}, {'t', ScreenTasks}, {'k', ScreenKnowledge},
	{'c', ScreenConfig}, {'s', ScreenSettings}, {'o', ScreenHost}, {'w', ScreenWorkspaces},
	{'a', ScreenTriage},
}

// JumpTo is the screen g key opens.
func JumpTo(key rune) (ScreenID, bool) {
	for _, j := range Jumps {
		if j.Key == key {
			return j.Screen, true
		}
	}
	return "", false
}

// JumpKey is the g-jump of screen id ("" for none).
func JumpKey(id ScreenID) string {
	for _, j := range Jumps {
		if j.Screen == id {
			return "g " + string(j.Key)
		}
	}
	return ""
}

// NewTools are the tools n asks for: the key after n, mirroring the
// owner's M-u, M-c and M-i.
var NewTools = []struct {
	Key   rune
	Tools []string
}{{'u', []string{"claude"}}, {'c', []string{"codex"}}, {'i', []string{"agy", "antigravity"}}}

// NewOnAccountKey after n opens the new-conversation form that picks the
// tool and the account (preselected by routing, spec v3 §8.6).
const NewOnAccountKey = 'a'

// NewTool is the tool of key among the tools there are ("" when none).
func NewTool(key rune, tools []string) string {
	for _, nt := range NewTools {
		if nt.Key != key {
			continue
		}
		for _, t := range nt.Tools {
			for _, have := range tools {
				if have == t {
					return t
				}
			}
		}
	}
	return ""
}

// Action ids of the home view.
const (
	ActionRename  = "agents.name"
	ActionNewConv = "agents.new"
	ActionNote    = "note.open"
)

// RenameAction renames conversation id: a form asks for the name.
func RenameAction(id string) Action {
	return Action{ID: ActionRename, Label: "Rename conversation", Key: "r", Argv: withArg([]string{"agent", "name"}, id),
		Mode: ModeRun, Web: ModeShow}
}

// ActionAddProject is cairn project add: a form asks the id; the root is
// the directory the UI runs in.
const ActionAddProject = "project.add"

// AddProjectAction adds a project rooted where the UI runs (the form
// appends the id).
func AddProjectAction() Action {
	return Action{ID: ActionAddProject, Label: "Add project", Argv: []string{"project", "add"}, Mode: ModeRun, Web: ModeShow}
}

// NewConvAction starts a conversation of tool in project.
func NewConvAction(project, tool string) Action {
	return Action{ID: ActionNewConv, Label: "New " + tool + " conversation", Argv: []string{"agent", "new", tool, "--project=" + project, "--now"},
		Mode: ModeRun, Web: ModeShow}
}

// ProjectActions are the actions of project id (its file at revision
// rev) on the home view: go there (Enter), its windows and session
// (ControlProjectActions), edit its config (e), plan, apply.
func ProjectActions(id, rev string, changes int, known bool) []Action {
	as := append([]Action{openAction(id)}, ControlProjectActions(id)...)
	return append(as, editAction(id), planAction(id), withRev(applyAction(id, changes, known), rev))
}

// ConvActions are the actions of a home conversation: resume (Enter, it
// jumps to a live pane), rename (r), restart (X), switch account (a, when
// its tool has accounts), archive (d), delete (D), delete with the
// transcript (palette).
func ConvActions(c HomeConv) []Action {
	as := []Action{resumeAction(c.ID), withRev(RenameAction(c.ID), c.Rev), RestartAction(c.ID)}
	if c.Accounts {
		sw := withRev(switchAction(c.ID), c.Rev)
		if c.Route != nil {
			sw.Value = c.Route.Account
		}
		as = append(as, sw)
	}
	return append(as, withRev(archiveAction(c.ID), c.Rev), withRev(RmAction(c.ID), c.Rev), PurgeAction(c.ID))
}

// Confirms reports an action that asks y/N before it runs from a key or
// the palette: what the web confirms and runs in the background, but
// not a "go there".
func Confirms(a Action) bool {
	if a.Mode != ModeRun || a.Web != ModeConfirm {
		return false
	}
	for _, id := range GoActions {
		if a.ID == id {
			return false
		}
	}
	return true
}

// ConfirmAsk is the question before a run, naming what it acts on
// (object: a conversation's label and project, a project's id) before
// the command: "Archive conversation "login" (claude · api)? [y/N]  cairn
// agents archive 01…".
func ConfirmAsk(a Action, object string) string {
	q := a.Label
	if object != "" {
		q += " " + object
	}
	return q + "?  [y/N]  " + a.Command()
}

// PromptAsk is the question before an approve or deny runs: only Y
// (Shift+y) confirms, so a held y never answers.
func PromptAsk(a Action, object string) string {
	return a.Label + " " + object + "?  Y " + strings.ToLower(a.Label) + PromptKeys + "  " + a.Command()
}

// PromptKeys follows "Y <verb>" in PromptAsk; PromptCancelled is the
// footer once another key closed it.
const (
	PromptKeys      = " · any other key cancels"
	PromptCancelled = "cancelled: Y (Shift+y) answers"
)

// ConvObject is how a question names conversation c: its label in quotes,
// then its tool and project ("unassigned" when it has none).
func ConvObject(c HomeConv) string {
	p := c.Project
	if p == "" {
		p = Unassigned
	}
	return "\"" + c.Label + "\" (" + c.Tool + " · " + p + ")"
}

// Unassigned names the home group of conversations without a project.
const Unassigned = "unassigned"

// PaletteLabel is an action as the palette lists it: "verb object".
func PaletteLabel(a Action, object string) string {
	l := a.Label
	if l != "" {
		l = strings.ToLower(l[:1]) + l[1:]
	}
	if object == "" {
		return l
	}
	return l + " · " + object
}

// PaletteAction is an action the palette offers on every view, with the
// object its label names and the optional module it belongs to ("" core).
type PaletteAction struct {
	Action
	Object string
	Module string
}

// GlobalActions are the palette's actions that need no selection: add a
// project, bring every project up, start a task, apply the agent config
// and the host settings, adopt agent config made by hand.
func GlobalActions() []PaletteAction {
	return []PaletteAction{
		{AddProjectAction(), "", ""},
		{upAction(), "", ""},
		{newTaskAction(), "", ""},
		{configApplyAction(""), "agent config", "hub"},
		{configAdoptAction(), "agent config", "hub"},
		{hostApplyAction(), "host settings", "host"},
	}
}
