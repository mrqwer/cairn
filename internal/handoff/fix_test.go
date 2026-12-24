package handoff

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func cur(h Handoff) int { return h.Revs[len(h.Revs)-1].N }

// acc is an accept of the current revision.
func acc(h Handoff, by Actor) Message { return Message{By: by, Op: "accept", Rev: cur(h)} }

// Agents post only in facts-auto; review and manual are drafts the person sends. A spec
// revision always comes from a person.
func TestAgentModesEnforced(t *testing.T) {
	for _, mode := range []Mode{ModeReview, ModeManual} {
		h := mustNew(t, person("qa1"), "be1", KindBug, Options{Mode: mode})
		apply(t, &h, openFact(person("be1")))
		for _, m := range []Message{
			openFact(agent("be1")),
			{By: agent("qa1"), Op: "answer", Point: 1, Text: "x", Evidence: ev},
			{By: agent("be1"), Op: "note", Text: "x"},
			{By: agent("be1"), Op: "resolve", Point: 1, Evidence: ev},
		} {
			applyErr(t, &h, m, ErrForbidden)
		}
	}
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	applyErr(t, &h, Message{By: agent("qa1"), Op: "revise", Text: "agent spec"}, ErrForbidden)
	apply(t, &h, Message{By: person("be1"), Op: "open", PKind: "proposal", Class: "fact", Text: "rename"})
	applyErr(t, &h, Message{By: agent("be1"), Op: "revise", Point: 1, Text: "agent spec"}, ErrForbidden)
	apply(t, &h, Message{By: person("qa1"), Op: "revise", Text: "person spec"})
	apply(t, &h, openFact(agent("be1")))
}

// An accept names the revision the person read; any other revision is a conflict.
func TestAcceptPinnedToRev(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindSpec, Options{Direct: true})
	apply(t, &h, Message{By: person("qa1"), Op: "revise", Text: "spec v2"})
	if h.State != StateFinalCall {
		t.Fatalf("state %s", h.State)
	}
	for _, rev := range []int{0, 1, 3} {
		_, err := h.Apply(Message{By: person("be1"), Op: "accept", Rev: rev}, roles, t0)
		if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "spec changed, re-read rev 2") {
			t.Fatalf("rev %d: %v", rev, err)
		}
	}
	apply(t, &h, Message{By: person("be1"), Op: "accept", Rev: 2})
	if !h.Accepted["be1"] || h.Msgs[len(h.Msgs)-1].Rev != 2 {
		t.Fatalf("accepted %v", h.Accepted)
	}
	applyErr(t, &h, acc(h, person("be1")), ErrConflict) // twice
}

// Only a person takes a role handoff; agents of the role wait until someone has.
func TestAgentDoesNotClaimRole(t *testing.T) {
	h := mustNew(t, person("qa1"), "backend", KindBug, Options{})
	applyErr(t, &h, openFact(agent("be1")), ErrConflict)
	applyErr(t, &h, Message{By: agent("be2"), Op: "note", Text: "x"}, ErrConflict)
	apply(t, &h, Message{By: person("be2"), Op: "note", Text: "mine"})
	if h.Receiver != "be2" {
		t.Fatalf("receiver %q", h.Receiver)
	}
	apply(t, &h, openFact(agent("be2")))
	applyErr(t, &h, openFact(agent("be1")), ErrConflict) // be2 took it
	// the sender's agent is a side from the start
	s := mustNew(t, person("qa1"), "backend", KindBug, Options{})
	apply(t, &s, openFact(agent("qa1")))
	if s.Receiver != "" {
		t.Fatalf("sender's agent claimed: %q", s.Receiver)
	}
}

// After the agents stop, a person's answer hands the point back to the raiser's side, and
// that side's person is told.
func TestPersonAnswerAfterStop(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &h, openFact(agent("be1")))
	apply(t, &h, Message{By: agent("qa1"), Op: "note", Text: "hm"})
	apply(t, &h, Message{By: agent("be1"), Op: "note", Text: "hm"})
	if h.State != StateInputRequired || h.WaitingOn(roles) != "qa1" {
		t.Fatalf("stopped: %s %q", h.State, h.WaitingOn(roles))
	}
	evs := apply(t, &h, Message{By: person("qa1"), Op: "answer", Point: 1, Text: "total_cents"})
	if h.State != StateWorking || h.WaitingOn(roles) != "be1" {
		t.Fatalf("after answer: %s %q", h.State, h.WaitingOn(roles))
	}
	if len(evs) != 1 || evs[0].Kind != "needs-person" || !reflect.DeepEqual(evs[0].To, []string{"be1"}) || evs[0].Reason == "" {
		t.Fatalf("events %+v", evs)
	}
	// budget spent: the point waits on a person, who is told
	b := mustNew(t, person("qa1"), "be1", KindBug, Options{MaxAgentTurns: 1})
	apply(t, &b, openFact(agent("be1")))
	evs = apply(t, &b, Message{By: person("qa1"), Op: "answer", Point: 1, Text: "x"})
	if b.State != StateInputRequired || b.WaitingOn(roles) != "be1" || len(evs) != 1 || !reflect.DeepEqual(evs[0].To, []string{"be1"}) {
		t.Fatalf("budget: %s %q %+v", b.State, b.WaitingOn(roles), evs)
	}
}

func TestAnsweredAgentPointWaitsOnRaiser(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &h, openFact(agent("be1")))
	if w := h.WaitingOn(roles); w != "qa1" {
		t.Fatalf("open point waits on the other side: %q", w)
	}
	apply(t, &h, Message{By: agent("qa1"), Op: "answer", Point: 1, Text: "x", Evidence: []Evidence{{Ref: "e2e/a.ts:1"}}})
	if w := h.WaitingOn(roles); h.State != StateWorking || w != "be1" {
		t.Fatalf("answered: %s %q", h.State, w)
	}
}

// Progress needs a reference not already cited on that point.
func TestRepeatedEvidenceIsStale(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &h, openFact(agent("be1")))
	other := []Evidence{{Ref: "e2e/a.ts:1"}}
	apply(t, &h, Message{By: agent("qa1"), Op: "answer", Point: 1, Text: "x", Evidence: other})
	if h.StaleTurns != 0 {
		t.Fatal("new evidence is progress")
	}
	apply(t, &h, Message{By: agent("be1"), Op: "answer", Point: 1, Text: "x", Evidence: ev}) // cited at open
	apply(t, &h, Message{By: agent("qa1"), Op: "answer", Point: 1, Text: "x", Evidence: []Evidence{{Ref: " e2e/a.ts:1 "}}})
	if h.StaleTurns != 2 || h.State != StateInputRequired {
		t.Fatalf("repeated evidence: stale %d %s", h.StaleTurns, h.State)
	}
}

// "Yes, if" conditions belong to the final call they were given in.
func TestConditionsClearedWithFinalCall(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{VerifyBy: "qa"})
	apply(t, &h, openFact(person("be1")))
	apply(t, &h, Message{By: person("be1"), Op: "resolve", Point: 1})
	apply(t, &h, Message{By: person("qa1"), Op: "accept", Rev: 1, Text: "only if cents"})
	apply(t, &h, openFact(person("be1")))
	if len(h.Conditions) != 0 || len(h.Accepted) != 0 {
		t.Fatalf("cancelled final call kept %v %v", h.Conditions, h.Accepted)
	}
	apply(t, &h, Message{By: person("be1"), Op: "resolve", Point: 2})
	apply(t, &h, Message{By: person("qa1"), Op: "accept", Rev: 1, Text: "if 404 retries"})
	apply(t, &h, Message{By: person("qa1"), Op: "revise", Text: "v2"})
	if len(h.Conditions) != 0 {
		t.Fatalf("revise kept %v", h.Conditions)
	}
	apply(t, &h, acc(h, person("qa1")))
	evs := apply(t, &h, acc(h, person("be1")))
	if h.State != StateCompleted || len(h.Conditions) != 0 || len(evs[1].Conditions) != 0 {
		t.Fatalf("completed with %v %+v", h.Conditions, evs)
	}
}

// A note is not a reason for a final call; an accept is.
func TestNoteNeverFinalCall(t *testing.T) {
	h := mustNew(t, person("qa1"), "backend", KindBug, Options{})
	if evs := apply(t, &h, Message{By: person("be1"), Op: "note", Text: "looking tomorrow"}); len(evs) != 0 || h.State != StateSubmitted {
		t.Fatalf("note: %s %+v", h.State, evs)
	}
	evs := apply(t, &h, acc(h, person("be1")))
	if h.State != StateFinalCall || h.WaitingOn(roles) != "qa1" || !reflect.DeepEqual(evs, []Event{{Kind: "final-call", Handoff: "h1", To: []string{"qa1"}}}) {
		t.Fatalf("accept on submitted: %s %q %+v", h.State, h.WaitingOn(roles), evs)
	}
	apply(t, &h, acc(h, person("qa1")))
	if h.State != StateCompleted {
		t.Fatalf("state %s", h.State)
	}
}

func TestMaxAgentTurnsBounds(t *testing.T) {
	for n, ok := range map[int]bool{-1: false, 0: true, 1: true, 100: true, 101: false, 1 << 30: false} {
		h, err := New(person("qa1"), "be1", "t", KindBug, "s", "", Options{MaxAgentTurns: n}, t0)
		if ok != (err == nil) {
			t.Errorf("%d: %v", n, err)
		}
		if n == 0 && h.MaxAgentTurns != DefaultMaxAgentTurns {
			t.Errorf("default %d", h.MaxAgentTurns)
		}
	}
}

// TestInvariantNobodyWaitsOnNobody runs random op sequences (fixed seed): every open handoff
// names whose move it is, and a failed Apply changes nothing.
func TestInvariantNobodyWaitsOnNobody(t *testing.T) {
	r := rand.New(rand.NewPCG(41, 1))
	members := []string{"qa1", "be1", "be2", "fe1"}
	ops := []string{"open", "open", "answer", "answer", "resolve", "resolve", "revise", "note", "decide", "accept", "accept", "reopen", "call", "reject", "cancel", "claim"}
	refs := []string{"a.go:1", "b.go:2", "c.ts:3", "d.md"}
	seen := map[State]int{}
	defer func() {
		for _, st := range []State{StateWorking, StateInputRequired, StateFinalCall, StateCompleted, StateRejected, StateCanceled} {
			if seen[st] == 0 {
				t.Errorf("the random runs never reached %s: %v", st, seen)
			}
		}
	}()
	for seq := range 3000 {
		opts := Options{Direct: r.IntN(3) == 0, MaxAgentTurns: 1 + r.IntN(8)}
		to := []string{"backend", "be1", "fe1"}[r.IntN(3)]
		h, err := New(person("qa1"), to, "t", KindBug, "s", "", opts, t0)
		if err != nil {
			t.Fatal(err)
		}
		h.ID = "h"
		for step := range 60 {
			m := Message{By: Actor{Member: members[r.IntN(len(members))], Agent: r.IntN(2) == 0}, Op: ops[r.IntN(len(ops))],
				Point: 1 + r.IntN(max(len(h.Points), 1)), Text: "t", Rev: cur(h)}
			if r.IntN(10) == 0 {
				m.Rev--
			}
			switch m.Op {
			case "open":
				m.PKind, m.Class = "question", []string{"fact", "decision"}[r.IntN(2)]
				m.Options = []string{"a", "b"}
			case "answer", "resolve":
				if r.IntN(4) > 0 {
					m.Evidence = []Evidence{{Ref: refs[r.IntN(len(refs))]}}
				}
			}
			if m.Op == "open" && m.By.Agent {
				m.Evidence = []Evidence{{Ref: refs[r.IntN(len(refs))]}}
			}
			before := clone(h)
			if _, err := h.Apply(m, roles, t0); err != nil {
				if !reflect.DeepEqual(before, h) {
					t.Fatalf("seq %d step %d: failed %+v changed the handoff", seq, step, m)
				}
				continue
			}
			seen[h.State]++
			if h.State.Terminal() {
				break
			}
			if h.WaitingOn(roles) == "" {
				t.Fatalf("seq %d step %d after %+v: %s waits on nobody: points %+v", seq, step, m, h.State, h.Points)
			}
			open := slices.ContainsFunc(h.Points, func(p Point) bool { return p.Status != "resolved" })
			if settled := h.State == StateFinalCall || h.State == StateSubmitted; settled == open {
				t.Fatalf("seq %d step %d: %s with open points %v", seq, step, h.State, open)
			}
			if h.State != StateFinalCall && (len(h.Accepted) > 0 || len(h.Conditions) > 0) {
				t.Fatalf("seq %d step %d: accepts outside the final call", seq, step)
			}
		}
	}
}

// claim: a person of the role takes a role handoff without saying anything else.
func TestClaim(t *testing.T) {
	h := mustNew(t, person("qa1"), "backend", KindBug, Options{})
	applyErr(t, &h, Message{By: agent("be1"), Op: "claim"}, ErrForbidden)
	applyErr(t, &h, Message{By: person("qa1"), Op: "claim"}, ErrInvalid)
	if evs := apply(t, &h, Message{By: person("be1"), Op: "claim"}); len(evs) != 0 {
		t.Fatalf("events %+v", evs)
	}
	if h.Receiver != "be1" || h.State != StateSubmitted || h.AgentTurns != 0 || h.StaleTurns != 0 || len(h.Msgs) != 1 {
		t.Fatalf("after claim: %+v", h)
	}
	before := clone(h)
	if evs := apply(t, &h, Message{By: person("be1"), Op: "claim"}); len(evs) != 0 || !reflect.DeepEqual(before, h) {
		t.Fatal("a repeated claim changed the handoff")
	}
	applyErr(t, &h, Message{By: person("be2"), Op: "claim"}, ErrConflict)
	apply(t, &h, openFact(agent("be1")))
	d := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	applyErr(t, &d, Message{By: person("be1"), Op: "claim"}, ErrInvalid)
}
