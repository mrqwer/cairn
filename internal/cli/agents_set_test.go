package cli

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
)

func TestAgentSetProfileAndModelApplyOnResume(t *testing.T) {
	dir, tool := profileTestEnv(t)
	mustRun(t, "", "agent", "new", "pfake", "--project", "demo")
	c := onlyConv(t, dir)
	if _, err := runHost(t, "", "agent", "set", c.ID); err == nil {
		t.Fatal("set without a setting accepted")
	}
	for _, bad := range [][]string{{"--profile", "nope"}, {"--profile", "Bad Name"}, {"--model", "-x"}} {
		if out, err := runHost(t, "", append([]string{"agent", "set", c.ID}, bad...)...); err == nil {
			t.Fatalf("%v accepted:\n%s", bad, out)
		}
	}
	out := mustRun(t, "", "agent", "set", c.ID, "--profile", "careful")
	if !strings.Contains(out, "next resume") {
		t.Fatalf("out:\n%s", out)
	}
	if got := onlyConv(t, dir); got.Profile != "careful" {
		t.Fatalf("profile %q", got.Profile)
	}
	if argv, _ := launchArgs(t, tool, onlyConv(t, dir)); !strings.Contains(argv, "  --model\n  opus\n") {
		t.Fatalf("profile not applied:\n%s", argv)
	}
	mustRun(t, "", "agent", "set", c.ID, "--model", "sonnet", "--expect-rev", conv.Rev(onlyConv(t, dir)))
	got := onlyConv(t, dir)
	if got.Model != "sonnet" || got.Profile != "careful" {
		t.Fatalf("record %+v", got)
	}
	argv, _ := launchArgs(t, tool, got)
	if !strings.Contains(argv, "  --model\n  sonnet\n") || strings.Contains(argv, "opus") {
		t.Fatalf("model over the profile's not applied:\n%s", argv)
	}
	// A stale revision changes nothing (exit 3).
	if _, err := runHost(t, "", "agent", "set", c.ID, "--model", "haiku", "--expect-rev", conv.Rev(c)); err == nil {
		t.Fatal("stale --expect-rev accepted")
	}
	mustRun(t, "", "undo")
	if got := onlyConv(t, dir); got.Model != "" || got.Profile != "careful" {
		t.Fatalf("after undo %+v", got)
	}
	mustRun(t, "", "agent", "set", c.ID, "--profile", "")
	if got := onlyConv(t, dir); got.Profile != "" {
		t.Fatalf("profile not cleared: %q", got.Profile)
	}
	launchArgs(t, tool, onlyConv(t, dir)) // writes the record again
	mustRun(t, "", "undo")
	mustRun(t, "", "undo", "000003")
	if got := onlyConv(t, dir); got.Profile != "" || got.Model != "" {
		t.Fatalf("undo of the first set did not go back to no profile: %+v", got)
	}
}

// Review I1: set --profile writes nothing outside its event, so older
// overlay events stay undoable, and a record write in between does not
// keep the profile after the undo.
func TestAgentSetProfileKeepsOlderEventsUndoable(t *testing.T) {
	dir, tool := profileTestEnv(t)
	mustRun(t, "", "agent", "new", "pfake", "--project", "demo")
	c := onlyConv(t, dir)
	mustRun(t, "", "agent", "name", c.ID, "first")
	mustRun(t, "", "agent", "set", c.ID, "--profile", "careful")
	launchArgs(t, tool, onlyConv(t, dir)) // a record write while the profile is set
	mustRun(t, "", "undo")
	if got := onlyConv(t, dir); got.Profile != "" || got.Name != "first" {
		t.Fatalf("after undo of set %+v", got)
	}
	mustRun(t, "", "undo")
	if got := onlyConv(t, dir); got.Name == "first" {
		t.Fatalf("name not undone: %+v", got)
	}
}

func TestAgentSetModelNeedsAToolFlag(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	mustRun(t, "", "agent", "new", "fake", "--project", "demo")
	c := onlyConv(t, dir)
	if out, err := runHost(t, "", "agent", "set", c.ID, "--model", "opus"); err == nil || !strings.Contains(out+err.Error(), "no model") {
		t.Fatalf("err=%v out=%s", err, out)
	}
}
