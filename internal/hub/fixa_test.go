package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

// The hub, not the MCP tool, holds the line: in review mode an agent token posts nothing, an
// agent never revises, and an accept names the revision the person read.
func TestHubEnforcesModesAndAcceptRev(t *testing.T) {
	h := newTestHub(t)
	ann, annAgent := h.member("ann", "backend")
	fay, fayAgent := h.member("fay", "frontend")
	v, err := ann.Create(ctx, client.NewHandoff{To: "fay", Title: "t", Kind: "spec", Spec: goodSpec, Mode: handoff.ModeReview, Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fayAgent.Post(ctx, v.ID, handoff.Message{Op: "note", Text: "x"}); status(err) != 403 {
		t.Fatalf("agent note in review mode: %v", err)
	}
	if _, err := annAgent.Post(ctx, v.ID, handoff.Message{Op: "revise", Text: "agent spec", Contract: "x"}); status(err) != 403 {
		t.Fatalf("agent revise: %v", err)
	}
	if _, err := ann.Post(ctx, v.ID, handoff.Message{Op: "revise", Text: "v2"}); err != nil {
		t.Fatal(err)
	}
	for _, rev := range []int{0, 1} {
		_, err := fay.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: rev})
		if status(err) != 409 || !strings.Contains(err.Error(), "re-read rev 2") {
			t.Fatalf("accept rev %d: %v", rev, err)
		}
	}
	if _, err := fay.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 2}); err != nil {
		t.Fatal(err)
	}
}

// A "new" event is urgent when the receiver blocks the sender now: a direct handoff (a final
// call) or one due within a day.
func TestNewEventUrgent(t *testing.T) {
	h := newTestHub(t)
	ann, _ := h.member("ann", "backend")
	_, _ = h.member("fay", "frontend")
	soon, later := t0.Add(12*time.Hour), t0.Add(48*time.Hour)
	for _, c := range []struct {
		in   client.NewHandoff
		want bool
	}{
		{client.NewHandoff{Direct: true}, true},
		{client.NewHandoff{Due: &soon}, true},
		{client.NewHandoff{Due: &later}, false},
		{client.NewHandoff{}, false},
	} {
		c.in.To, c.in.Title, c.in.Kind, c.in.Spec = "fay", "t", "spec", goodSpec
		v, err := ann.Create(ctx, c.in)
		if err != nil {
			t.Fatal(err)
		}
		h.s.mu.Lock()
		e := h.s.events[len(h.s.events)-1]
		h.s.mu.Unlock()
		if e.Kind != "new" || e.Handoff != v.ID || e.Urgent != c.want {
			t.Errorf("%+v: event %+v, want urgent %v", c.in, e, c.want)
		}
	}
}
