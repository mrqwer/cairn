//go:build e2e

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/fsx"
)

// TestConcurrentActionsConflict (spec §5, acceptance #7): two cairn
// processes act on one conversation with the revision both were shown:
// exactly one succeeds, the other exits 3 and writes nothing, and the
// winner's change is never lost. CAIRN_CONFLICT_OPS sets the number of
// commands (default 1000, two per round).
func TestConcurrentActionsConflict(t *testing.T) {
	e := newEnv(t)
	ops := 1000
	if v, err := strconv.Atoi(os.Getenv("CAIRN_CONFLICT_OPS")); err == nil && v >= 2 {
		ops = v
	}
	st := conv.Store{Dir: filepath.Join(e.home, "state", "cairn", "agents"), Root: fsx.Root{Dir: "/"}}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ids := []string{"01JX0000000000000000000001", "01JX0000000000000000000002", "01JX0000000000000000000003"}
	for _, id := range ids {
		if err := st.Put(conv.Conversation{ID: id, Tool: "claude", State: conv.StateStopped, CreatedAt: t0, LastActivityAt: t0}); err != nil {
			t.Fatal(err)
		}
	}
	type model struct {
		name string
		tags []string
	}
	want := map[string]*model{}
	for _, id := range ids {
		want[id] = &model{}
	}
	// One command of a round: its argv and what it does to the model.
	type op struct {
		argv  []string
		apply func(m *model)
	}
	// Every command changes the conversation as both were shown it (a
	// command that changes nothing has nothing to conflict with): a new
	// name, or a mark toggled.
	mk := func(round, side int, id, r string, m model) op {
		flag := "--expect-rev=" + r
		toggle := func(mark string) op {
			word := mark
			if slices.Contains(m.tags, mark) {
				word = "-" + mark
			}
			return op{[]string{"agent", "mark", flag, id, word}, func(m *model) {
				if i := slices.Index(m.tags, mark); i >= 0 {
					m.tags = slices.Delete(m.tags, i, i+1)
				} else {
					m.tags = append(m.tags, mark)
				}
			}}
		}
		switch (round + side) % 3 {
		case 0:
			name := fmt.Sprintf("n%d-%d", round, side)
			return op{[]string{"agent", "name", flag, id, name}, func(m *model) { m.name = name }}
		case 1:
			return toggle(conv.MarkImportant)
		}
		return toggle(conv.MarkOpen)
	}
	for round := 0; round < ops/2; round++ {
		id := ids[round%len(ids)]
		c, ok, err := st.Get(id)
		if err != nil || !ok {
			t.Fatalf("get %s: %v", id, err)
		}
		r := conv.Rev(c)
		a, b := mk(round, 0, id, r, *want[id]), mk(round, 1, id, r, *want[id])
		codes := make(chan [2]int, 2)
		for i, o := range []op{a, b} {
			go func() {
				cmd := exec.Command(binPath, o.argv...)
				cmd.Env, cmd.Dir = e.environ(), e.home
				out, err := cmd.CombinedOutput()
				code := 0
				var ee *exec.ExitError
				if errors.As(err, &ee) {
					code = ee.ExitCode()
				} else if err != nil {
					code = -1
				}
				if code == 3 && !strings.Contains(string(out), "changed elsewhere") {
					code = -3
				}
				codes <- [2]int{i, code}
			}()
		}
		var got [2]int
		for range 2 {
			x := <-codes
			got[x[0]] = x[1]
		}
		switch got {
		case [2]int{0, 3}:
			a.apply(want[id])
		case [2]int{3, 0}:
			b.apply(want[id])
		default:
			t.Fatalf("round %d: exit codes %v of %q and %q, want one 0 and one 3", round, got, a.argv, b.argv)
		}
		c, _, _ = st.Get(id)
		if m := want[id]; c.Name != m.name || !slices.Equal(c.Tags, m.tags) && len(c.Tags)+len(m.tags) > 0 {
			t.Fatalf("round %d: %s is %q %q, want %q %q (a lost write)", round, id, c.Name, c.Tags, m.name, m.tags)
		}
	}
	// The history holds exactly the winners: one event per round.
	var hist struct {
		Events []json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal([]byte(e.cairn("history", "--json", "-n", strconv.Itoa(ops))), &hist); err != nil {
		t.Fatal(err)
	}
	if len(hist.Events) != ops/2 {
		t.Fatalf("history has %d events, want %d", len(hist.Events), ops/2)
	}
}
