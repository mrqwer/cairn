// Package conv holds the conversation record and its append-only JSONL store.
package conv

import "time"

// Conversation states (spec §9.3).
const (
	StateStarting = "starting"
	StateWorking  = "working"
	StateWaiting  = "waiting"
	StateIdle     = "idle"
	StateDone     = "done"
	StateFailed   = "failed"
	StateStopped  = "stopped"
	StateArchived = "archived"
	// StateQueued waits for a free slot under agents.max_running; no tool
	// runs.
	StateQueued = "queued"
)

// State sources: how the current state was learned.
const (
	SourceHook     = "hook"
	SourceNative   = "native"
	SourceObserved = "observed"
)

// Conversation is one agent conversation (spec §9.3). Pane is the @cairn_p
// key of the owning pane, not a tmux id.
type Conversation struct {
	ID       string `json:"id"`
	Tool     string `json:"tool,omitempty"`
	NativeID string `json:"native_id,omitempty"`
	// PriorNativeIDs are the tool's earlier ids of this conversation,
	// oldest first: claude continues under a new session id after a
	// compaction or resume, and its earlier transcripts stay its history.
	PriorNativeIDs []string `json:"prior_native_ids,omitempty"`
	Name           string   `json:"name,omitempty"`
	Purpose        string   `json:"purpose,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Project        string   `json:"project,omitempty"`
	// ProjectManual is set when the project was chosen explicitly (agents
	// new --project, an attach with --cwd): imports never re-derive it.
	ProjectManual bool   `json:"project_manual,omitempty"`
	Task          string `json:"task,omitempty"`
	Cwd           string `json:"cwd,omitempty"`
	Worktree      string `json:"worktree,omitempty"`
	Branch        string `json:"branch,omitempty"`
	Profile       string `json:"profile,omitempty"`
	// Model, when set, is passed to the tool as its model on launch over
	// the profile's (agent set --model; kept in the curated overlay).
	Model string `json:"model,omitempty"`
	// Account is the tool account the conversation runs on ("" is main).
	Account string `json:"account,omitempty"`
	// Risk is set when the conversation was launched (or created) with
	// flags that skip the tool's permission checks or sandbox, allowed by
	// the project's i_understand_the_risk; it is shown as a "!" badge.
	Risk          bool     `json:"risk,omitempty"`
	LaunchArgv    []string `json:"launch_argv,omitempty"`
	State         string   `json:"state,omitempty"`
	StateSource   string   `json:"state_source,omitempty"`
	WaitingReason string   `json:"waiting_reason,omitempty"`
	// WaitingFor says what a waiting conversation waits for: "permission"
	// (a permission prompt) or "input" (empty: unknown).
	WaitingFor string `json:"waiting_for,omitempty"`
	// PendingTool is the tool call the tool's hook announced last (claude
	// PreToolUse), kept while the conversation works or waits for
	// permission on it; cairn agent approve checks the screen against it.
	PendingTool    *PendingTool `json:"pending_tool,omitempty"`
	LastActivityAt time.Time    `json:"last_activity_at"`
	Pane           string       `json:"pane,omitempty"`
	ParentID       string       `json:"parent_id,omitempty"`
	// ForkedFrom is the id of the conversation this one was forked from,
	// and ForkedFromNative the tool's id of it at the fork: the first
	// launch runs the tool's fork command on it.
	ForkedFrom       string `json:"forked_from,omitempty"`
	ForkedFromNative string `json:"forked_from_native,omitempty"`
	// ForkPendingSince is set when a fork ran but the tool's id of the new
	// conversation was not found: a relaunch retries the discovery (from
	// this time) instead of forking again.
	ForkPendingSince *time.Time `json:"fork_pending_since,omitempty"`
	HandoffFrom      string     `json:"handoff_from,omitempty"`
	TranscriptRef    string     `json:"transcript_ref,omitempty"`
	TranscriptParser string     `json:"transcript_parser,omitempty"`
	Summary          string     `json:"summary,omitempty"`
	Pinned           bool       `json:"pinned,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	ArchivedAt       *time.Time `json:"archived_at,omitempty"`
	AdapterVersion   string     `json:"adapter_version,omitempty"`
	// IgnoredEvents counts hook events that were not applied: invalid
	// transitions, stale or unknown events.
	IgnoredEvents int `json:"ignored_events,omitempty"`

	// The record's own profile and the overlay's, when the overlay set
	// one: a record write keeps the record's (forRecord).
	recProfile string
	ovProfile  *string
}

// forRecord is c as its record line: what only the curated overlay sets
// (its profile, the model) is not copied into the record, so an undo of
// the overlay brings the record's values back.
func (c Conversation) forRecord() Conversation {
	if c.ovProfile != nil && c.Profile == *c.ovProfile {
		c.Profile = c.recProfile
	}
	c.Model = ""
	return c
}

// What a waiting conversation waits for (Conversation.WaitingFor).
const (
	WaitingPermission = "permission"
	WaitingInput      = "input"
)

// PendingTool is one announced tool call: the tool's name and a redacted
// summary of at most 200 runes (the command of a shell call, the path of
// an edit, the URL of a fetch).
type PendingTool struct {
	// ID is the tool's own id of the call ("" when the hook gave none).
	ID   string `json:"id,omitempty"`
	Tool string `json:"tool"`
	// Kind says how Summary is compared with the screen: command, path
	// or url.
	Kind    string `json:"kind,omitempty"`
	Summary string `json:"summary,omitempty"`
	// Cut: Summary is the start of a longer value.
	Cut bool      `json:"cut,omitempty"`
	At  time.Time `json:"at"`
}

// Identity names one announced call: the tool's id of it, else its time
// and summary. An answer is bound to it.
func (p *PendingTool) Identity() string {
	if p == nil {
		return ""
	}
	if p.ID != "" {
		return "id:" + p.ID
	}
	return "at:" + p.At.UTC().Format(time.RFC3339Nano) + "|" + p.Summary
}

// Filter selects conversations; empty fields match everything. Archived
// conversations are hidden unless Archived is true. Since matches on
// LastActivityAt.
type Filter struct {
	Project, Task, Tool, State, Tag string
	Archived                        bool
	Since                           time.Time
}

func (c Conversation) isArchived() bool {
	return c.ArchivedAt != nil || c.State == StateArchived
}

func (f Filter) match(c Conversation) bool {
	if c.isArchived() && !f.Archived && f.State != StateArchived {
		return false
	}
	if f.Project != "" && c.Project != f.Project {
		return false
	}
	if f.Task != "" && c.Task != f.Task {
		return false
	}
	if f.Tool != "" && c.Tool != f.Tool {
		return false
	}
	if f.State != "" && c.State != f.State {
		return false
	}
	if f.Tag != "" {
		found := false
		for _, t := range c.Tags {
			if t == f.Tag {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if !f.Since.IsZero() && c.LastActivityAt.Before(f.Since) {
		return false
	}
	return true
}

// ValidID reports whether s is a usable conversation id: it is put into file
// names, tmux options and hook commands, so only
// [A-Za-z0-9][A-Za-z0-9_-]{0,62} is accepted.
func ValidID(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || (i > 0 && (c == '_' || c == '-'))
		if !ok {
			return false
		}
	}
	return true
}

// Match reports whether c passes f, as List decides.
func (f Filter) Match(c Conversation) bool { return f.match(c) }
