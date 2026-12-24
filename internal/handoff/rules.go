package handoff

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// personOnly ops: an agent token can never decide, accept, close, reopen or call a meeting.
var personOnly = map[string]bool{"decide": true, "accept": true, "reject": true, "cancel": true, "reopen": true, "call": true, "claim": true}

var knownOps = map[string]bool{"open": true, "answer": true, "resolve": true, "revise": true, "note": true,
	"decide": true, "accept": true, "reject": true, "cancel": true, "reopen": true, "call": true, "claim": true}

func validate(m Message) error {
	if m.By.Member == "" {
		return invalid("author is required")
	}
	if err := checkText("author", m.By.Member, MaxField); err != nil {
		return err
	}
	if !knownOps[m.Op] {
		return invalid("unknown op %q", m.Op)
	}
	switch m.PKind {
	case "", "question", "objection", "proposal":
	default:
		return invalid("unknown point kind %q", m.PKind)
	}
	switch m.Class {
	case "", "fact", "decision":
	default:
		return invalid("unknown class %q", m.Class)
	}
	textMax := MaxText
	if m.Op == "revise" {
		textMax = MaxSpec
	}
	if err := checkText("text", m.Text, textMax); err != nil {
		return err
	}
	if m.Contract != "" && m.Op != "revise" {
		return invalid("a contract is posted only with revise")
	}
	if err := checkText("contract", m.Contract, MaxContract); err != nil {
		return err
	}
	if len(m.Evidence) > MaxEvidence {
		return invalid("%d evidence items, limit %d", len(m.Evidence), MaxEvidence)
	}
	for _, e := range m.Evidence {
		if e.Ref == "" && e.Note == "" {
			return invalid("empty evidence item")
		}
		if err := checkText("evidence ref", e.Ref, MaxEvidenceField); err != nil {
			return err
		}
		if err := checkText("evidence note (a reference, never file content)", e.Note, MaxEvidenceField); err != nil {
			return err
		}
	}
	if len(m.Options) > MaxOptions {
		return invalid("%d options, limit %d", len(m.Options), MaxOptions)
	}
	for _, o := range m.Options {
		if o == "" {
			return invalid("empty option")
		}
		if err := checkText("option", o, MaxField); err != nil {
			return err
		}
	}
	switch m.Op {
	case "open":
		if m.PKind == "" || m.Class == "" || m.Text == "" {
			return invalid("open needs a point kind, a class and text")
		}
	case "answer", "decide":
		if m.Point <= 0 || m.Text == "" {
			return invalid("%s needs a point and text", m.Op)
		}
	case "resolve", "reopen", "call":
		if m.Point <= 0 {
			return invalid("%s needs a point", m.Op)
		}
	case "note":
		if m.Text == "" {
			return invalid("empty note")
		}
	case "revise":
		if m.Text == "" && m.Contract == "" {
			return invalid("revise needs a new spec or contract")
		}
	}
	return nil
}

// Apply validates m against the rules and, if allowed, records it and moves the state.
// On error the handoff is unchanged. roles maps member → role. The returned events are the
// notifications to send (never "new", which the caller emits on create).
func (h *Handoff) Apply(m Message, roles map[string]string, now time.Time) ([]Event, error) {
	if err := validate(m); err != nil {
		return nil, err
	}
	if h.State.Terminal() {
		return nil, fmt.Errorf("%w: handoff is %s", ErrConflict, h.State)
	}
	if m.By.Agent {
		if personOnly[m.Op] {
			return nil, fmt.Errorf("%w: an agent cannot %s, only a person can", ErrForbidden, m.Op)
		}
		if m.Op == "revise" {
			return nil, fmt.Errorf("%w: an agent cannot revise the spec; it drafts the revision and its owner posts it", ErrForbidden)
		}
		if h.Mode != ModeFactsAuto {
			return nil, fmt.Errorf("%w: handoff is in %s mode, agents only draft and their owner sends", ErrForbidden, h.Mode)
		}
	}
	side := h.Side(m.By.Member, roles)
	if side == "" {
		if h.Receiver != "" && !h.toIsMember(roles) && roles[m.By.Member] == h.To {
			return nil, fmt.Errorf("%w: %s already took this handoff", ErrConflict, h.Receiver)
		}
		return nil, fmt.Errorf("%w: %s is not a side of this handoff", ErrForbidden, m.By.Member)
	}
	if m.By.Agent && side == "receiver" && h.Receiver == "" && !h.toIsMember(roles) {
		return nil, fmt.Errorf("%w: nobody of role %s took this handoff yet; a person replies or accepts first, then agents may post", ErrConflict, h.To)
	}
	if m.By.Agent && (h.StaleTurns >= staleLimit || h.AgentTurns >= h.MaxAgentTurns) {
		return nil, fmt.Errorf("%w: the agent exchange stopped, waiting on a person", ErrConflict)
	}
	if m.Op == "claim" {
		// A person of the role takes a role handoff (the "Take it" button): no text, no
		// effect on the agent counters; again by the same member is a no-op.
		if side != "receiver" || h.toIsMember(roles) {
			return nil, invalid("claim is for a member of the role a role handoff is addressed to")
		}
		if h.Receiver == m.By.Member {
			return nil, nil
		}
	}
	rev := h.Revs[len(h.Revs)-1].N
	if (m.Op == "accept" || m.Op == "decide") && m.Rev != rev {
		// An accept or a decision is on the spec the person read: a newer revision must be
		// read first.
		return nil, fmt.Errorf("%w: spec changed, re-read rev %d", ErrConflict, rev)
	}
	waiting, wasStopped := h.WaitingOn(roles), h.State == StateInputRequired

	c := clone(*h)
	if side == "receiver" && c.Receiver == "" && !m.By.Agent {
		c.Receiver = m.By.Member // only a person takes a role handoff
	}
	m.Seq, m.At, m.Rev = len(c.Msgs)+1, now, rev
	m.Evidence, m.Options = slices.Clone(m.Evidence), slices.Clone(m.Options)
	progress, evs, err := c.apply(&m, side, roles, now)
	if err != nil {
		return nil, err
	}
	c.Msgs = append(c.Msgs, m)
	c.Updated = now

	stoppedNow := false
	if m.By.Agent {
		c.AgentTurns++
		if progress {
			c.StaleTurns = 0
		} else {
			c.StaleTurns++
		}
		stoppedNow = c.StaleTurns >= staleLimit || c.AgentTurns >= c.MaxAgentTurns
	} else if m.Op != "claim" {
		c.StaleTurns = 0
	}
	if !c.State.Terminal() {
		evs = append(evs, c.settle(now, roles)...)
		if stoppedNow && c.State == StateInputRequired && !slices.ContainsFunc(evs, func(e Event) bool { return e.Kind == "needs-person" }) {
			evs = append(evs, Event{Kind: "needs-person", Handoff: c.ID, To: c.people("both", roles)})
		}
		if wasStopped {
			evs = append(evs, c.handBack(m, waiting, evs, roles)...)
		}
	}
	*h = c
	return evs, nil
}

// handBack tells the next side's person when, while the handoff waited on people, a person's
// message moved the turn to them (for example an answer to a point their agent raised after
// the agents stopped): nothing else would, and the handoff would wait on someone who does not
// know. During an ongoing exchange the turn moves silently (attention budget).
func (h *Handoff) handBack(m Message, waiting string, evs []Event, roles map[string]string) []Event {
	if m.By.Agent || h.State != StateWorking && h.State != StateInputRequired {
		return nil
	}
	w := h.WaitingOn(roles)
	if w == waiting || w == m.By.Member {
		return nil
	}
	side, pt := h.next(roles)
	to := slices.DeleteFunc(h.people(side, roles), func(p string) bool { return p == m.By.Member })
	for _, e := range evs {
		if e.Kind == "needs-person" {
			to = slices.DeleteFunc(to, func(p string) bool { return slices.Contains(e.To, p) })
		}
	}
	if len(to) == 0 {
		return nil
	}
	reason := "your side moves next"
	if pt > 0 {
		reason = fmt.Sprintf("point %d: your side moves next (your agent, or you)", pt)
		if h.State == StateInputRequired {
			reason = fmt.Sprintf("point %d: your answer is needed (the agent exchange stopped)", pt)
		}
	}
	return []Event{{Kind: "needs-person", Handoff: h.ID, To: to, Reason: reason}}
}

func (h *Handoff) point(id int) (*Point, error) {
	if id < 1 || id > len(h.Points) {
		return nil, invalid("no point %d", id)
	}
	return &h.Points[id-1], nil
}

func (h *Handoff) closeAs(s State, now time.Time, roles map[string]string) []Event {
	h.State, h.StateSince = s, now
	return []Event{{Kind: "closed", Handoff: h.ID, To: h.people("both", roles)}}
}

// apply runs one op on the (cloned) handoff and reports whether it was progress.
func (h *Handoff) apply(m *Message, side string, roles map[string]string, now time.Time) (bool, []Event, error) {
	agent := m.By.Agent
	switch m.Op {
	case "open":
		if agent && len(m.Evidence) == 0 {
			return false, nil, invalid("an agent's %s needs at least one evidence reference", m.PKind)
		}
		if agent && m.Class == "decision" && len(m.Options) < 2 {
			return false, nil, invalid("an agent's decision point needs 2-3 options for the person to pick")
		}
		p := Point{ID: len(h.Points) + 1, Kind: m.PKind, Class: m.Class, Text: m.Text, Evidence: m.Evidence,
			Options: m.Options, Status: "open", By: m.By, Rev: m.Rev}
		var evs []Event
		if m.Class == "decision" {
			// Decisions are for people. An agent's point concerns both people (its own owner
			// included); a person's point needs the other side.
			p.Status = "needs-person"
			to := "both"
			if !agent {
				to = other(side)
			}
			evs = append(evs, Event{Kind: "needs-person", Handoff: h.ID, To: h.people(to, roles)})
		}
		h.Points = append(h.Points, p)
		m.Point = p.ID
		return true, evs, nil

	case "answer":
		p, err := h.point(m.Point)
		if err != nil {
			return false, nil, err
		}
		if p.Status == "resolved" {
			return false, nil, fmt.Errorf("%w: point %d is resolved", ErrConflict, p.ID)
		}
		return h.newEvidence(p, m.Evidence), nil, nil

	case "resolve":
		p, err := h.point(m.Point)
		if err != nil {
			return false, nil, err
		}
		if p.Status == "resolved" {
			return false, nil, fmt.Errorf("%w: point %d is resolved", ErrConflict, p.ID)
		}
		if m.By.Member != p.By.Member {
			return false, nil, fmt.Errorf("%w: only the raiser resolves a point; others answer, people decide", ErrForbidden)
		}
		if agent && (p.Class != "fact" || len(m.Evidence) == 0) {
			return false, nil, fmt.Errorf("%w: an agent resolves only fact points, with evidence", ErrForbidden)
		}
		p.Status, p.Resolution = "resolved", m.Text
		return true, nil, nil

	case "revise":
		if side == "receiver" {
			if p, err := h.point(m.Point); err != nil || p.Kind != "proposal" {
				return false, nil, fmt.Errorf("%w: the receiver revises the spec only by taking up a proposal point", ErrForbidden)
			}
		}
		last := h.Revs[len(h.Revs)-1]
		r := Revision{N: last.N + 1, Spec: last.Spec, Contract: last.Contract, By: m.By, At: now}
		if m.Text != "" {
			r.Spec = m.Text
		}
		if m.Contract != "" {
			r.Contract = m.Contract
		}
		h.Revs = append(h.Revs, r)
		// The revision holds the text; the message only names it.
		m.Text, m.Contract, m.Rev = "", "", r.N
		if h.State == StateFinalCall {
			h.State, h.Accepted, h.Conditions = StateWorking, nil, nil // settle announces a new final call
		}
		return true, nil, nil

	case "note", "claim":
		return false, nil, nil

	case "decide", "call", "reopen":
		p, err := h.point(m.Point)
		if err != nil {
			return false, nil, err
		}
		resolved := p.Status == "resolved"
		if resolved != (m.Op == "reopen") {
			return false, nil, fmt.Errorf("%w: point %d is %s", ErrConflict, p.ID, p.Status)
		}
		switch m.Op {
		case "decide":
			p.Status, p.Resolution = "resolved", m.Text
		case "call":
			p.NeedsCall, p.Status = true, "needs-person"
			return false, []Event{{Kind: "needs-person", Handoff: h.ID, To: h.people(other(side), roles)}}, nil
		case "reopen":
			p.Status, p.Resolution = "open", ""
			if p.Class == "decision" || p.NeedsCall {
				p.Status = "needs-person"
			}
		}
		return false, nil, nil

	case "accept":
		// On a submitted handoff an accept says "no questions": it starts the final call.
		if h.State != StateFinalCall && h.State != StateSubmitted {
			return false, nil, fmt.Errorf("%w: accept only during the final call (handoff is %s)", ErrConflict, h.State)
		}
		if h.Accepted[m.By.Member] {
			return false, nil, fmt.Errorf("%w: %s already accepted", ErrConflict, m.By.Member)
		}
		var evs []Event
		if h.State == StateSubmitted {
			h.State, h.StateSince = StateFinalCall, now
			evs = append(evs, Event{Kind: "final-call", Handoff: h.ID, To: h.people(other(side), roles)})
		}
		if m.Text != "" { // "yes, if"
			h.Conditions = append(h.Conditions, m.Text)
		}
		if h.Accepted == nil {
			h.Accepted = map[string]bool{}
		}
		h.Accepted[m.By.Member] = true
		if !h.Accepted[h.From] || h.Receiver == "" || !h.Accepted[h.Receiver] {
			return false, evs, nil
		}
		evs = h.closeAs(StateCompleted, now, roles)
		if h.VerifyBy != "" {
			evs = append(evs, Event{Kind: "verify", Handoff: h.ID, To: []string{h.VerifyBy}, Conditions: slices.Clone(h.Conditions)})
		}
		return false, evs, nil

	case "reject":
		if side != "receiver" {
			return false, nil, fmt.Errorf("%w: the receiver rejects; the sender cancels", ErrForbidden)
		}
		return false, h.closeAs(StateRejected, now, roles), nil

	case "cancel":
		if side != "sender" {
			return false, nil, fmt.Errorf("%w: the sender cancels; the receiver rejects", ErrForbidden)
		}
		return false, h.closeAs(StateCanceled, now, roles), nil
	}
	return false, nil, invalid("unknown op %q", m.Op)
}

// settle derives the open state from the points and the agent counters. Leaving the final call
// drops the accepts; entering it notifies both people.
func (h *Handoff) settle(now time.Time, roles map[string]string) []Event {
	open, needs := 0, 0
	for _, p := range h.Points {
		switch p.Status {
		case "open":
			open++
		case "needs-person":
			needs++
		}
	}
	stopped := h.StaleTurns >= staleLimit || h.AgentTurns >= h.MaxAgentTurns
	var s State
	switch {
	case open > 0 && !stopped:
		s = StateWorking
	case open > 0 || needs > 0:
		s = StateInputRequired
	case len(h.Points) > 0 || len(h.Revs) > 1 || len(h.Accepted) > 0 || h.Direct:
		// Something was settled (a point, a revision, an accept): time to close. A note alone
		// is not a reason.
		s = StateFinalCall
	default:
		s = StateSubmitted
	}
	if s == h.State {
		return nil
	}
	if h.State == StateFinalCall {
		h.Accepted, h.Conditions = nil, nil // "yes, if" belongs to the final call it was said in
	}
	h.State, h.StateSince = s, now
	if s == StateFinalCall {
		return []Event{{Kind: "final-call", Handoff: h.ID, To: h.people("both", roles)}}
	}
	return nil
}

// newEvidence reports whether ev cites a reference not yet cited on point p (by its opening or
// any message on it): repeating the same reference is not progress.
func (h *Handoff) newEvidence(p *Point, ev []Evidence) bool {
	key := func(e Evidence) string { return strings.TrimSpace(cmp.Or(e.Ref, e.Note)) }
	seen := map[string]bool{}
	for _, e := range p.Evidence {
		seen[key(e)] = true
	}
	for _, m := range h.Msgs {
		if m.Point == p.ID {
			for _, e := range m.Evidence {
				seen[key(e)] = true
			}
		}
	}
	return slices.ContainsFunc(ev, func(e Evidence) bool { return key(e) != "" && !seen[key(e)] })
}
