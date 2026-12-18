package view

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// The two sections above home's project rows (spec v3 §3.2, §3.3): Needs
// you (permission prompts first, then questions, then finished turns not
// yet dealt with) and Working (live, busy conversations). Each is hidden
// when empty.

// What a waiting conversation waits for (HomeConv.Waiting).
const (
	WaitingPermission = "permission"
	WaitingInput      = "input"
)

// DoneFresh is how far back Needs you looks for finished turns (idle,
// done, failed) not yet read: newer than their read mark (seen.go).
const DoneFresh = 24 * time.Hour

// waitingFor is what conversation c in state waits for: what its hook
// recorded (conv.WaitingFor), else a permission prompt when the tool's
// reason says so ("Claude needs your permission to use Bash"), else input.
func waitingFor(c conv.Conversation, state string) string {
	switch {
	case state != conv.StateWaiting:
		return ""
	case c.WaitingFor != "":
		return c.WaitingFor
	case strings.Contains(strings.ToLower(c.WaitingReason), "permission"):
		return WaitingPermission
	}
	return WaitingInput
}

// pendingOf is the call a conversation waiting for permission waits on,
// as its hook announced it (the approvals capture): "Bash: go test ./...".
func pendingOf(c conv.Conversation, waiting string) string {
	if waiting == WaitingPermission && c.PendingTool != nil && c.PendingTool.Summary != "" {
		return c.PendingTool.Tool + ": " + c.PendingTool.Summary
	}
	return ""
}

// finished reports a state whose turn is over: the user's move.
func finished(state string) bool {
	return state == conv.StateIdle || state == conv.StateDone || state == conv.StateFailed
}

// needRank orders Needs you: permission, then input, then finished turns
// not read yet within DoneFresh (-1: not in it).
func needRank(c HomeConv, now time.Time) int {
	switch {
	case c.State == conv.StateWaiting && c.Waiting == WaitingPermission:
		return 0
	case c.State == conv.StateWaiting:
		return 1
	case finished(c.State) && c.Unread && now.Sub(c.At) < DoneFresh:
		return 2
	}
	return -1
}

// working reports a conversation of the Working section: busy or
// starting.
func working(c HomeConv) bool {
	return c.State == conv.StateWorking || c.State == conv.StateStarting
}

// sections fills h.NeedsYou and h.WorkingNow from every conversation of h
// (projects, implicit projects, unassigned). Needs you: by rank, waiting
// ones longest-waiting first, finished ones newest first; Working: newest
// first. Ties by id, so a refresh keeps the order.
func (h *Home) sections(now time.Time) {
	var all []HomeConv
	for _, hp := range homeRowsOf(h) {
		all = append(all, hp.Convs...)
	}
	all = append(all, h.Unassigned...)
	h.NeedsYou, h.WorkingNow = nil, nil
	for _, c := range all {
		switch {
		case needRank(c, now) >= 0:
			h.NeedsYou = append(h.NeedsYou, c)
		case working(c):
			h.WorkingNow = append(h.WorkingNow, c)
		}
	}
	slices.SortStableFunc(h.NeedsYou, func(a, b HomeConv) int {
		if ra, rb := needRank(a, now), needRank(b, now); ra != rb {
			return ra - rb
		}
		if a.State == conv.StateWaiting {
			if c := a.At.Compare(b.At); c != 0 {
				return c // waited longest first
			}
		} else if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	slices.SortStableFunc(h.WorkingNow, func(a, b HomeConv) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
}

// homeRowsOf are the declared projects, then the implicit ones.
func homeRowsOf(h *Home) []HomeProject {
	return append(slices.Clip(h.Projects), h.Implicit...)
}

// ToolAt is how a section row names a conversation's tool and account:
// "claude" on the tool's own login, "claude@work" on another.
func ToolAt(c HomeConv) string {
	if c.Account == "" || c.Account == "main" {
		return c.Tool
	}
	return c.Tool + "@" + c.Account
}

// NeedWhat is what a Needs you row says the conversation waits on: the
// pending call, else the tool's reason with claude's boilerplate cut
// ("Claude needs your permission to use Bash" → "permission: Bash"), else
// the kind of wait or how the turn ended.
func NeedWhat(c HomeConv) string {
	r := c.Reason
	lr := strings.ToLower(r)
	switch {
	case c.Waiting == WaitingPermission && c.Pending != "":
		return c.Pending
	case c.Waiting == WaitingPermission:
		if i := strings.Index(lr, "permission to use "); i >= 0 {
			r = r[i+len("permission to use "):]
		}
		if r == "" || strings.EqualFold(r, "permission") {
			r = c.Tool // the tool's words say no more than "permission"
		}
		return strings.TrimSuffix("permission: "+r, ": ")
	case c.State == conv.StateWaiting && (r == "" || strings.Contains(lr, "waiting for your input")):
		return "waiting for input"
	case c.State == conv.StateWaiting:
		return r
	case c.State == conv.StateFailed:
		return "failed"
	}
	return "finished"
}

// ResumeHereAction is Enter on a conversation when cairn runs outside
// tmux (spec v3 §3.3, §9.2): the UI exits and the resume runs in this
// terminal (exec). One running in its pane (bound and live) is gone to as
// it is (the pane is attached); any other with a project resumes in its
// own directory, so no tmux session or pane is opened unasked; one without
// a project resumes in its own directory anyway (agent open does that for
// it). A directory that is gone is refused before the UI exits.
func ResumeHereAction(c HomeConv) Action {
	a := resumeAction(c.ID)
	a.Mode = ModeExec
	if c.Bound && c.Live || c.Cwd == "" || c.Project == "" {
		return a
	}
	if fi, err := os.Stat(c.Cwd); err != nil || !fi.IsDir() {
		a.Disabled = "its directory " + ui.SafeLine(c.Cwd) + " is gone; resume it elsewhere: cairn agent open " + c.ID + " --cwd <dir>"
		return a
	}
	a.Argv = argThen([]string{"agent", "open"}, c.ID, "--cwd="+c.Cwd)
	return a
}

// Section titles.
const (
	NeedsYouTitle   = "Needs you"
	WorkingNowTitle = "Working"
	NothingNeedsYou = "nothing needs you"
)

// SectionRow is a section's title line: "Needs you (3)".
func SectionRow(title string, n int) string { return title + " (" + itoa(n) + ")" }

// Action ids of answering a conversation from home (spec v3 §3.2, §8.1).
const (
	ActionApprove = "agents.approve"
	ActionDeny    = "agents.deny"
	ActionReply   = "agents.send"
)

// AnswerActions are the answers a Needs you row offers: y approve once
// and ! deny for a permission prompt, R reply for a conversation in its
// pane waiting for input or done with its turn (none for an observed
// state: no hook reported it). Approve and deny first
// read the prompt (Preview: the CLI shows it, checked, with the token
// that answers exactly it); the run is the command it printed.
func AnswerActions(c HomeConv) []Action {
	if !c.Bound || c.Observed { // an observed state is a guess: nothing to answer
		return nil
	}
	switch {
	case c.Waiting == WaitingPermission:
		return []Action{
			{ID: ActionApprove, Label: "Approve once", Key: "y", Argv: withArg([]string{"agent", "approve"}, c.ID),
				Preview: argThen([]string{"agent", "approve"}, c.ID, "--json"), Mode: ModeRun, Web: ModeConfirm, NotUndoable: true},
			{ID: ActionDeny, Label: "Deny", Key: "!", Argv: withArg([]string{"agent", "deny"}, c.ID),
				Preview: argThen([]string{"agent", "deny"}, c.ID, "--json"), Mode: ModeRun, Web: ModeConfirm, NotUndoable: true},
		}
	case c.State == conv.StateWaiting || c.State == conv.StateIdle:
		return []Action{{ID: ActionReply, Label: "Reply", Key: "R", Argv: append(withArg([]string{"agent", "send"}, c.ID), "--"),
			Mode: ModeRun, Web: ModeShow, NotUndoable: true}}
	}
	return nil
}

// Words of answering from home.
const (
	FormReply   = "Reply (one line, then Enter)"
	FieldReply  = "Reply"
	ReplyEmpty  = "type the reply first"
	ApproveOff  = "cairn does not approve this tool's prompts yet: answer in its pane, or ! denies"
	PromptGone  = "no permission prompt to answer"
	ReadingAsk  = "reading the prompt…"
	PromptMoved = "the prompt came back after the cursor moved: press y again"
	// ReadingStop and StopMoved: the terminal UI reads a stop's plan
	// before it asks y/N.
	ReadingStop = "reading what the stop closes…"
	StopMoved   = "the stop's plan came back after the cursor moved: press s again"
	ReplyOff    = "it is not waiting for a reply in its pane"
)

// PromptRead is a prompt as cairn agent approve|deny <id> --json showed
// it: the argv that answers exactly it (from "cairn" on, word by word as
// the CLI printed it), its --prompt token, the command the prompt asks
// about and the tool.
type PromptRead struct {
	Argv          []string
	Token         string
	Command, Tool string
}

// ReadPrompt checks the output out (exit code) of the prompt read of
// action id (ActionApprove or ActionDeny) on conversation convID, as
// every surface checks it before it asks: the answer is the CLI's argv
// for this conversation and verb, "cairn agent <verb> <id> --prompt
// <token>" exactly. Refused, the second result says why (the CLI's own
// reason, ApproveOff when the CLI offers deny only, else PromptGone).
func ReadPrompt(out []byte, code int, convID, id string) (PromptRead, string) {
	if code != 0 {
		return PromptRead{}, CLIReason(out, PromptGone)
	}
	var j struct {
		ID      string   `json:"id"`
		Tool    string   `json:"tool"`
		Command string   `json:"command"`
		Approve []string `json:"approve"`
		Deny    []string `json:"deny"`
	}
	if i, k := bytes.IndexByte(out, '{'), bytes.LastIndexByte(out, '}'); i < 0 || k < i || json.Unmarshal(out[i:k+1], &j) != nil {
		return PromptRead{}, PromptGone
	}
	argv, verb := j.Approve, "approve"
	if id == ActionDeny {
		argv, verb = j.Deny, "deny"
	}
	if j.ID != convID || len(argv) != 6 || argv[0] != "cairn" || argv[1] != "agent" || argv[2] != verb ||
		argv[3] != j.ID || argv[4] != "--prompt" || argv[5] == "" {
		if verb == "approve" && len(j.Approve) == 0 && len(j.Deny) > 0 {
			return PromptRead{}, ApproveOff
		}
		return PromptRead{}, PromptGone
	}
	return PromptRead{Argv: argv, Token: argv[5], Command: j.Command, Tool: j.Tool}, ""
}

// CLIReason is the first line of a cairn command's output without its
// "cairn:" prefix (why it refused), else def.
func CLIReason(out []byte, def string) string {
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "cairn:")); l != "" {
			return l
		}
	}
	return def
}

// FindHomeConv is conversation id as home shows it (its project, pane
// and what it waits for), read now; false when home does not show it
// (archived, unknown).
func FindHomeConv(ctx context.Context, src Source, id string) (HomeConv, bool, error) {
	wd, err := src.Workspace(ctx)
	if err != nil {
		return HomeConv{}, false, err
	}
	td, err := src.Tasks(ctx)
	if err != nil {
		return HomeConv{}, false, err
	}
	h := BuildHome(&wd, &td)
	all := slices.Clone(h.Unassigned)
	for _, hp := range homeRowsOf(&h) {
		all = append(all, hp.Convs...)
	}
	for _, c := range all {
		if c.ID == id {
			return c, true, nil
		}
	}
	return HomeConv{}, false, nil
}
