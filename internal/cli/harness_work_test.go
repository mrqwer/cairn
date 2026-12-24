package cli

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// cairn handoff work: a completed handoff bob received becomes a task on the project's board
// (once) and a first prompt, with the command that starts the agent.
func TestHandoffWork(t *testing.T) {
	_, repo := boardEnv(t)
	t.Chdir(repo)
	data, url := testHubServer(t)
	ctx := context.Background()
	join := func(name, role string) (string, string) {
		code, err := hub.Invite(data, name, role, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, _, p, a, err := (&client.Client{URL: url}).Join(ctx, code)
		if err != nil {
			t.Fatal(err)
		}
		return p, a
	}
	qp, _ := join("quinn", "qa")
	bp, ba := join("bob", "backend")
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := hubcli.SaveToken(dirs.State, hubcli.Token{URL: url, Member: "bob", Role: "backend", Person: bp, Agent: ba}); err != nil {
		t.Fatal(err)
	}
	q, b := &client.Client{URL: url, Token: qp}, &client.Client{URL: url, Token: bp}
	v, err := q.Create(ctx, client.NewHandoff{To: "bob", Kind: "bug", Ref: "SHOP-9", Title: "Fix rounding",
		Spec: "# Context\nCart\n# Acceptance criteria\n- total in cents\n", Contract: "openapi: 3.1.0\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runHost(t, "", "handoff", "work", v.ID); err == nil || !strings.Contains(err.Error(), "completed") {
		t.Fatalf("open handoff: %v", err)
	}
	if _, err := b.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 1, Text: "behind a flag"}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 1}); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, "", "handoff", "work", v.ID, "--tool", "codex")
	for _, s := range []string{"added api#1: SHOP-9 Fix rounding", "Implement hub handoff #1 (SHOP-9)", "openapi: 3.1.0", "- behind a flag", "- total in cents",
		"cairn agent new codex --project api --name handoff-1"} {
		if !strings.Contains(out, s) {
			t.Errorf("work lacks %q:\n%s", s, out)
		}
	}
	if out := mustRun(t, "", "handoff", "work", v.ID); !strings.Contains(out, "already on the board: api#1") {
		t.Fatalf("second run: %s", out)
	}
	if b := todoLs(t); len(b) != 1 || len(b[0].Tasks) != 1 || b[0].Tasks[0].Title != "SHOP-9 Fix rounding" {
		t.Fatalf("board: %+v", b)
	}
	if _, err := runHost(t, "", "handoff", "work", v.ID, "-p", "nope"); err == nil || !strings.Contains(err.Error(), "no project") {
		t.Fatalf("unknown project: %v", err)
	}
}
