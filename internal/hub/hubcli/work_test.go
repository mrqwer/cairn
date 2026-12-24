package hubcli

import (
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

const workSpec = "# Context\nCart\n## What is needed\nRound half-up\n## Acceptance criteria\n- [ ] total in cents\n- [ ] badge shows it\n### Notes\nsub-heading stays\n## Out of scope\ncoupons\n"

func TestAcceptanceSection(t *testing.T) {
	for _, c := range []struct{ spec, want string }{
		{workSpec, "- [ ] total in cents\n- [ ] badge shows it\n### Notes\nsub-heading stays"},
		{"# Acceptance Criteria (QA)\nall green\n", "all green"},
		{"# Context\nnone\n", ""},
	} {
		if got := acceptance(c.spec); got != c.want {
			t.Errorf("acceptance(%q) = %q, want %q", c.spec, got, c.want)
		}
	}
}

func TestWorkPrompt(t *testing.T) {
	v := client.View{Handoff: handoff.Handoff{ID: "7", Title: "Rounded total", Kind: handoff.KindSpec, Ref: "SHOP-42", From: "bob", To: "frontend",
		Receiver: "fay", VerifyBy: "qa", State: handoff.StateCompleted, Conditions: []string{"behind a flag"},
		Revs: []handoff.Revision{{N: 1, Spec: "old spec"}, {N: 2, Spec: workSpec, Contract: "openapi: 3.1.0"}},
		Points: []handoff.Point{{ID: 1, Class: "decision", Status: "resolved", Text: "Round or floor?", Resolution: "round half-up"},
			{ID: 2, Class: "fact", Status: "resolved", Text: "field name", Resolution: "total_cents"}}}}
	p := WorkPrompt(v)
	for _, s := range []string{"Implement hub handoff #7 (SHOP-42)", "revision 2", "Round half-up", "openapi: 3.1.0", "point 1: Round or floor? → round half-up",
		"- behind a flag", "- [ ] total in cents", "qa verifies", "PASS or FAIL", "/draft-spec"} {
		if !strings.Contains(p, s) {
			t.Errorf("prompt lacks %q:\n%s", s, p)
		}
	}
	if strings.Contains(p, "old spec") || strings.Contains(p, "total_cents") {
		t.Errorf("prompt has an old revision or a fact point:\n%s", p)
	}
	if got := WorkTitle(v); got != "SHOP-42 Rounded total" {
		t.Errorf("title %q", got)
	}
	v.Ref, v.Title = "", "a\nb"+strings.Repeat("x", 300)
	if got := WorkTitle(v); !strings.HasPrefix(got, "#7 a b") || len([]rune(got)) != 200 {
		t.Errorf("title %q", got)
	}
	v.Revs = v.Revs[:1]
	if p := WorkPrompt(v); !strings.Contains(p, "no Acceptance criteria section") {
		t.Errorf("no criteria:\n%s", p)
	}
}

func TestWorkCommand(t *testing.T) {
	tm := newTeam(t)
	qa := tm.join("quinn", "qa")
	be := tm.join("bob", "backend")
	qa.must("handoff", "send", "--to", "bob", "--ref", "SHOP-9", "--title", "Fix rounding", "--spec", write(t, "s.md", workSpec), "--contract", write(t, "c.yaml", "openapi: 3.1.0\n"))
	if _, err := be.run("", "handoff", "work", "1"); err == nil || !strings.Contains(err.Error(), "is submitted") {
		t.Fatalf("open handoff: %v", err)
	}
	be.must("handoff", "accept", "1", "--if", "behind a flag")
	qa.must("handoff", "accept", "1")
	if _, err := qa.run("", "handoff", "work", "1"); err == nil || !strings.Contains(err.Error(), "not you") {
		t.Fatalf("sender: %v", err)
	}
	if _, err := be.run("", "handoff", "work", "1", "--tool", "vim"); err == nil || !strings.Contains(err.Error(), "claude, codex") {
		t.Fatalf("tool: %v", err)
	}
	out := be.must("handoff", "work", "#1")
	for _, s := range []string{"Implement hub handoff #1 (SHOP-9)", "openapi: 3.1.0", "- behind a flag", "- [ ] badge shows it", "Paste the prompt", `"SHOP-9 Fix rounding"`} {
		if !strings.Contains(out, s) {
			t.Errorf("work lacks %q:\n%s", s, out)
		}
	}
	// A program's StartWork gets the work instead.
	var got Work
	be.env.StartWork = func(_ *cobra.Command, w Work) error { got = w; return nil }
	be.must("handoff", "work", "1", "-p", "api", "--tool", "codex")
	if got.ID != "1" || got.Title != "SHOP-9 Fix rounding" || got.Project != "api" || got.Tool != "codex" || !strings.Contains(got.Prompt, "behind a flag") {
		t.Fatalf("StartWork got %+v", got)
	}
}

// The verifier starts work on a verify handoff while it is open: that work is the
// verification, and the verifier's accept closes it afterwards.
func TestWorkOnOpenVerify(t *testing.T) {
	tm := newTeam(t)
	qa := tm.join("quinn", "qa")
	be := tm.join("bob", "backend")
	qa.must("handoff", "send", "--to", "bob", "--title", "Fix rounding", "--spec", write(t, "s.md", workSpec), "--verify-by", "qa", "--direct")
	be.must("handoff", "accept", "1")
	c, _, err := qa.env.Client(false)
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.Get(context.Background(), "2")
	if err != nil || v.Kind != handoff.KindVerify || v.State.Terminal() {
		t.Fatalf("verify child: %+v %v", v.Handoff, err)
	}
	if _, err := be.run("", "handoff", "work", "2"); err == nil || !strings.Contains(err.Error(), "not you") {
		t.Fatalf("sender: %v", err)
	}
	if _, err := qa.run("", "handoff", "work", "2"); err == nil || !strings.Contains(err.Error(), "take it first (handoff take 2)") {
		t.Fatalf("role verify not taken: %v", err)
	}
	qa.must("handoff", "take", "2")
	out := qa.must("handoff", "work", "2")
	for _, s := range []string{"Verify hub handoff #2", "PASS or FAIL", "Do not change the code"} {
		if !strings.Contains(out, s) {
			t.Errorf("verify work lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "accepted by both sides") || strings.Contains(out, "Build exactly") {
		t.Errorf("verify prompt reads as a build:\n%s", out)
	}
}
