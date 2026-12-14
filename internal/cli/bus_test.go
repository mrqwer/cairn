package cli

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/events"
)

// busKinds flushes what the commands so far noted and returns the kinds
// on the bus after seq after.
func busKinds(t *testing.T, dir string, after uint64) ([]string, uint64) {
	t.Helper()
	rt := filepath.Join(dir, "run", "cairn")
	FlushChanges()
	cs, _, err := events.Since(rt, after)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	last := after
	for _, c := range cs {
		kinds = append(kinds, c.Kind)
		last = c.Seq
	}
	return kinds, last
}

func TestMutatingCommandsBumpBus(t *testing.T) {
	dir, _ := wsTestEnv(t)
	FlushChanges() // what earlier tests left noted
	_, seq := busKinds(t, dir, 0)
	addProject(t, "demo", dir)
	kinds, seq := busKinds(t, dir, seq)
	if !slices.Contains(kinds, events.ChangeProject) || !slices.Contains(kinds, events.ChangeHistory) {
		t.Fatalf("project add bumped %v", kinds)
	}
	mustRun(t, "", "sync", "demo")
	if kinds, _ = busKinds(t, dir, seq); !slices.Contains(kinds, events.ChangeWindow) {
		t.Fatalf("sync bumped %v", kinds)
	}
	_, seq = busKinds(t, dir, 0)
	mustRun(t, "", "status")
	if kinds, _ = busKinds(t, dir, seq); len(kinds) != 0 {
		t.Fatalf("a read-only command bumped %v", kinds)
	}
}

func TestEventHookBumpsConv(t *testing.T) {
	dir := hostTestEnv(t)
	if err := testStore(dir).Put(conv.Conversation{ID: "01EV", Tool: "fake", State: conv.StateWorking}); err != nil {
		t.Fatal(err)
	}
	_, seq := busKinds(t, dir, 0)
	if _, _, err := runEvent("", "system", "event", "--conversation", "01EV", "--kind", "waiting"); err != nil {
		t.Fatal(err)
	}
	FlushChanges()
	cs, _, _ := events.Since(filepath.Join(dir, "run", "cairn"), seq)
	if len(cs) != 1 || cs[0].Kind != events.ChangeConv || !slices.Equal(cs[0].IDs, []string{"01EV"}) {
		t.Fatalf("event bumped %+v", cs)
	}
}

func TestSystemPoke(t *testing.T) {
	dir := hostTestEnv(t)
	FlushChanges()
	if out, _, err := runSplit(t, "system", "poke", "tmux"); err != nil || out != "" {
		t.Fatalf("poke: %v %q", err, out)
	}
	cs, _, _ := events.Since(filepath.Join(dir, "run", "cairn"), 0)
	if len(cs) != 1 || cs[0].Kind != events.ChangeTmux {
		t.Fatalf("poke bumped %+v", cs)
	}
	if _, _, err := runSplit(t, "system", "poke", "nonsense"); err == nil {
		t.Fatal("an unknown kind was accepted")
	}
}
