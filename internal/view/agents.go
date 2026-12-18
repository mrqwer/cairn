package view

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/workspace"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// AgentStore is the conversation record store of d.
func AgentStore(d xdg.Dirs, root fsx.Root) conv.Store {
	return conv.Store{Dir: filepath.Join(d.State, "agents"), Root: root}
}

// BindingOf finds the project and pane key conversation id is bound to.
func BindingOf(w *Workspace, convID string) (workspace.Project, string, bool) {
	for _, p := range w.Projects {
		if key, ok := p.AgentPaneKey(convID); ok {
			return p, key, true
		}
	}
	return workspace.Project{}, "", false
}

// AgentsStatus is the agent part of status --json.
type AgentsStatus struct {
	// Counts is the number of conversations per state, archived ones left
	// out. A live state (starting, working, waiting, idle) whose tool is not
	// running is counted as stopped: it is left over from a crash or reboot.
	Counts  map[string]int `json:"counts"`
	Waiting []WaitingConv  `json:"waiting"`
	// Risky are the live conversations (tool running) launched with flags
	// that skip the tool's permission checks (the "!" badge); agents ls
	// shows the mark on every conversation.
	Risky []RiskyConv `json:"risky"`
}

// RiskyConv is a live conversation launched with risky flags.
type RiskyConv struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project"`
	State   string `json:"state"`
}

// WaitingConv is a conversation waiting for the user.
type WaitingConv struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project"`
	Task    string `json:"task"`
	Reason  string `json:"reason"`
}

// LiveState reports whether s means the conversation's tool runs.
func LiveState(s string) bool {
	switch s {
	case conv.StateStarting, conv.StateWorking, conv.StateWaiting, conv.StateIdle:
		return true
	}
	return false
}

// StateOf is the recorded state of c; a record without one is starting.
func StateOf(c conv.Conversation) string {
	if c.State == "" {
		return conv.StateStarting
	}
	return c.State
}

// ReadAgentsStatus folds the records into counts. It reads the record file,
// the curated overlays and, for live states, the conversation's lock file;
// it never calls tmux or a tool. liveOnly reads the overlays of records in
// a live state only and counts nothing else (enough for the badge).
func ReadAgentsStatus(s conv.Store, liveOnly bool) (AgentsStatus, error) {
	st := AgentsStatus{Counts: map[string]int{}, Waiting: []WaitingConv{}, Risky: []RiskyConv{}}
	var cs []conv.Conversation
	var err error
	if liveOnly {
		cs, err = s.Scan(func(c conv.Conversation) bool { return LiveState(StateOf(c)) })
	} else {
		cs, err = s.List(conv.Filter{})
	}
	if err != nil {
		return st, err
	}
	for _, c := range cs {
		state := StateOf(c)
		if LiveState(state) && !s.LockLive(c.Tool, "cairn-"+c.ID) {
			state = conv.StateStopped
		}
		st.Counts[state]++
		if c.Risk && LiveState(state) {
			st.Risky = append(st.Risky, RiskyConv{ID: c.ID, Name: c.Name, Project: c.Project, State: state})
		}
		if state == conv.StateWaiting {
			st.Waiting = append(st.Waiting, WaitingConv{ID: c.ID, Name: c.Name, Project: c.Project, Task: c.Task, Reason: c.WaitingReason})
		}
	}
	return st, nil
}

// Badge is "2 waiting · 3 working", or "" when nobody waits or works.
func (st AgentsStatus) Badge() string {
	var parts []string
	for _, k := range []string{conv.StateWaiting, conv.StateWorking} {
		if n := st.Counts[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k))
		}
	}
	return strings.Join(parts, " · ")
}

// Total is the number of conversations counted.
func (st AgentsStatus) Total() int {
	n := 0
	for _, v := range st.Counts {
		n += v
	}
	return n
}

// ConvJSON is one conversation in agents ls --json.
type ConvJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Tool    string `json:"tool"`
	// Account is the tool account it runs on (omitted for main).
	Account  string   `json:"account,omitempty"`
	NativeID string   `json:"native_id"`
	Project  string   `json:"project"`
	Task     string   `json:"task"`
	State    string   `json:"state"`
	Tags     []string `json:"tags"`
	Pane     string   `json:"pane"`
	Profile  string   `json:"profile"`
	Risk     bool     `json:"risk"`
	Archived bool     `json:"archived"`
	// ForkedFrom is the conversation this one was forked from.
	ForkedFrom     string    `json:"forked_from,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	LastActivityAt time.Time `json:"last_activity_at"`
	// Title is the first user prompt (one line, at most 60 characters) and
	// LastActive the transcript's modification time; both are omitted when
	// no transcript is found.
	Title      string     `json:"title,omitempty"`
	LastActive *time.Time `json:"last_active,omitempty"`
	// Rev is its revision (conv.Rev), for --expect-rev.
	Rev string `json:"rev"`
	// ObservedState is working or idle when a tool process started by
	// hand runs it (State is then what cairn recorded); omitted otherwise.
	ObservedState string `json:"observed_state,omitempty"`
	// Ctx is its context health (agent ls --ctx only, with a transcript).
	Ctx *CtxJSON `json:"ctx,omitempty"`
}

// CtxJSON is the context health of agent ls --ctx --json: the last input
// in tokens, the model's window and the percentage (both omitted when
// unknown), the compactions and the last one's time.
type CtxJSON struct {
	Model       string     `json:"model,omitempty"`
	Tokens      int64      `json:"tokens"`
	Window      int64      `json:"window,omitempty"`
	Pct         *int       `json:"pct,omitempty"`
	Compactions int        `json:"compactions"`
	LastCompact *time.Time `json:"last_compact,omitempty"`
}

// CtxJSONOf is c as CtxJSON.
func CtxJSONOf(c ConvCtx) *CtxJSON {
	j := &CtxJSON{Model: ui.SafeLine(c.Model), Tokens: c.Tokens, Window: c.Window, Compactions: c.Compactions}
	if c.Known() {
		pct := c.Pct
		j.Pct = &pct
	}
	if !c.LastCompact.IsZero() {
		t := c.LastCompact
		j.LastCompact = &t
	}
	return j
}

// Conversations is agents ls --json: the records f selects ([] when none).
// The pane comes from the bindings in the config, which undo restores; the
// record's copy may be stale. When the workspace cannot be loaded the
// record's pane is kept.
func Conversations(e Env, f conv.Filter) ([]ConvJSON, error) {
	return ConversationsCtx(context.Background(), e, f, false)
}

// ConversationsCtx is Conversations with the observed state of each
// conversation that runs untracked and, withCtx, its context health.
func ConversationsCtx(ctx context.Context, e Env, f conv.Filter, withCtx bool) ([]ConvJSON, error) {
	st := AgentStore(e.Dirs, e.Root)
	cs, err := st.List(f)
	if err != nil {
		return nil, err
	}
	if w, err := LoadWorkspace(e); err == nil {
		for i := range cs {
			cs[i].Pane = ""
			if _, key, ok := BindingOf(w, cs[i].ID); ok {
				cs[i].Pane = key
			}
		}
	}
	titles := ConvTitles(e, cs)
	states := make(map[string]string, len(cs))
	for _, c := range cs {
		states[c.ID] = ConvState(st, c)
	}
	observed := ObservedStates(ctx, e, cs, states, titles, time.Now())
	var ctxs map[string]ConvCtx
	if withCtx {
		ctxs = ConvCtxs(e, cs, titles)
	}
	rows := make([]ConvJSON, 0, len(cs))
	for _, c := range cs {
		// Records are written by hooks and tools: their free text leaves
		// without control characters (ids and states are validated).
		tags := []string{}
		for _, tg := range c.Tags {
			tags = append(tags, ui.SafeLine(tg))
		}
		rows = append(rows, ConvJSON{ID: c.ID, Name: ui.SafeLine(c.Name), Purpose: ui.SafeLine(c.Purpose), Tool: ui.SafeLine(c.Tool), Account: ui.SafeLine(c.Account),
			NativeID: ui.SafeLine(c.NativeID), Project: ui.SafeLine(c.Project), Task: c.Task, State: ui.SafeLine(c.State), Tags: tags,
			Pane: ui.SafeLine(c.Pane), Profile: ui.SafeLine(c.Profile), Risk: c.Risk,
			Archived: c.ArchivedAt != nil || c.State == conv.StateArchived, ForkedFrom: c.ForkedFrom, CreatedAt: c.CreatedAt, LastActivityAt: c.LastActivityAt, Rev: conv.Rev(c)})
		r := &rows[len(rows)-1]
		if ti, ok := titles[c.ID]; ok {
			r.Title, r.LastActive = ti.Title, &ti.LastActive
		}
		r.ObservedState = observed[c.ID]
		if withCtx {
			r.Ctx = CtxJSONOf(ctxs[c.ID])
		}
	}
	return rows, nil
}
