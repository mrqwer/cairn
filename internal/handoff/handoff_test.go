package handoff

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

var roles = map[string]string{
	"qa1": "qa", "be1": "backend", "be2": "backend", "fe1": "frontend",
}

func person(m string) Actor { return Actor{Member: m} }
func agent(m string) Actor  { return Actor{Member: m, Agent: true} }

var ev = []Evidence{{Ref: "internal/api/order.go:42", Note: "handler returns 500 on empty cart"}}

func mustNew(t *testing.T, from Actor, to string, k Kind, opts Options) Handoff {
	t.Helper()
	h, err := New(from, to, "Checkout fails", k, "spec text", "", opts, t0)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.ID = "h1"
	return h
}

func apply(t *testing.T, h *Handoff, m Message) []Event {
	t.Helper()
	evs, err := h.Apply(m, roles, t0.Add(time.Minute))
	if err != nil {
		t.Fatalf("Apply %+v: %v", m, err)
	}
	return evs
}

func applyErr(t *testing.T, h *Handoff, m Message, want error) {
	t.Helper()
	before := clone(*h)
	_, err := h.Apply(m, roles, t0)
	if !errors.Is(err, want) {
		t.Fatalf("Apply %+v: err = %v, want %v", m, err, want)
	}
	if !reflect.DeepEqual(before, *h) {
		t.Fatalf("Apply %+v failed but changed the handoff", m)
	}
}

func kinds(evs []Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

func openFact(by Actor) Message {
	return Message{By: by, Op: "open", PKind: "question", Class: "fact", Text: "which field holds the total?", Evidence: ev}
}

func TestNewDefaultsAndValidation(t *testing.T) {
	h, err := New(person("qa1"), "backend", "Bug", KindBug, "spec", "", Options{Ref: "SHOP-42"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if h.State != StateSubmitted || h.Mode != ModeFactsAuto || h.MaxAgentTurns != 20 || h.From != "qa1" ||
		h.To != "backend" || len(h.Revs) != 1 || h.Revs[0].N != 1 || !h.Created.Equal(t0) || h.Ref != "SHOP-42" {
		t.Fatalf("unexpected handoff: %+v", h)
	}
	d, err := New(person("be1"), "fe1", "Spec", KindSpec, "spec", "openapi: 3.1", Options{Direct: true}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != StateFinalCall || !d.Accepted["be1"] || d.Revs[0].Contract != "openapi: 3.1" {
		t.Fatalf("direct handoff: %+v", d)
	}

	big := strings.Repeat("x", MaxSpec+1)
	cases := []struct {
		name               string
		from               Actor
		to, title, spec, c string
		k                  Kind
		opts               Options
		want               error
	}{
		{"agent sender", agent("qa1"), "backend", "t", "s", "", KindBug, Options{}, ErrForbidden},
		{"no sender", person(""), "backend", "t", "s", "", KindBug, Options{}, ErrInvalid},
		{"no recipient", person("qa1"), "", "t", "s", "", KindBug, Options{}, ErrInvalid},
		{"to self", person("qa1"), "qa1", "t", "s", "", KindBug, Options{}, ErrInvalid},
		{"empty title", person("qa1"), "backend", "", "s", "", KindBug, Options{}, ErrInvalid},
		{"long title", person("qa1"), "backend", strings.Repeat("я", 201), "s", "", KindBug, Options{}, ErrInvalid},
		{"empty spec", person("qa1"), "backend", "t", "", "", KindBug, Options{}, ErrInvalid},
		{"big spec", person("qa1"), "backend", "t", big, "", KindBug, Options{}, ErrInvalid},
		{"big contract", person("qa1"), "backend", "t", "s", big, KindBug, Options{}, ErrInvalid},
		{"bad kind", person("qa1"), "backend", "t", "s", "", Kind("epic"), Options{}, ErrInvalid},
		{"bad mode", person("qa1"), "backend", "t", "s", "", KindBug, Options{Mode: "yolo"}, ErrInvalid},
		{"bad max turns", person("qa1"), "backend", "t", "s", "", KindBug, Options{MaxAgentTurns: -1}, ErrInvalid},
		{"bad utf8", person("qa1"), "backend", "t", "\xff", "", KindBug, Options{}, ErrInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := New(c.from, c.to, c.title, c.k, c.spec, c.c, c.opts, t0); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
	if _, err := New(person("qa1"), "backend", strings.Repeat("я", 200), KindBug, "s", "", Options{}, t0); err != nil {
		t.Fatalf("200-rune title rejected: %v", err)
	}
}

func TestApplyValidation(t *testing.T) {
	long := strings.Repeat("x", 1025)
	many := make([]Evidence, 21)
	for i := range many {
		many[i] = Evidence{Ref: "a.go"}
	}
	cases := []struct {
		name string
		m    Message
	}{
		{"unknown op", Message{By: person("be1"), Op: "shout"}},
		{"no member", Message{By: Actor{}, Op: "note", Text: "x"}},
		{"unknown point kind", Message{By: person("be1"), Op: "open", PKind: "rant", Class: "fact", Text: "x"}},
		{"unknown class", Message{By: person("be1"), Op: "open", PKind: "question", Class: "vibe", Text: "x"}},
		{"open without text", Message{By: person("be1"), Op: "open", PKind: "question", Class: "fact"}},
		{"evidence note > 1 KiB", Message{By: person("be1"), Op: "note", Text: "x", Evidence: []Evidence{{Ref: "a.go", Note: long}}}},
		{"evidence ref > 1 KiB", Message{By: person("be1"), Op: "note", Text: "x", Evidence: []Evidence{{Ref: long}}}},
		{"empty evidence", Message{By: person("be1"), Op: "note", Text: "x", Evidence: []Evidence{{}}}},
		{"> 20 evidence", Message{By: person("be1"), Op: "note", Text: "x", Evidence: many}},
		{"text too big", Message{By: person("be1"), Op: "note", Text: strings.Repeat("x", MaxText+1)}},
		{"answer unknown point", Message{By: person("be1"), Op: "answer", Point: 7, Text: "x"}},
		{"empty note", Message{By: person("be1"), Op: "note"}},
		{"revise without content", Message{By: person("qa1"), Op: "revise"}},
		{"revise spec too big", Message{By: person("qa1"), Op: "revise", Text: strings.Repeat("x", MaxSpec+1)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
			applyErr(t, &h, c.m, ErrInvalid)
		})
	}
}

func TestAgentForbiddenOps(t *testing.T) {
	for _, op := range []string{"decide", "accept", "reject", "cancel", "reopen"} {
		t.Run(op, func(t *testing.T) {
			h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
			apply(t, &h, Message{By: person("be1"), Op: "open", PKind: "question", Class: "decision", Text: "x", Options: []string{"a", "b"}})
			applyErr(t, &h, Message{By: agent("be1"), Op: op, Point: 1, Text: "a"}, ErrForbidden)
			applyErr(t, &h, Message{By: agent("qa1"), Op: op, Point: 1, Text: "a"}, ErrForbidden)
		})
	}
}

func TestModes(t *testing.T) {
	for _, m := range []Mode{ModeManual, ModeReview} {
		h := mustNew(t, person("qa1"), "be1", KindBug, Options{Mode: m})
		applyErr(t, &h, openFact(agent("be1")), ErrForbidden)
		apply(t, &h, openFact(person("be1")))
	}
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{Mode: ModeFactsAuto})
	apply(t, &h, openFact(agent("be1")))
}

func TestAgentMessagesNeedEvidence(t *testing.T) {
	for _, k := range []string{"question", "objection", "proposal"} {
		h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
		m := Message{By: agent("be1"), Op: "open", PKind: k, Class: "fact", Text: "x"}
		applyErr(t, &h, m, ErrInvalid)
		m.Evidence = ev
		apply(t, &h, m)
	}
	// a person may open without evidence
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &h, Message{By: person("be1"), Op: "open", PKind: "question", Class: "fact", Text: "x"})
}

func TestResolveRules(t *testing.T) {
	t.Run("agent resolves fact with evidence", func(t *testing.T) {
		h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
		apply(t, &h, openFact(agent("be1")))
		applyErr(t, &h, Message{By: agent("be1"), Op: "resolve", Point: 1, Text: "ok"}, ErrForbidden)
		apply(t, &h, Message{By: agent("be1"), Op: "resolve", Point: 1, Text: "ok", Evidence: ev})
		if h.Points[0].Status != "resolved" || h.Points[0].Resolution != "ok" {
			t.Fatalf("point: %+v", h.Points[0])
		}
	})
	t.Run("only the raiser resolves", func(t *testing.T) {
		h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
		apply(t, &h, openFact(agent("be1")))
		applyErr(t, &h, Message{By: agent("qa1"), Op: "resolve", Point: 1, Evidence: ev}, ErrForbidden)
		applyErr(t, &h, Message{By: person("qa1"), Op: "resolve", Point: 1}, ErrForbidden)
		apply(t, &h, Message{By: person("be1"), Op: "resolve", Point: 1})
	})
	t.Run("agent cannot resolve decision", func(t *testing.T) {
		h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
		apply(t, &h, Message{By: agent("be1"), Op: "open", PKind: "proposal", Class: "decision", Text: "x", Evidence: ev, Options: []string{"a", "b"}})
		applyErr(t, &h, Message{By: agent("be1"), Op: "resolve", Point: 1, Evidence: ev}, ErrForbidden)
	})
	t.Run("resolve twice conflicts", func(t *testing.T) {
		h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
		apply(t, &h, openFact(person("be1")))
		apply(t, &h, openFact(person("be1")))
		apply(t, &h, Message{By: person("be1"), Op: "resolve", Point: 1})
		applyErr(t, &h, Message{By: person("be1"), Op: "resolve", Point: 1}, ErrConflict)
	})
}

func TestDecisionPoint(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	// agent decision points need options for a one-tap answer
	applyErr(t, &h, Message{By: agent("be1"), Op: "open", PKind: "proposal", Class: "decision", Text: "x", Evidence: ev}, ErrInvalid)
	evs := apply(t, &h, Message{By: agent("be1"), Op: "open", PKind: "proposal", Class: "decision", Text: "soft delete?", Evidence: ev, Options: []string{"soft", "hard"}})
	if h.Points[0].Status != "needs-person" || h.State != StateInputRequired {
		t.Fatalf("point %+v state %s", h.Points[0], h.State)
	}
	if !reflect.DeepEqual(evs, []Event{{Kind: "needs-person", Handoff: "h1", To: []string{"be1", "qa1"}}}) {
		t.Fatalf("events: %+v", evs)
	}
	// a person-raised decision notifies only the other side
	h2 := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	evs = apply(t, &h2, Message{By: person("qa1"), Op: "open", PKind: "question", Class: "decision", Text: "scope?"})
	if !reflect.DeepEqual(evs, []Event{{Kind: "needs-person", Handoff: "h1", To: []string{"be1"}}}) {
		t.Fatalf("events: %+v", evs)
	}
	// either side's person decides
	applyErr(t, &h, Message{By: person("qa1"), Op: "decide", Point: 1}, ErrInvalid)
	evs = apply(t, &h, Message{By: person("qa1"), Op: "decide", Point: 1, Text: "soft", Rev: 1})
	if h.Points[0].Status != "resolved" || h.Points[0].Resolution != "soft" || h.State != StateFinalCall {
		t.Fatalf("after decide: %+v %s", h.Points[0], h.State)
	}
	if !reflect.DeepEqual(kinds(evs), []string{"final-call"}) {
		t.Fatalf("events: %+v", evs)
	}
}

func TestStaleTurnsStop(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &h, openFact(agent("be1")))
	if h.StaleTurns != 0 || h.AgentTurns != 1 || h.State != StateWorking {
		t.Fatalf("after open: %+v", h)
	}
	// answer without evidence = no progress
	if evs := apply(t, &h, Message{By: agent("qa1"), Op: "answer", Point: 1, Text: "maybe total"}); len(evs) != 0 {
		t.Fatalf("events after first stale turn: %+v", evs)
	}
	if h.StaleTurns != 1 {
		t.Fatalf("stale = %d", h.StaleTurns)
	}
	evs := apply(t, &h, Message{By: agent("be1"), Op: "note", Text: "hmm"})
	if h.StaleTurns != 2 || h.State != StateInputRequired {
		t.Fatalf("after 2 stale: %d %s", h.StaleTurns, h.State)
	}
	if !reflect.DeepEqual(evs, []Event{{Kind: "needs-person", Handoff: "h1", To: []string{"be1", "qa1"}}}) {
		t.Fatalf("events: %+v", evs)
	}
	// the agent exchange is over until a person speaks
	applyErr(t, &h, Message{By: agent("qa1"), Op: "answer", Point: 1, Text: "x", Evidence: ev}, ErrConflict)
	apply(t, &h, Message{By: person("qa1"), Op: "note", Text: "go on"})
	if h.StaleTurns != 0 || h.State != StateWorking {
		t.Fatalf("after person: %d %s", h.StaleTurns, h.State)
	}
	apply(t, &h, Message{By: agent("qa1"), Op: "answer", Point: 1, Text: "field total", Evidence: []Evidence{{Ref: "e2e/a.ts:3"}}})
	if h.StaleTurns != 0 {
		t.Fatalf("progress did not reset stale: %d", h.StaleTurns)
	}
}

func TestProgressResetsStale(t *testing.T) {
	for _, m := range []Message{
		openFact(agent("be1")),
		{By: agent("qa1"), Op: "answer", Point: 1, Text: "x", Evidence: []Evidence{{Ref: "e2e/a.ts:3"}}},
	} {
		h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
		apply(t, &h, openFact(agent("be1")))
		apply(t, &h, Message{By: agent("be1"), Op: "note", Text: "thinking"})
		if h.StaleTurns != 1 {
			t.Fatal("note should be stale")
		}
		apply(t, &h, m)
		if h.StaleTurns != 0 {
			t.Fatalf("%s did not count as progress", m.Op)
		}
	}
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &h, openFact(agent("be1")))
	apply(t, &h, Message{By: agent("be1"), Op: "note", Text: "thinking"})
	apply(t, &h, Message{By: agent("be1"), Op: "resolve", Point: 1, Evidence: ev})
	if h.StaleTurns != 0 {
		t.Fatal("resolve did not count as progress")
	}
}

func TestMaxAgentTurns(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{MaxAgentTurns: 3})
	apply(t, &h, openFact(agent("be1")))
	apply(t, &h, openFact(agent("be1")))
	evs := apply(t, &h, openFact(agent("be1")))
	if h.AgentTurns != 3 || h.State != StateInputRequired || !reflect.DeepEqual(kinds(evs), []string{"needs-person"}) {
		t.Fatalf("turns %d state %s events %+v", h.AgentTurns, h.State, evs)
	}
	applyErr(t, &h, openFact(agent("qa1")), ErrConflict)
	apply(t, &h, Message{By: person("qa1"), Op: "answer", Point: 1, Text: "x"})
	applyErr(t, &h, openFact(agent("qa1")), ErrConflict) // budget is per handoff
}

func TestFinalCall(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &h, openFact(agent("be1")))
	evs := apply(t, &h, Message{By: person("be1"), Op: "resolve", Point: 1, Text: "fine"})
	if h.State != StateFinalCall || !reflect.DeepEqual(evs, []Event{{Kind: "final-call", Handoff: "h1", To: []string{"be1", "qa1"}}}) {
		t.Fatalf("state %s events %+v", h.State, evs)
	}
	// a note does not re-announce
	if evs := apply(t, &h, Message{By: person("qa1"), Op: "note", Text: "thanks"}); len(evs) != 0 {
		t.Fatalf("events: %+v", evs)
	}
	apply(t, &h, acc(h, person("qa1")))
	// a new objection cancels the final call and the accepts
	apply(t, &h, Message{By: agent("be1"), Op: "open", PKind: "objection", Class: "fact", Text: "wrong field", Evidence: ev})
	if h.State != StateWorking || len(h.Accepted) != 0 {
		t.Fatalf("state %s accepted %v", h.State, h.Accepted)
	}
	applyErr(t, &h, acc(h, person("qa1")), ErrConflict)
	apply(t, &h, Message{By: agent("be1"), Op: "resolve", Point: 2, Evidence: ev})
	// reopen a point
	apply(t, &h, Message{By: person("qa1"), Op: "reopen", Point: 2})
	if h.State != StateWorking || h.Points[1].Status != "open" {
		t.Fatalf("reopen: %s %+v", h.State, h.Points[1])
	}
	applyErr(t, &h, Message{By: person("qa1"), Op: "reopen", Point: 2}, ErrConflict)
	apply(t, &h, Message{By: person("be1"), Op: "resolve", Point: 2})
	// a revision restarts the final call
	apply(t, &h, acc(h, person("qa1")))
	evs = apply(t, &h, Message{By: person("qa1"), Op: "revise", Text: "spec v2"})
	if h.State != StateFinalCall || len(h.Accepted) != 0 || !reflect.DeepEqual(kinds(evs), []string{"final-call"}) || len(h.Revs) != 2 {
		t.Fatalf("after revise: %s %v %+v", h.State, h.Accepted, evs)
	}
	apply(t, &h, acc(h, person("qa1")))
	evs = apply(t, &h, acc(h, person("be1")))
	if h.State != StateCompleted || !reflect.DeepEqual(evs, []Event{{Kind: "closed", Handoff: "h1", To: []string{"be1", "qa1"}}}) {
		t.Fatalf("state %s events %+v", h.State, evs)
	}
	applyErr(t, &h, Message{By: person("qa1"), Op: "note", Text: "late"}, ErrConflict)
}

func TestRevise(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	// receiver may revise only through a proposal point
	applyErr(t, &h, Message{By: person("be1"), Op: "revise", Text: "mine"}, ErrForbidden)
	apply(t, &h, Message{By: person("be1"), Op: "open", PKind: "proposal", Class: "fact", Text: "rename"})
	apply(t, &h, Message{By: person("be1"), Op: "revise", Point: 1, Text: "spec v2"})
	apply(t, &h, Message{By: person("qa1"), Op: "revise", Contract: "type: object"})
	if len(h.Revs) != 3 || h.Revs[2].Spec != "spec v2" || h.Revs[2].Contract != "type: object" || h.Revs[0].Spec != "spec text" {
		t.Fatalf("revs: %+v", h.Revs)
	}
	m := h.Msgs[len(h.Msgs)-1]
	if m.Rev != 3 || m.Seq != 3 {
		t.Fatalf("msg: %+v", m)
	}
	apply(t, &h, openFact(person("be1")))
	if h.Points[1].Rev != 3 {
		t.Fatalf("point rev: %d", h.Points[1].Rev)
	}
	// A decision is made on the spec the person read, like an accept.
	apply(t, &h, Message{By: person("qa1"), Op: "open", PKind: "question", Class: "decision", Text: "scope?"})
	if _, err := h.Apply(Message{By: person("be1"), Op: "decide", Point: 3, Text: "small", Rev: 2}, roles, t0); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "spec changed, re-read rev 3") {
		t.Fatalf("decide on an old rev: %v", err)
	}
	apply(t, &h, Message{By: person("be1"), Op: "decide", Point: 3, Text: "small", Rev: 3})
}

func TestRoleReceiver(t *testing.T) {
	h := mustNew(t, person("qa1"), "backend", KindBug, Options{})
	if h.Side("be1", roles) != "receiver" || h.Side("be2", roles) != "receiver" || h.Side("qa1", roles) != "sender" || h.Side("fe1", roles) != "" {
		t.Fatal("sides before a receiver")
	}
	applyErr(t, &h, Message{By: person("fe1"), Op: "note", Text: "x"}, ErrForbidden)
	apply(t, &h, openFact(person("be2")))
	if h.Receiver != "be2" {
		t.Fatalf("receiver = %q", h.Receiver)
	}
	if h.Side("be1", roles) != "" {
		t.Fatal("be1 still a receiver")
	}
	applyErr(t, &h, Message{By: person("be1"), Op: "note", Text: "mine"}, ErrConflict)
	// a direct member recipient is the receiver from the start
	d := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	if d.Side("be1", roles) != "receiver" || d.Side("be2", roles) != "" {
		t.Fatal("member recipient sides")
	}
	applyErr(t, &d, Message{By: person("be2"), Op: "note", Text: "x"}, ErrForbidden)
}

func TestRejectCancel(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	applyErr(t, &h, Message{By: person("qa1"), Op: "reject"}, ErrForbidden)
	applyErr(t, &h, Message{By: person("be1"), Op: "cancel"}, ErrForbidden)
	evs := apply(t, &h, Message{By: person("be1"), Op: "reject", Text: "not ours"})
	if h.State != StateRejected || h.Receiver != "be1" || !reflect.DeepEqual(evs, []Event{{Kind: "closed", Handoff: "h1", To: []string{"be1", "qa1"}}}) {
		t.Fatalf("reject: %s %+v", h.State, evs)
	}
	c := mustNew(t, person("qa1"), "backend", KindBug, Options{})
	evs = apply(t, &c, Message{By: person("qa1"), Op: "cancel"})
	if c.State != StateCanceled || !reflect.DeepEqual(evs, []Event{{Kind: "closed", Handoff: "h1", To: []string{"be1", "be2", "qa1"}}}) {
		t.Fatalf("cancel: %s %+v", c.State, evs)
	}
}

// TestAcceptanceScenario runs the spec's simulated-team scenario at model level.
func TestAcceptanceScenario(t *testing.T) {
	// 1. qa sends a bug (agent-drafted, person-sent) to role backend.
	bug, err := New(person("qa1"), "backend", "Checkout returns 500", KindBug, "Steps: ...", "", Options{Ref: "SHOP-42"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	bug.ID = "bug"
	// 2. be1 takes it; backend's agent asks a fact question; qa's agent answers; backend's agent resolves.
	apply(t, &bug, Message{By: person("be1"), Op: "note", Text: "mine"})
	apply(t, &bug, openFact(agent("be1")))
	apply(t, &bug, Message{By: agent("qa1"), Op: "answer", Point: 1, Text: "total_cents", Evidence: []Evidence{{Ref: "e2e/checkout.spec.ts:18"}}})
	evs := apply(t, &bug, Message{By: agent("be1"), Op: "resolve", Point: 1, Text: "use total_cents", Evidence: ev})
	if bug.State != StateFinalCall || !reflect.DeepEqual(kinds(evs), []string{"final-call"}) {
		t.Fatalf("bug: %s %+v", bug.State, evs)
	}
	applyErr(t, &bug, Message{By: agent("be1"), Op: "accept"}, ErrForbidden)
	apply(t, &bug, acc(bug, person("qa1")))
	evs = apply(t, &bug, acc(bug, person("be1")))
	if bug.State != StateCompleted || !reflect.DeepEqual(kinds(evs), []string{"closed"}) {
		t.Fatalf("bug: %s %+v", bug.State, evs)
	}

	// 3. backend sends a direct spec to frontend with a contract and verify_by qa; frontend accepts at once.
	spec, err := New(person("be1"), "frontend", "Show total_cents", KindSpec, "Use total_cents", "openapi: 3.1", Options{Parent: "bug", VerifyBy: "qa", Direct: true}, t0)
	if err != nil {
		t.Fatal(err)
	}
	spec.ID = "spec"
	evs = apply(t, &spec, acc(spec, person("fe1")))
	if spec.State != StateCompleted || spec.Receiver != "fe1" {
		t.Fatalf("spec: %s %q", spec.State, spec.Receiver)
	}
	want := []Event{{Kind: "closed", Handoff: "spec", To: []string{"be1", "fe1"}}, {Kind: "verify", Handoff: "spec", To: []string{"qa"}}}
	if !reflect.DeepEqual(evs, want) {
		t.Fatalf("events %+v, want %+v", evs, want)
	}

	// 4. a second spec: frontend's agent raises a decision; frontend's person picks; final call; accepted.
	spec2, err := New(person("be1"), "fe1", "Refund button", KindSpec, "Add refunds", "", Options{Parent: "bug"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	spec2.ID = "spec2"
	evs = apply(t, &spec2, Message{By: agent("fe1"), Op: "open", PKind: "question", Class: "decision", Text: "Partial refunds?", Evidence: []Evidence{{Ref: "src/Refund.tsx"}}, Options: []string{"full only", "partial"}})
	if spec2.Points[0].Status != "needs-person" || !reflect.DeepEqual(kinds(evs), []string{"needs-person"}) {
		t.Fatalf("spec2: %+v %+v", spec2.Points, evs)
	}
	applyErr(t, &spec2, Message{By: agent("fe1"), Op: "decide", Point: 1, Text: "full only"}, ErrForbidden)
	evs = apply(t, &spec2, Message{By: person("fe1"), Op: "decide", Point: 1, Text: "full only", Rev: 1})
	if spec2.State != StateFinalCall || !reflect.DeepEqual(kinds(evs), []string{"final-call"}) {
		t.Fatalf("spec2: %s %+v", spec2.State, evs)
	}
	apply(t, &spec2, acc(spec2, person("fe1")))
	apply(t, &spec2, acc(spec2, person("be1")))
	if spec2.State != StateCompleted {
		t.Fatalf("spec2: %s", spec2.State)
	}

	// 5. the hub creates the verify child (direct); qa's agent reports, qa closes it.
	v, err := New(person(spec.From), spec.VerifyBy, "Verify: "+spec.Title, KindVerify, "Check total_cents", spec.Revs[len(spec.Revs)-1].Contract, Options{Parent: spec.ID, Direct: true}, t0)
	if err != nil {
		t.Fatal(err)
	}
	v.ID = "verify"
	applyErr(t, &v, Message{By: agent("qa1"), Op: "note", Text: "x"}, ErrConflict) // a person takes it first
	apply(t, &v, Message{By: person("qa1"), Op: "note", Text: "checking"})
	if v.Receiver != "qa1" || v.State != StateFinalCall {
		t.Fatalf("verify taken: %q %s", v.Receiver, v.State)
	}
	apply(t, &v, Message{By: agent("qa1"), Op: "note", Text: "checkout e2e green", Evidence: []Evidence{{Ref: "e2e/checkout.spec.ts"}}})
	applyErr(t, &v, Message{By: agent("qa1"), Op: "accept"}, ErrForbidden)
	evs = apply(t, &v, acc(v, person("qa1")))
	if v.State != StateCompleted || !reflect.DeepEqual(kinds(evs), []string{"closed"}) {
		t.Fatalf("verify: %s %+v", v.State, evs)
	}
}

func TestDueAndStateSince(t *testing.T) {
	due := t0.Add(48 * time.Hour)
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{Due: &due})
	if h.Due == nil || !h.Due.Equal(due) || h.Due == &due || !h.StateSince.Equal(t0) {
		t.Fatalf("due %v since %v", h.Due, h.StateSince)
	}
	at := t0.Add(time.Hour)
	if _, err := h.Apply(openFact(agent("be1")), roles, at); err != nil {
		t.Fatal(err)
	}
	if !h.StateSince.Equal(at) || !h.Updated.Equal(at) {
		t.Fatalf("since %v updated %v", h.StateSince, h.Updated)
	}
	// no state change keeps StateSince
	if _, err := h.Apply(Message{By: agent("qa1"), Op: "answer", Point: 1, Text: "x", Evidence: ev}, roles, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !h.StateSince.Equal(at) {
		t.Fatalf("since moved without a state change: %v", h.StateSince)
	}
}

func TestYesIf(t *testing.T) {
	h := mustNew(t, person("be1"), "frontend", KindSpec, Options{Direct: true, VerifyBy: "qa"})
	evs := apply(t, &h, Message{By: person("fe1"), Op: "accept", Rev: 1, Text: "if the 404 shows a retry"})
	if h.State != StateCompleted || !reflect.DeepEqual(h.Conditions, []string{"if the 404 shows a retry"}) {
		t.Fatalf("state %s conditions %v", h.State, h.Conditions)
	}
	want := Event{Kind: "verify", Handoff: "h1", To: []string{"qa"}, Conditions: []string{"if the 404 shows a retry"}}
	if len(evs) != 2 || !reflect.DeepEqual(evs[1], want) {
		t.Fatalf("events %+v", evs)
	}
}

func TestCallAndAgenda(t *testing.T) {
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &h, openFact(agent("be1")))
	apply(t, &h, Message{By: person("be1"), Op: "open", PKind: "proposal", Class: "decision", Text: "drop v1?", Options: []string{"yes", "no"}})
	applyErr(t, &h, Message{By: agent("qa1"), Op: "call", Point: 1}, ErrForbidden)
	evs := apply(t, &h, Message{By: person("qa1"), Op: "call", Point: 1})
	if !reflect.DeepEqual(evs, []Event{{Kind: "needs-person", Handoff: "h1", To: []string{"be1"}}}) {
		t.Fatalf("events %+v", evs)
	}
	apply(t, &h, Message{By: person("be1"), Op: "call", Point: 2})
	if p := h.Points[0]; !p.NeedsCall || p.Status != "needs-person" || h.State != StateInputRequired {
		t.Fatalf("point %+v state %s", p, h.State)
	}
	if a := h.Agenda(); len(a) != 2 || a[0].ID != 1 || a[1].Options[0] != "yes" {
		t.Fatalf("agenda %+v", a)
	}
	apply(t, &h, Message{By: person("qa1"), Op: "decide", Point: 1, Text: "agreed on the call", Rev: 1})
	if a := h.Agenda(); len(a) != 1 || a[0].ID != 2 {
		t.Fatalf("agenda after decide %+v", a)
	}
	applyErr(t, &h, Message{By: person("qa1"), Op: "call", Point: 1}, ErrConflict)
	apply(t, &h, Message{By: person("qa1"), Op: "reopen", Point: 1})
	if h.Points[0].Status != "needs-person" {
		t.Fatalf("reopened call point: %+v", h.Points[0])
	}
}

func TestWaitingOn(t *testing.T) {
	if w := mustNew(t, person("qa1"), "backend", KindBug, Options{}).WaitingOn(roles); w != "backend" {
		t.Fatalf("unclaimed: %q", w)
	}
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &h, openFact(agent("be1")))
	if w := h.WaitingOn(roles); w != "qa1" {
		t.Fatalf("agents working, be1's question is for qa1's side: %q", w)
	}
	apply(t, &h, Message{By: agent("qa1"), Op: "note", Text: "hm"})
	apply(t, &h, Message{By: agent("be1"), Op: "note", Text: "hm"})
	if w := h.WaitingOn(roles); h.State != StateInputRequired || w != "qa1" {
		t.Fatalf("stopped, be1's question waits on qa1: %q", w)
	}
	apply(t, &h, Message{By: person("be1"), Op: "resolve", Point: 1})
	if w := h.WaitingOn(roles); h.State != StateFinalCall || w != "be1" {
		t.Fatalf("final call: %q", w)
	}
	apply(t, &h, acc(h, person("be1")))
	if w := h.WaitingOn(roles); w != "qa1" {
		t.Fatalf("final call after receiver accept: %q", w)
	}
	apply(t, &h, acc(h, person("qa1")))
	if w := h.WaitingOn(roles); w != "" {
		t.Fatalf("closed: %q", w)
	}
	// an agent's decision waits on its own person; a person's on the other side
	d := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &d, Message{By: agent("be1"), Op: "open", PKind: "question", Class: "decision", Text: "x", Evidence: ev, Options: []string{"a", "b"}})
	if w := d.WaitingOn(roles); w != "be1" {
		t.Fatalf("agent decision: %q", w)
	}
	p := mustNew(t, person("qa1"), "be1", KindBug, Options{})
	apply(t, &p, Message{By: person("be1"), Op: "open", PKind: "question", Class: "decision", Text: "x"})
	if w := p.WaitingOn(roles); w != "qa1" {
		t.Fatalf("person decision: %q", w)
	}
}

func TestWarnings(t *testing.T) {
	full := "# Context\nx\n## What is needed\nx\n## Contract (API/fields/errors)\nx\n## acceptance criteria\nx\n### Out of scope\nx\n"
	mk := func(k Kind, spec string) Handoff {
		h, err := New(person("qa1"), "backend", "t", k, spec, "", Options{}, t0)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if w := Warnings(mk(KindSpec, full)); len(w) != 0 {
		t.Fatalf("full template: %v", w)
	}
	w := Warnings(mk(KindBug, "# Context\nx\nContract is below\n"))
	if len(w) != 4 || !strings.Contains(w[0], "What is needed") || !strings.Contains(w[1], "Contract") {
		t.Fatalf("missing sections: %v", w)
	}
	if w := Warnings(mk(KindVerify, "looks fine")); len(w) != 0 {
		t.Fatalf("verify has no template: %v", w)
	}
	w = Warnings(mk(KindSpec, full+strings.Repeat("x", SoftSpec)))
	if len(w) != 1 || !strings.Contains(w[0], "split it?") {
		t.Fatalf("big spec: %v", w)
	}
	// the current revision counts
	h := mk(KindSpec, "no headings")
	apply(t, &h, Message{By: person("qa1"), Op: "revise", Text: full})
	if w := Warnings(h); len(w) != 0 {
		t.Fatalf("after revise: %v", w)
	}
}

func TestJSONRoundTrip(t *testing.T) {
	due := t0.Add(time.Hour)
	h := mustNew(t, person("qa1"), "be1", KindBug, Options{Ref: "SHOP-42", VerifyBy: "qa", Due: &due})
	apply(t, &h, Message{By: agent("be1"), Op: "open", PKind: "question", Class: "fact", Text: "x", Evidence: ev})
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"verify_by"`, `"p_kind"`, `"state_since"`, `"max_agent_turns"`, `"agent_turns"`, `"due"`, `"msgs"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("json lacks %s: %s", k, b)
		}
	}
	var back Handoff
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, h) {
		t.Fatalf("round trip differs:\n%+v\n%+v", back, h)
	}
}
