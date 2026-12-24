package hub

import (
	"strings"
	"testing"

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
