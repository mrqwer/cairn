package view

import "github.com/mrqwer/cairn/v3/internal/ui"

// The terminal UI's own wording: key labels, the help screen, the footer
// and the frame's fixed sentences. Like every other sentence they live
// here, so the web's help and shortcuts say the same (spec §7).

// KeyHelp is one global key with what it does.
type KeyHelp struct{ Key, Label string }

// GlobalKeys are the keys every screen has (spec §7), in help order.
var GlobalKeys = []KeyHelp{
	{"1–8", "screen"},
	{"Tab / Shift-Tab", "next / previous screen"},
	{"j k ↑ ↓", "move"},
	{"g G", "top / bottom"},
	{"PgUp PgDn", "page"},
	{"Enter", "open detail"},
	{"Esc h", "back"},
	{ScrollKeys, ScrollLabel},
	{"[ ]", "previous / next tab"},
	{"/", "filter"},
	{"r", "refresh"},
	{"L", "command log"},
	{"?", "help"},
	{"q Ctrl-C", "quit"},
}

// Fixed sentences and labels of the terminal frame.
const (
	TooSmall          = "Make the window at least 80×24"
	ShowPrefix        = "show: "
	CommandLogTitle   = "Command log"
	HelpTitle         = "Keys"
	HelpScreenKeys    = "What the keys run here"
	HelpClose         = "Esc closes help"
	FooterFilter      = "filter"
	FooterSearch      = "search"
	PickKeys          = "type to pick · Enter go · Esc clear"
	FooterHelp        = "? help"
	FooterMore        = "more below"
	MoreBelow         = "… more: scroll down to load"
	LogEmpty          = "nothing run yet"
	FilterKeys        = "Enter go · ↑ ↓ move · Esc clear"
	FooterOpen        = "open"
	FooterGo          = "go"
	WindowKind        = "window"
	LoadingTranscript = "loading transcript…"
	NoMessages        = "no messages yet"
	FieldProjectID    = "Project id (root: the directory cairn ui runs in)"
	FooterExpand      = "expand"
	FooterNew         = "new conversation"
	FooterPalette     = "actions"
	FooterHelpWord    = "help"
	FooterBack        = "back"
	PaletteTitle      = "Actions"
	PaletteKeys       = "type to filter · ↑ ↓ move · Enter run · Esc close"
	HelpKeys          = "type to search · Esc closes"
	PrefixG           = "g: g top · d doctor · h history · t tasks · k knowledge · c config · s settings · o host · w workspaces · a triage · i needs you"
	PrefixN           = "n: u claude · c codex · i agy · a on an account"
	NoProject         = "select a project first"
	NoNote            = "no DevLog note for this project (99_System/system/project_registry.json)"
	NoConversation    = "select a conversation first"
	NothingArchived   = "nothing archived here: u unarchives an archived conversation"
	FooterSelect      = "select"
	FirstPromptLabel  = "first prompt:"
	MoveTitle         = "move to project"
	MoveNone          = "none (no project)"
	ServerLabel       = "server"
	MoreKey           = "n"
	NowLoading        = "loading…"
	WordWarn          = "warn"
	NotAvailable      = "(n/a)"
	ScrollKeys        = "J K"
	ScrollLabel       = "scroll the detail"
	TOMLKey           = "t"
	TOMLShowLabel     = "Show the TOML"
	TOMLHideLabel     = "Show the layout"
)

// UnassignedRow is the home row of the n conversations without a project.
func UnassignedRow(n int) string { return "— " + Unassigned + " (" + itoa(n) + ")" }

// UnassignedHelp is the preview of that row.
func UnassignedHelp(n int) string {
	return ui.Plural(n, "conversation", "conversations") + " without a project · l / h open and close the list · cairn agent ls"
}

// DriftLine is a project's drift in its preview: "2 changes to apply".
func DriftLine(n int) string { return ui.Plural(n, "change", "changes") + " to apply" }

// RefreshCommand is the read command behind screen id (tab: its tab), the
// one r reloads: the CLI command that prints the same data.
func RefreshCommand(id ScreenID, tab string) string {
	switch id {
	case ScreenWorkspaces:
		return "cairn status"
	case ScreenTasks:
		switch tab {
		case TabConversations:
			return "cairn agent ls"
		case TabUsage:
			return FixUsage
		}
		return "cairn task ls"
	case ScreenKnowledge:
		return "cairn note ls"
	case ScreenConfig:
		return "cairn config status"
	case ScreenHost:
		return "cairn host plan"
	case ScreenHistory:
		return FixHistory
	case ScreenDoctor:
		return FixDoctor
	case ScreenSettings:
		return FixSettings
	case ScreenTriage:
		return "cairn agent ls --all"
	}
	return ""
}

// SearchCommand is what / runs on screen id: knowledge find on Knowledge
// (a read), "" elsewhere (an in-memory filter).
func SearchCommand(id ScreenID) string {
	if id == ScreenKnowledge {
		return "cairn note find <words> --json"
	}
	return ""
}

// Wording of running actions in the terminal UI (spec §5.7, §6).
const (
	// PressAnyKey ends a handoff: the child's output stays on screen until
	// a key is pressed.
	PressAnyKey = "Press any key to return"
	// StopsAfterStep follows the running command in the footer.
	StopsAfterStep = "Ctrl-C stops after this step"
	// Refused is why an argv is never run from a UI (apply --prune,
	// --force, sudo): the CLI keeps those to a terminal.
	Refused = "not run from the UI; run it in a terminal"
	// ChangedElsewhere is the footer after an action whose item changed
	// since the screen showed it (exit 3 of --expect-rev): nothing was
	// written and the screen shows the new state.
	ChangedElsewhere = "changed in the terminal — review and retry"
)

// Running is the footer while a job runs: "running: cairn apply api ·
// Ctrl-C stops after this step".
func Running(cmd string) string { return "running: " + cmd + " · " + StopsAfterStep }

// Busy is why an action key does nothing while a job runs.
func Busy(cmd string) string { return "busy: " + cmd }

// QuitAsk is the question q asks while a job runs.
func QuitAsk(cmd string) string { return "A job is running: " + cmd + ". Stop it and quit? [y/N]" }

// Wording of the forms that complete an action before it runs (the new
// task and the finish mode).
const (
	FormNewTask     = "New task"
	FormFinish      = "Finish task"
	FieldTitle      = "Title"
	FieldProject    = "Project"
	FieldTool       = "Tool"
	FieldCheckout   = "Checkout"
	FieldFinishMode = "Finish by"
	FormSwitch      = "Switch account"
	FormNewOn       = "New conversation on an account"
	NoAccountTool   = "No tool has accounts (see: cairn account add)."
	FormRename      = "Rename conversation"
	FieldName       = "Name"
	FieldWindow     = "Window"
	FieldNewName    = "New name"
	FieldNewID      = "New id"
	NoWindows       = "This project has no windows to choose from."
	NameEmpty       = "Type a name first."
	FieldAccount    = "Account"
	AccountEmpty    = "Type an account name first (see: cairn account ls)."
	FormKeys        = "Tab next field · ← → choose · Enter run · Esc cancel"
	FormLoading     = "Loading projects…"
	TitleEmpty      = "Type a title first."
	NoActiveProject = "No active project. Add one: cairn project add <id> --root <dir>"
	NoTool          = "No agent tool found. Check: cairn agent doctor"
)

// MaxTitle is the longest task title a form takes, in runes (spec §8.4).
const MaxTitle = 200

// TitleTooLong is why a form refuses a title over MaxTitle runes.
func TitleTooLong() string { return "The title is longer than " + itoa(MaxTitle) + " characters." }

// Isolations are the checkout choices of a new task.
var Isolations = []string{"--worktree", "--here"}

// WebKeys are the keys of the web pages: GlobalKeys, but q closes the
// detail or help (a page has nothing to quit; Ctrl-C copies), and Tab /
// Shift-Tab are left to the browser, which moves the focus with them
// (screens switch with 1–8 and [ ]).
var WebKeys = webKeys()

func webKeys() []KeyHelp {
	out := make([]KeyHelp, 0, len(GlobalKeys))
	for _, k := range GlobalKeys {
		switch k.Key {
		case "Tab / Shift-Tab":
			continue
		case "q Ctrl-C":
			k = KeyHelp{"q", "close the detail or help"}
		}
		out = append(out, k)
	}
	return out
}
