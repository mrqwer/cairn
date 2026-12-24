// Package handoff is the pure model of a team handoff: a spec sent from one member to another
// (or to a role), discussed as a list of points, closed by both people accepting a final call.
// No IO, no clock: callers pass the time in.
package handoff

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// State of a handoff (borrowed from A2A, plus final-call).
type State string

const (
	StateSubmitted     State = "submitted"
	StateWorking       State = "working"
	StateInputRequired State = "input-required"
	StateFinalCall     State = "final-call"
	StateCompleted     State = "completed"
	StateRejected      State = "rejected"
	StateCanceled      State = "canceled"
)

// Terminal reports whether no further message is accepted.
func (s State) Terminal() bool {
	return s == StateCompleted || s == StateRejected || s == StateCanceled
}

// Kind of work a handoff carries.
type Kind string

const (
	KindSpec   Kind = "spec"
	KindBug    Kind = "bug"
	KindVerify Kind = "verify"
)

// Mode says how far agents may act on their own in a handoff. Agents post only in facts-auto;
// in review and manual their messages are drafts the owner sends (callers keep the drafts).
type Mode string

const (
	ModeFactsAuto Mode = "facts-auto"
	ModeReview    Mode = "review"
	ModeManual    Mode = "manual"
)

// Limits on stored text.
const (
	MaxSpec, MaxContract = 256 << 10, 256 << 10
	SoftSpec             = 16 << 10 // above this Warnings suggests splitting
	MaxText              = 64 << 10 // message text
	MaxTitle             = 200      // runes
	MaxEvidence          = 20       // items per message
	MaxEvidenceField     = 1 << 10  // bytes per Ref and per Note
	MaxOptions           = 5
	MaxField             = 1 << 10 // ref, parent, verify_by, member names, each option
	DefaultMaxAgentTurns = 20
	MaxAgentTurns        = 100 // the budget a handoff may set
	staleLimit           = 2
)

var (
	ErrForbidden = errors.New("forbidden")
	ErrConflict  = errors.New("conflict")
	ErrInvalid   = errors.New("invalid")
)

// Actor is who posts: a member's person or that member's agent.
type Actor struct {
	Member string `json:"member"`
	Agent  bool   `json:"agent,omitempty"`
}

// Evidence points at something in the author's own repo or the web. Never file content.
type Evidence struct {
	Ref  string `json:"ref"`            // path[:line] or URL
	Note string `json:"note,omitempty"` // ≤1 KiB
}

// Point is one open question, objection or proposal raised against a spec revision.
type Point struct {
	ID         int        `json:"id"`
	Kind       string     `json:"kind"`  // question|objection|proposal
	Class      string     `json:"class"` // fact|decision
	Text       string     `json:"text"`
	Evidence   []Evidence `json:"evidence,omitempty"`
	Options    []string   `json:"options,omitempty"`
	Status     string     `json:"status"` // open|resolved|needs-person
	Resolution string     `json:"resolution,omitempty"`
	By         Actor      `json:"by"`
	Rev        int        `json:"rev"`
	NeedsCall  bool       `json:"needs_call,omitempty"` // a person escalated it to a live call
}

// Message is one entry of the thread. Seq, At and Rev are set by Apply.
type Message struct {
	Seq      int        `json:"seq"`
	At       time.Time  `json:"at"`
	By       Actor      `json:"by"`
	Op       string     `json:"op"` // open|answer|resolve|revise|note|decide|accept|reject|cancel|reopen|call|claim
	Point    int        `json:"point,omitempty"`
	Text     string     `json:"text,omitempty"` // revise: the new spec (empty = unchanged); accept: "yes, if" conditions
	Evidence []Evidence `json:"evidence,omitempty"`
	Class    string     `json:"class,omitempty"`  // open: fact|decision
	PKind    string     `json:"p_kind,omitempty"` // open: question|objection|proposal
	Options  []string   `json:"options,omitempty"`
	Contract string     `json:"contract,omitempty"` // revise: the new contract (empty = unchanged)
	Rev      int        `json:"rev"`                // the spec revision current when posted
}

// Revision is one version of the spec and its contract.
type Revision struct {
	N        int       `json:"n"`
	Spec     string    `json:"spec"`
	Contract string    `json:"contract,omitempty"`
	By       Actor     `json:"by"`
	At       time.Time `json:"at"`
}

// Handoff is a spec from one member to a member or a role, with its discussion.
type Handoff struct {
	ID            string          `json:"id"`
	Title         string          `json:"title"`
	Kind          Kind            `json:"kind"`
	Ref           string          `json:"ref,omitempty"`
	Parent        string          `json:"parent,omitempty"`
	From          string          `json:"from"`
	To            string          `json:"to"` // member or role
	Receiver      string          `json:"receiver,omitempty"`
	VerifyBy      string          `json:"verify_by,omitempty"`
	Direct        bool            `json:"direct,omitempty"`
	Mode          Mode            `json:"mode"`
	State         State           `json:"state"`
	Revs          []Revision      `json:"revs"`
	Points        []Point         `json:"points,omitempty"`
	Msgs          []Message       `json:"msgs,omitempty"`
	AgentTurns    int             `json:"agent_turns"`
	StaleTurns    int             `json:"stale_turns"`
	MaxAgentTurns int             `json:"max_agent_turns"`
	Accepted      map[string]bool `json:"accepted,omitempty"`
	Created       time.Time       `json:"created"`
	Updated       time.Time       `json:"updated"`
	Due           *time.Time      `json:"due,omitempty"`
	Conditions    []string        `json:"conditions,omitempty"` // "yes, if" texts from accepts
	StateSince    time.Time       `json:"state_since"`          // waiting time = now - StateSince
}

// Event is something people are notified about. Kinds: new (emitted by the caller on create),
// needs-person, final-call, closed, and verify (To = [VerifyBy]; the caller creates the verify
// child from the completed handoff, with Conditions as checks).
type Event struct {
	Kind       string   `json:"kind"`
	Handoff    string   `json:"handoff"`
	To         []string `json:"to,omitempty"`
	Conditions []string `json:"conditions,omitempty"`
	// Reason says why a needs-person event came when no point newly needs a person: the
	// side named in To must act next (its agent, or the person).
	Reason string `json:"reason,omitempty"`
	// Urgent marks an event that blocks someone now (set by the hub on a direct handoff or one
	// due within a day); notification policy shows it at once.
	Urgent bool `json:"urgent,omitempty"`
}

// Options are the optional fields of New.
type Options struct {
	Ref, Parent, VerifyBy string
	Direct                bool
	Mode                  Mode
	MaxAgentTurns         int
	Due                   *time.Time
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

func checkText(name, s string, maxLen int) error {
	if len(s) > maxLen {
		return invalid("%s is %d bytes, limit %d", name, len(s), maxLen)
	}
	if !utf8.ValidString(s) {
		return invalid("%s is not valid UTF-8", name)
	}
	return nil
}

// New creates a handoff from a person. Agents only draft; sending is the person's action.
// The ID is left for the caller (the hub) to assign.
func New(from Actor, to, title string, k Kind, spec, contract string, opts Options, now time.Time) (Handoff, error) {
	if from.Agent {
		return Handoff{}, fmt.Errorf("%w: an agent cannot send a handoff, its owner does", ErrForbidden)
	}
	if from.Member == "" || to == "" {
		return Handoff{}, invalid("sender and recipient are required")
	}
	if to == from.Member {
		return Handoff{}, invalid("cannot hand off to yourself")
	}
	if title == "" || utf8.RuneCountInString(title) > MaxTitle {
		return Handoff{}, invalid("title must be 1..%d characters", MaxTitle)
	}
	if spec == "" {
		return Handoff{}, invalid("spec is empty")
	}
	switch k {
	case KindSpec, KindBug, KindVerify:
	default:
		return Handoff{}, invalid("unknown kind %q", k)
	}
	if opts.Mode == "" {
		opts.Mode = ModeFactsAuto
	}
	switch opts.Mode {
	case ModeFactsAuto, ModeReview, ModeManual:
	default:
		return Handoff{}, invalid("unknown mode %q", opts.Mode)
	}
	if opts.MaxAgentTurns < 0 || opts.MaxAgentTurns > MaxAgentTurns {
		return Handoff{}, invalid("max agent turns is 1..%d (0: default %d)", MaxAgentTurns, DefaultMaxAgentTurns)
	}
	if opts.MaxAgentTurns == 0 {
		opts.MaxAgentTurns = DefaultMaxAgentTurns
	}
	for _, c := range []struct {
		name, v string
		max     int
	}{
		{"title", title, MaxField}, {"spec", spec, MaxSpec}, {"contract", contract, MaxContract},
		{"ref", opts.Ref, MaxField}, {"parent", opts.Parent, MaxField}, {"verify_by", opts.VerifyBy, MaxField},
		{"from", from.Member, MaxField}, {"to", to, MaxField},
	} {
		if err := checkText(c.name, c.v, c.max); err != nil {
			return Handoff{}, err
		}
	}
	h := Handoff{
		Title: title, Kind: k, Ref: opts.Ref, Parent: opts.Parent, From: from.Member, To: to,
		VerifyBy: opts.VerifyBy, Direct: opts.Direct, Mode: opts.Mode, State: StateSubmitted,
		Revs:          []Revision{{N: 1, Spec: spec, Contract: contract, By: from, At: now}},
		MaxAgentTurns: opts.MaxAgentTurns, Created: now, Updated: now, StateSince: now,
	}
	if opts.Due != nil {
		d := *opts.Due
		h.Due = &d
	}
	if opts.Direct {
		// Fast path: sending is the sender's accept; the receiver accepts or opens a point.
		h.State = StateFinalCall
		h.Accepted = map[string]bool{from.Member: true}
	}
	return h, nil
}

// toIsMember reports whether the recipient is a member (true) or a role.
func (h Handoff) toIsMember(roles map[string]string) bool {
	_, ok := roles[h.To]
	return ok
}

// Side returns "sender", "receiver" or "" for a member. Before a role handoff has a receiver,
// every member of that role is on the receiver side.
func (h Handoff) Side(member string, roles map[string]string) string {
	switch {
	case member == "":
		return ""
	case member == h.From:
		return "sender"
	case h.Receiver != "":
		if member == h.Receiver {
			return "receiver"
		}
	case h.toIsMember(roles):
		if member == h.To {
			return "receiver"
		}
	case roles[member] == h.To:
		return "receiver"
	}
	return ""
}

// people returns the members to notify on one side ("sender", "receiver" or "both"), sorted.
// An unclaimed role handoff notifies every member of the role.
func (h Handoff) people(side string, roles map[string]string) []string {
	var out []string
	if side != "receiver" {
		out = append(out, h.From)
	}
	if side != "sender" {
		switch {
		case h.Receiver != "":
			out = append(out, h.Receiver)
		case h.toIsMember(roles):
			out = append(out, h.To)
		default:
			for m, r := range roles {
				if r == h.To && m != h.From {
					out = append(out, m)
				}
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// decider is the one deciding person of a side: the sender, or the receiver once claimed
// (the role name while an unclaimed role handoff waits for someone to pick it up).
func (h Handoff) decider(side string) string {
	if side == "sender" {
		return h.From
	}
	if h.Receiver != "" {
		return h.Receiver
	}
	return h.To
}

func other(side string) string {
	if side == "sender" {
		return "receiver"
	}
	return "sender"
}

// WaitingOn returns whose move the handoff needs now: the deciding person of that side (a role
// name for an unclaimed role handoff), or "" once it is closed. While agents work it names the
// person whose agent (or who) acts next, so an open handoff never waits on nobody.
func (h Handoff) WaitingOn(roles map[string]string) string {
	side, _ := h.next(roles)
	if side == "" {
		return ""
	}
	return h.decider(side)
}

// next returns the side whose move it is and the point that move is about (0: none).
func (h Handoff) next(roles map[string]string) (string, int) {
	switch h.State {
	case StateSubmitted:
		return "receiver", 0
	case StateFinalCall:
		if h.Receiver == "" || !h.Accepted[h.Receiver] {
			return "receiver", 0
		}
		return "sender", 0
	case StateWorking, StateInputRequired:
		// A point waiting for a person first: an agent escalates to its own person; a
		// person's point waits on the other side. Then the first open point: the side that did
		// not post last on it (an unanswered point waits on the other side, an answered one on
		// its raiser).
		for _, p := range h.Points {
			if p.Status == "needs-person" {
				s := h.Side(p.By.Member, roles)
				if !p.By.Agent {
					s = other(s)
				}
				return s, p.ID
			}
		}
		for _, p := range h.Points {
			if p.Status == "open" {
				last := p.By.Member
				for _, m := range h.Msgs {
					if m.Point == p.ID {
						last = m.By.Member
					}
				}
				return other(h.Side(last, roles)), p.ID
			}
		}
		return "receiver", 0
	}
	return "", 0
}

// Agenda lists the unresolved points a person escalated to a live call.
func (h Handoff) Agenda() []Point {
	var out []Point
	for _, p := range h.Points {
		if p.NeedsCall && p.Status != "resolved" {
			out = append(out, p)
		}
	}
	return out
}

// TemplateSections are the headings every spec/bug handoff body should have.
var TemplateSections = []string{"Context", "What is needed", "Contract", "Acceptance criteria", "Out of scope"}

// Warnings returns soft problems of the current spec: missing template sections (spec and bug
// handoffs) and a spec large enough that it probably holds more than one change.
func Warnings(h Handoff) []string {
	if len(h.Revs) == 0 {
		return nil
	}
	spec := h.Revs[len(h.Revs)-1].Spec
	var out []string
	if h.Kind == KindSpec || h.Kind == KindBug {
		var heads []string
		for line := range strings.Lines(spec) {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "#") {
				heads = append(heads, strings.ToLower(strings.TrimSpace(strings.TrimLeft(t, "#"))))
			}
		}
		for _, s := range TemplateSections {
			if !slices.ContainsFunc(heads, func(hd string) bool { return strings.HasPrefix(hd, strings.ToLower(s)) }) {
				out = append(out, fmt.Sprintf("missing section %q", s))
			}
		}
	}
	if len(spec) > SoftSpec {
		out = append(out, fmt.Sprintf("spec is %d KiB (over %d KiB): split it?", len(spec)>>10, SoftSpec>>10))
	}
	return out
}

func clone(h Handoff) Handoff {
	h.Revs = slices.Clone(h.Revs)
	h.Points = slices.Clone(h.Points)
	h.Msgs = slices.Clone(h.Msgs)
	h.Accepted = maps.Clone(h.Accepted)
	h.Conditions = slices.Clone(h.Conditions)
	return h
}
