package view

import (
	"fmt"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/ui"
)

// Every user-facing sentence, state word, empty text, hint and key label
// of the screens lives here, so the terminal UI and the web dashboard say
// the same thing (spec §4, §5.7). State words are exactly the CLI's.
const (
	WorkspacesSubtitle = "One project is one tmux session, described in one small file."
	WorkspacesEmpty    = "No projects yet. Add one: cairn project add <id> --root <dir>"
	TriageEmpty        = "No conversations here · Tab: the next filter · cairn agent import finds old ones"
	TriageSubtitle     = "Every conversation: put it in a project, name it, mark it, archive it"
	HomeEmpty          = "No projects yet · : add one (cairn project add <id> --root <dir>) · ? keys"
	NoDaily            = "no daily → /day"
	UnmanagedTitle     = "Not managed by cairn"
	DriftTitle         = "Made by hand in a managed session"
	PlanNothingToApply = "Nothing to apply. What was made by hand stays as it is until you keep it."
	WordByHand         = "made by hand"
	PlanEmpty          = "Nothing to do. tmux matches the config."
	PlanUnknown        = "tmux could not be read, so what apply would change is unknown. Check: cairn doctor workspace"
	PlanTitle          = "Plan"
	ConfigFileTitle    = "Config file"

	TasksSubtitle      = "Every AI agent session is a task with its own window, branch and history. After a reboot you resume it, you do not rebuild it."
	TasksEmpty         = `No tasks. Start one: cairn task new "<what to do>"`
	ConversationsEmpty = `No conversations. Start one with a task: cairn task new "<what to do>"`
	UsageNotLoaded     = "Usage is loaded on demand: it runs ccusage, up to 30 s. Load it: cairn agent usage --by project"
	UsageEmpty         = "No usage recorded yet."
	SessionGone        = "Session is gone. Run cairn sync first, then resume."
	NoTranscript       = "No conversation yet."
	ChangedFilesTitle  = "Changed files"
	NoChangedFiles     = "No changed files."

	KnowledgeSubtitle = "Plain Markdown notes written when work finishes. Each note points at the code it describes and is flagged when that code changes."
	NothingMatches    = "Nothing matches."
	StaleMark         = "check"
	AnchoredTitle     = "Anchored to"
	NoteTitle         = "Note"

	ConfigSubtitle = "Agent settings written once in the hub and rendered into each AI tool's own files. Approvals happen in a terminal."
	ConfigEmpty    = "No config items. Add one to the hub, or import what your tools have: cairn config adopt"
	DiffTitle      = "Diff"

	HostSubtitle       = "Optional. Makes a Linux laptop survive closing the lid and an empty battery: suspend first, hibernate later, refuse when hibernation cannot work."
	SleepPolicyTitle   = "Sleep policy"
	HostFilesTitle     = "Files cairn would write"
	HostFilesNote      = "needs root, run in a terminal"
	HostNoFiles        = "Nothing to write. The files are in place."
	HostFilesNotLoaded = "The files depend on this machine; they are worked out when the checks run. See them: cairn host plan"
	HostChecksNotRun   = "Checks have not run in this session. Run them: cairn doctor host"
	HostStale          = "root's saved copy of your settings is out of date"
	HostRefused        = "hibernation will be refused at sleep entry until: "

	HistorySubtitle = "Every config change is recorded. Undo restores the file as it was. Undo changes config only; run apply afterwards."
	HistoryEmpty    = "No config changes recorded yet."
	WordUndone      = "undone"
	WordLatest      = "latest"

	DoctorSubtitle = "Read-only health check. It never changes anything; each warning names the command that fixes it."
	DoctorNotRun   = "Doctor has not run in this session. Run it: cairn doctor"
	DoctorEmpty    = "No checks ran."

	SettingsSubtitle = "Every location has a default and can be changed. Nothing is hardcoded."
	SettingsEmpty    = "No settings found. See them: cairn config explain"
	TagDefault       = "default"
	TagChanged       = "changed"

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

// Live words of a pane (spec §5.2).
const (
	WordRunning    = "running"
	WordNotCreated = "not created"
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
	FixUsage     = "cairn agent usage --by project"
	FixKnowledge = "cairn doctor knowledge"
	FixConfig    = "cairn config doctor"
	FixHost      = "cairn doctor host"
	FixHostApply = "cairn host apply"
	FixHistory   = "cairn history"
	FixDoctor    = "cairn doctor"
	FixSettings  = "cairn config explain"
)

// Problem sentences.
const (
	TmuxNotFound = "tmux not found"
)

// LoadingText is shown while screen id loads for more than 150 ms.
func LoadingText(id ScreenID) string { return "Loading " + id.Title() + "…" }

// StaleAsOf marks Knowledge's check pills kept from the staleness check
// at t while a poll reloaded the list only.
func StaleAsOf(t time.Time) string { return "checks as of " + t.Format("15:04:05") }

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

// knowledgeEmpty is the Knowledge screen's empty sentence for root.
func knowledgeEmpty(root string) string {
	return "No notes in " + ui.SafeLine(root) + ". Finished tasks leave records here."
}

// undoRegrants is why the web refuses an undo that gives approvals back.
func undoRegrants(id string, items []string) string {
	return "Undoing this gives approvals back (" + strings.Join(items, ", ") + "); run cairn undo " + QuoteArgv([]string{id}) + " in a terminal"
}

// undoRegrantsUnchecked is why the web refuses an undo whose regrants could
// not be read.
func undoRegrantsUnchecked(id string) string {
	return "Whether undoing this gives approvals back could not be checked; run cairn undo " + QuoteArgv([]string{id}) + " in a terminal"
}

// Sentences of cairn web (spec §8.3).
const (
	// WebOpenURL is the whole page answered to a request without the
	// launch token: it says where the token is and nothing else.
	WebOpenURL = "Open the URL printed by cairn web --url"
	// WebWrongHost answers a request whose Host is not this server's own
	// (DNS rebinding).
	WebWrongHost = "This address is not cairn web's own. Open the URL printed by cairn web --url"
	// WebBusy answers a request beyond the concurrency limit.
	WebBusy = "cairn web is busy; try again in a moment"
	// WebTooLarge answers a request body over the limit.
	WebTooLarge = "The request is too large"
	// WebSlowBody answers a request body that did not arrive in time.
	WebSlowBody = "The request took too long to arrive"
	// WebForbidden answers a write that did not come from this server's own
	// page (wrong Origin, cross-site, missing or wrong form token).
	WebForbidden = "This request did not come from cairn web's own page; reload it and try again"
	// WebReadOnly answers a write on a read-only server.
	WebReadOnly = "cairn web runs read-only; run the command in a terminal"
	// WebNotFound answers an unknown page.
	WebNotFound = "No such page"
	// WebNotRunning is cairn web --url when no server runs.
	WebNotRunning = "cairn web is not running"
	// WebAddrHint follows the address cairn web prints when it starts or
	// finds a server running: the token is never printed there (a service's
	// stdout is the journal), only by cairn web --url.
	WebAddrHint = "  (the URL with its token: cairn web --url)"
	// WebRemoteWarning is printed when cairn web listens beyond loopback.
	WebRemoteWarning = "warning: cairn web listens on %s without TLS: the token crosses the network in clear; it runs read-only"
	// WebRemoteRefused refuses a non-loopback address without the flag.
	WebRemoteRefused = "refusing to listen on %s: pass --insecure-remote (read-only, no TLS)"
)

// WebAlreadyRunning refuses a second cairn web whose flags differ from the
// running server's, naming how that one runs.
func WebAlreadyRunning(addr, listen string, port int, readOnly bool) string {
	ro := "no"
	if readOnly {
		ro = "yes"
	}
	return "cairn web already runs at " + addr + " (listen " + listen + ", port " + itoa(port) + ", read-only: " + ro +
		"); stop it to start one with other flags, or run cairn web --url"
}

// Wording of the web dashboard's pages (spec §5.1, §5.7, §8.3): its frame,
// command blocks and links. The templates hold layout only.
const (
	Brand          = "cairn"
	FixPrefix      = "fix: "
	WebNavLabel    = "Sections"
	WebNowLabel    = "What needs you"
	WebActions     = "Commands"
	WebCopy        = "Copy"
	WebCopied      = "Copied"
	WebShowOnly    = "Run it in a terminal"
	WebLogHide     = "hide"
	WebLogShow     = "show"
	WebLogEmpty    = "Commands you copy are listed here."
	WebTheme       = "Theme"
	WebBack        = "← Back"
	WebFilter      = "Filter"
	WebSearch      = "Search notes and anchors"
	WebMore        = "Show more"
	WebWait        = "Wait for it"
	WebServerError = "cairn web could not build this page"
	WebLayoutTitle = "Layout"
	// WebAPINotFound and WebAPIFix answer an API request that names no
	// document or passes a parameter it does not take.
	WebAPINotFound = "No such API document"
	WebAPIFix      = "GET /api/v1/ one of: status, plan?project=, tasks, conversations?archived=1, usage?by=, " +
		"knowledge?q=, config/status, config/diff, history?limit=, doctor?scope=, host/plan, settings"
)

// Wording of the web's actions (spec §6, §8.4): the preview page, its
// refusals and the job page.
const (
	// WebRun is the link that opens an action's preview, and the button
	// of the preview that runs it.
	WebRun = "Run…"
	// WebRunConfirm is the preview's run button.
	WebRunConfirm = "Run it"
	// WebPreviewOf heads the rendered preview: the command that printed it.
	WebPreviewOf = "What it would do"
	// WebRunsCommand heads the exact command the run button runs.
	WebRunsCommand = "Runs"
	// WebFillIn heads the form that completes an action (title, mode).
	WebFillIn = "Fill in, then preview"
	// WebPreviewButton submits that form: a GET that shows the preview.
	WebPreviewButton = "Preview"
	// WebPlanChanged refuses a confirmation whose preview is not the one
	// shown now, was never shown, or already ran.
	WebPlanChanged = "The plan changed; review it again"
	// WebPromptUnread: an answer to a prompt this page did not read, or
	// answered already.
	WebPromptUnread = "that prompt was not read here or is answered already: read it again"
	// WebConfirmSlug labels the field a not-undoable run needs.
	WebConfirmSlug = "Type the task slug to confirm"
	// WebConfirmWrong refuses a not-undoable run whose typed slug is not
	// the task's.
	WebConfirmWrong = "The typed slug is not the task's; nothing ran"
	// WebNotUndoable marks a step that cannot be undone.
	WebNotUndoable = "not undoable"
	// WebPreviewFailed replaces the run button when the preview command
	// failed: there is nothing reviewed to run.
	WebPreviewFailed = "The preview failed, so nothing can run from it; run the command in a terminal"
	// WebNoRunner answers an action on a server that cannot run cairn.
	WebNoRunner = "cairn web cannot run commands here; run the command in a terminal"
	// WebUnknownAction answers an action id the web does not run.
	WebUnknownAction = "cairn web does not run this action; run it in a terminal"
	// WebJobTitle heads a job page.
	WebJobTitle = "Job"
	// WebJobRunning is a job's word until it exits.
	WebJobRunning = "running"
	// WebJobChanged is the word of a job whose item changed since the page
	// showed it (exit 3 of --expect-rev): nothing was written.
	WebJobChanged = "changed elsewhere — reload and retry"
	// WebJobCancel is the button that interrupts a running job.
	WebJobCancel = "Stop after this step"
	// WebJobEmpty stands in for a job that printed nothing yet.
	WebJobEmpty = "No output yet."
	// WebTrustTitle heads the trust preview of an Agent config item.
	WebTrustTitle = "Trust (approved on a terminal only)"
	// WebLoss and the rest head the lists of a finish preview.
	WebLoss, WebBlocked, WebUnmerged, WebUnpushed, WebChangedFiles = "Would lose", "Blocked", "Not merged", "Not pushed", "Changed files"
)

// WebFinishRefused replaces the run button of a finish that would lose
// work or is blocked: the CLI keeps --force to a terminal.
func WebFinishRefused(slug, mode string) string {
	return "This would lose work or is blocked; run cairn task finish " + QuoteArgv([]string{slug}) + " --" + mode + " in a terminal"
}

// WebTrustWhere says where a trust is approved.
func WebTrustWhere(cmd string) string { return "Approve it on a terminal: " + cmd }

// WebBadParam refuses a parameter of an action (400).
func WebBadParam(name, why string) string { return "parameter " + name + ": " + why }

// WebPageTitle is the browser title of a page: "Workspaces · cairn".
func WebPageTitle(title string) string { return title + " · " + Brand }

// WebFetchLabel is the link that runs screen id's on-demand load (tab: its
// tab), or "" when it has none: the doctor and host probes and ccusage.
func WebFetchLabel(id ScreenID, tab string) string {
	switch {
	case id == ScreenDoctor, id == ScreenHost:
		return "Run the checks"
	case id == ScreenTasks && tab == TabUsage:
		return "Load usage"
	}
	return ""
}

// WebRanAgo is the age of the doctor result kept from this session's run.
func WebRanAgo(now, at time.Time) string { return "checks ran " + Ago(now, at) }
