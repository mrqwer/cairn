package view

import (
	"fmt"
	"time"

	"github.com/mrqwer/cairn/internal/ui"
)

// Every user-facing sentence, state word, empty text, hint and key label
// of the screens lives here, so the terminal UI and the web dashboard say
// the same thing (spec §4, §5.7). State words are exactly the CLI's.
const (
	WorkspacesSubtitle = "One project is one tmux session, described in one small file."
	WorkspacesEmpty    = "No projects yet. Add one: cairn project add <id> --root <dir>"
	UnmanagedTitle     = "Not managed by cairn"
	PlanEmpty          = "Nothing to do. tmux matches the config."
	PlanTitle          = "Plan"
	ConfigFileTitle    = "Config file"

	TasksSubtitle      = "Every AI agent session is a task with its own window, branch and history. After a reboot you resume it, you do not rebuild it."
	TasksEmpty         = `No tasks. Start one: cairn task new "<what to do>"`
	ConversationsEmpty = `No conversations. Start one with a task: cairn task new "<what to do>"`
	UsageNotLoaded     = "Usage is loaded on demand: it runs ccusage, up to 30 s. Load it: cairn agents usage --by project"
	UsageEmpty         = "No usage recorded yet."
	SessionGone        = "Session is gone. Run cairn up first, then resume."
	NoTranscript       = "No conversation yet."

	RiskyMark    = "permission checks off"
	UsageLabel   = "estimate"
	AllQuiet     = "all quiet"
	WordError    = "error"
	MainCheckout = "main checkout"
)

// Tab names of the Tasks screen.
const (
	TabTasks         = "Tasks"
	TabConversations = "Conversations"
	TabUsage         = "Usage"
)

// State words of a project row (spec §5.2) beyond the counted ones.
const (
	WordMissing = "missing"
	WordInSync  = "in sync"
	WordInvalid = "invalid"
	WordUnknown = LiveUnknown
)

// State words of a task (spec §5.3).
const (
	WordWaitingForYou = "waiting for you"
	WordSessionLost   = "session lost"
	WordWorking       = "working"
	WordInReview      = "in review"
	WordStopped       = "stopped"
)

// Fix commands of load problems.
const (
	FixWorkspace = "cairn doctor workspace"
	FixAgents    = "cairn doctor agents"
	FixTmux      = "install tmux, then: cairn doctor workspace"
	FixUsage     = "cairn agents usage --by project"
)

// Problem sentences.
const (
	TmuxNotFound = "tmux not found"
)

// LoadingText is shown while screen id loads for more than 150 ms.
func LoadingText(id ScreenID) string { return "Loading " + id.Title() + "…" }

// AsOf marks data kept after a failed refresh.
func AsOf(t time.Time) string { return "as of " + t.Format("15:04:05") }

// Age is a duration for a relative time: "45 s", "2 min", "3 h", "4 d".
func Age(d time.Duration) string {
	switch {
	case d < 0:
		d = 0
		fallthrough
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d/time.Hour))
	}
	return fmt.Sprintf("%d d", int(d/(24*time.Hour)))
}

// Ago is a relative time in a list: "2 min ago".
func Ago(now, t time.Time) string { return Age(now.Sub(t)) + " ago" }

// layoutWords is "3 windows, 5 panes".
func layoutWords(windows, panes int) string {
	return ui.Plural(windows, "window", "windows") + ", " + ui.Plural(panes, "pane", "panes")
}

// projectNotInConfig is the problem of a project detail asked for an id
// the config does not have.
func projectNotInConfig(id string) Problem {
	return Problem{Msg: "project " + ui.SafeLine(id) + " is not in the config",
		Fix: "cairn project add " + QuoteArgv([]string{ui.SafeLine(id)}) + " --root <dir>", Crit: true}
}

// tmuxProblem is the partial-load problem of a snapshot that failed.
func tmuxProblem(err error) Problem {
	if isNoTmux(err) {
		return Problem{Msg: TmuxNotFound, Fix: FixTmux}
	}
	return Problem{Msg: "cannot read tmux: " + Safe(err.Error()), Fix: FixWorkspace}
}
