package view

import (
	"slices"
	"strings"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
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

// DoneFresh is how long a done or failed conversation stays in Needs you:
// cairn keeps no read marks, so a finished turn counts as unread for a
// day (or until it is resumed or archived).
const DoneFresh = 24 * time.Hour

// waitingFor is what conversation c in state waits for: a permission prompt
// when the tool's waiting reason says so (claude's Notification:
// "Claude needs your permission to use Bash"), else input.
//
// Hook point for the approvals capture (spec v3 WP14): once the record
// carries what it waits for (conv.WaitingFor), that wins over the reason.
func waitingFor(c conv.Conversation, state string) string {
	if state != conv.StateWaiting {
		return ""
	}
	if strings.Contains(strings.ToLower(c.WaitingReason), "permission") {
		return WaitingPermission
	}
	return WaitingInput
}

// needRank orders Needs you: permission, then input, then done or failed
// (-1: not in it).
func needRank(c HomeConv, now time.Time) int {
	switch {
	case c.State == conv.StateWaiting && c.Waiting == WaitingPermission:
		return 0
	case c.State == conv.StateWaiting:
		return 1
	case (c.State == conv.StateDone || c.State == conv.StateFailed) && now.Sub(c.At) < DoneFresh:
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
// pending command or the tool's reason, else the kind of wait or the
// state.
func NeedWhat(c HomeConv) string {
	switch {
	case c.Reason != "":
		return c.Reason
	case c.State == conv.StateWaiting && c.Waiting == WaitingPermission:
		return "permission"
	case c.State == conv.StateWaiting:
		return "waiting for input"
	}
	return c.State
}

// ResumeHereAction is Enter on a conversation when cairn runs outside
// tmux (spec v3 §3.3, §9.2): the UI exits and the resume runs in this
// terminal (exec). A live conversation is gone to as it is (its pane is
// attached); any other resumes in its own directory, so it never opens a
// tmux session the user did not ask for.
func ResumeHereAction(c HomeConv) Action {
	a := resumeAction(c.ID)
	a.Mode = ModeExec
	if c.Cwd != "" && !c.Live {
		a.Argv = argThen([]string{"agent", "open"}, c.ID, "--cwd="+c.Cwd)
	}
	return a
}

// Section titles and their previews.
const (
	NeedsYouTitle   = "Needs you"
	WorkingNowTitle = "Working"
	NeedsYouHelp    = "permission prompts first, then questions, then turns finished in the last day · Enter goes there · d archives"
	WorkingNowHelp  = "conversations at work right now · Enter goes there"
)

// SectionRow is a section's title line: "Needs you (3)".
func SectionRow(title string, n int) string { return title + " (" + itoa(n) + ")" }
