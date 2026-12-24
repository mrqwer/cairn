package hubcli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/drafts"
)

// The owner lists, sends and drops what the agents drafted; nothing reaches the hub before.
func TestDraftCommands(t *testing.T) {
	tm := newTeam(t)
	qa := tm.join("quinn", "qa")
	be := tm.join("bob", "backend")
	if out := qa.must("handoff", "drafts"); out != "no drafts\n" {
		t.Fatalf("empty: %q", out)
	}
	s := drafts.ForState(qa.state)
	d1, err := s.Save(drafts.Draft{Author: "quinn", New: &client.NewHandoff{To: "backend", Title: "Cart total\x1b[31m off", Kind: handoff.KindBug, Spec: spec, Ref: "SHOP-42"},
		Note: "check the repro"})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := s.Save(drafts.Draft{Author: "quinn", New: &client.NewHandoff{To: "backend", Title: "Second", Spec: spec}})
	if err != nil {
		t.Fatal(err)
	}
	out := qa.must("handoff", "drafts")
	for _, want := range []string{d1.ID + "  new bug to backend: Cart total?[31m off", "note: check the repro", d2.ID + "  new  to backend: Second", "send-draft ID"} {
		if !strings.Contains(out, want) {
			t.Fatalf("drafts lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("escape reached the terminal: %q", out)
	}
	if hs := be.must("handoff", "ls", "--inbox"); !strings.Contains(hs, "no handoffs") {
		t.Fatalf("a draft reached the hub:\n%s", hs)
	}

	out = qa.must("handoff", "send-draft", d1.ID)
	if !strings.Contains(out, "sent "+d1.ID+": #1 ") {
		t.Fatalf("send-draft: %q", out)
	}
	if hs := be.must("handoff", "ls", "--inbox"); !strings.Contains(hs, "#1  submitted  bug  quinn → backend") {
		t.Fatalf("sent draft not in the inbox:\n%s", hs)
	}
	if _, err := qa.run("", "handoff", "send-draft", d1.ID); err == nil || !strings.Contains(err.Error(), "already being sent (or was just sent)") {
		t.Fatalf("second send: %v", err)
	}
	if out := qa.must("handoff", "drop-draft", d2.ID); out != "dropped "+d2.ID+"\n" {
		t.Fatalf("drop: %q", out)
	}
	if _, err := qa.run("", "handoff", "drop-draft", "../token"); err == nil || !strings.Contains(err.Error(), "no draft") {
		t.Fatalf("path-like id: %v", err)
	}
	if ds, _ := s.List(); len(ds) != 0 {
		t.Fatalf("drafts left: %+v", ds)
	}

	// A draft the hub refuses stays (here: sent with no hub token).
	d3, err := s.Save(drafts.Draft{Author: "quinn", New: &client.NewHandoff{To: "nobody", Title: "x", Spec: spec}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := qa.run("", "handoff", "send-draft", d3.ID); err == nil || !strings.Contains(err.Error(), "the draft is kept") {
		t.Fatalf("refused send: %v", err)
	}
	if _, err := s.Get(d3.ID); err != nil {
		t.Fatalf("refused draft lost: %v", err)
	}
}

// hub.mode (Env.DefaultMode) is the mode of a handoff sent without --mode.
func TestSendDefaultMode(t *testing.T) {
	tm := newTeam(t)
	qa := tm.join("quinn", "qa")
	tm.join("bob", "backend")
	qa.env.DefaultMode = func() string { return "review" }
	f := write(t, "spec.md", spec)
	qa.must("handoff", "send", "--to", "backend", "--title", "a", "--spec", f)
	qa.must("handoff", "send", "--to", "backend", "--title", "b", "--spec", f, "--mode", "manual")
	c, _, err := qa.env.Client(false)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]handoff.Mode{"1": handoff.ModeReview, "2": handoff.ModeManual} {
		v, err := c.Get(context.Background(), id)
		if err != nil || v.Mode != want {
			t.Fatalf("#%s mode %q (%v), want %q", id, v.Mode, err, want)
		}
	}
}

// drafts show prints every field the hub would receive, also those the list leaves out.
func TestShowDraft(t *testing.T) {
	tm := newTeam(t)
	qa := tm.join("quinn", "qa")
	s := drafts.ForState(qa.state)
	due := time.Date(2027, 1, 5, 0, 0, 0, 0, time.Local)
	d, err := s.Save(drafts.Draft{Author: "quinn", Note: "check it", New: &client.NewHandoff{To: "backend", Title: "T", Kind: handoff.KindBug,
		Spec: "the spec", Contract: "GET /cart", Ref: "SHOP-1", Parent: "4", VerifyBy: "qa", Direct: true, Mode: handoff.ModeFactsAuto,
		MaxAgentTurns: 99, Due: &due}})
	if err != nil {
		t.Fatal(err)
	}
	out := qa.must("handoff", "drafts", "show", d.ID)
	for _, want := range []string{"by quinn's agent", "to:              backend", "kind:            bug", "mode:            facts-auto",
		"direct:          true", "verify_by:       qa", "parent:          4", "ref:             SHOP-1", "due:             2027-01-05",
		"max_agent_turns: 99", "--- spec ---\nthe spec", "--- contract ---\nGET /cart", "agent note:      check it"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}
	r, err := s.Save(drafts.Draft{Author: "quinn", HandoffID: "7", Msg: &handoff.Message{Op: "revise", Text: "new spec\x1b[2J", Contract: "new contract",
		Evidence: []handoff.Evidence{{Ref: "a.go:1", Note: "n"}}}})
	if err != nil {
		t.Fatal(err)
	}
	out = qa.must("handoff", "drafts", "show", r.ID)
	for _, want := range []string{"message to handoff #7", "op:              revise", "evidence:        a.go:1 n",
		"--- new spec (empty: unchanged) ---\nnew spec?[2J", "--- new contract (empty: unchanged) ---\nnew contract"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}
	if _, err := qa.run("", "handoff", "drafts", "show", "d-nope"); err == nil || !strings.Contains(err.Error(), "no draft d-nope") {
		t.Fatalf("unknown: %v", err)
	}
}
