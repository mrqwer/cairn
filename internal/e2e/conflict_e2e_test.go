//go:build e2e

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	stdmaps "maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/testtool"
	"github.com/mrqwer/cairn/v4/internal/fsx"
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

// TestUncheckedWritersLoseNothing (acceptance #7, review I1): commands
// that pass no revision and write a conversation's overlay (agent tag,
// agent open of an archived conversation, which un-archives it) race a
// checked mark on the same conversation. The unchecked command always
// succeeds; the mark succeeds or exits 3; no write is ever lost.
// CAIRN_MIXED_ROUNDS sets the number of rounds (default 200).
func TestUncheckedWritersLoseNothing(t *testing.T) {
	e := newEnv(t)
	before, had := defaultSessions()
	rounds := 200
	if v, err := strconv.Atoi(os.Getenv("CAIRN_MIXED_ROUNDS")); err == nil && v > 0 {
		rounds = v
	}
	fakes := t.TempDir()
	tool := testtool.Write(t, fakes, testtool.Spec{Name: "racy"})
	adapterFile := filepath.Join(e.home, "config/cairn/tools/racy.toml")
	if err := os.MkdirAll(filepath.Dir(adapterFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adapterFile, []byte(`name = "racy"
binary = "racy"

[capabilities]
preassign_id = true
resume_by_id = true
hooks = "none"

[commands]
start = ["`+tool+`", "start", "{id}"]
resume = ["`+tool+`", "resume", "{native_id}"]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	e.cairn("project", "add", "demo", "--root", e.root)
	e.cairn("up")
	e.cairn("agents", "new", "racy", "--project", "demo", "--name", "one")
	st := conv.Store{Dir: filepath.Join(e.home, "state", "cairn", "agents"), Root: fsx.Root{Dir: "/"}}
	cs, err := st.List(conv.Filter{Archived: true})
	if err != nil || len(cs) != 1 {
		t.Fatalf("conversations: %v %v", cs, err)
	}
	id := cs[0].ID

	run := func(argv ...string) (int, string) {
		cmd := exec.Command(binPath, argv...)
		cmd.Env, cmd.Dir = append(e.environ(), "CAIRN_NO_SWITCH=1"), e.home
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		switch {
		case errors.As(err, &ee):
			return ee.ExitCode(), string(out)
		case err != nil:
			return -1, err.Error()
		}
		return 0, string(out)
	}
	tags := map[string]bool{}
	archived := false
	for round := range rounds {
		resume := round%10 == 0
		if resume {
			// Archive first (no race); the tool of the last open may
			// still be starting in its pane.
			waitFor(t, "the archive before round "+strconv.Itoa(round), func() bool { code, _ := run("agent", "archive", id); return code == 0 })
			archived = true
		}
		c, _, err := st.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		word := conv.MarkImportant
		if tags[conv.MarkImportant] {
			word = "-" + conv.MarkImportant
		}
		other := []string{"agent", "tag", id, fmt.Sprintf("+t%d", round)}
		if resume {
			other = []string{"agent", "open", id}
		}
		checked := []string{"agent", "mark", "--expect-rev=" + conv.Rev(c), id, word}
		type res struct {
			code int
			out  string
		}
		var oc, cc res
		done := make(chan struct{}, 2)
		go func() { oc.code, oc.out = run(other...); done <- struct{}{} }()
		go func() { cc.code, cc.out = run(checked...); done <- struct{}{} }()
		<-done
		<-done
		if oc.code != 0 {
			t.Fatalf("round %d: %q exited %d:\n%s", round, other, oc.code, oc.out)
		}
		if resume {
			archived = false
		} else {
			tags[fmt.Sprintf("t%d", round)] = true
		}
		switch cc.code {
		case 0:
			if tags[conv.MarkImportant] {
				delete(tags, conv.MarkImportant)
			} else {
				tags[conv.MarkImportant] = true
			}
		case 3:
		default:
			t.Fatalf("round %d: %q exited %d:\n%s", round, checked, cc.code, cc.out)
		}
		c, _, err = st.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, tg := range c.Tags {
			got[tg] = true
		}
		if !stdmaps.Equal(got, tags) || (c.ArchivedAt != nil) != archived {
			t.Fatalf("round %d (mark exit %d): tags %v archived %v, want %v %v (a lost write)", round, cc.code, c.Tags, c.ArchivedAt != nil, tags, archived)
		}
	}
	assertDefaultUntouched(t, before, had)
}
