package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/testtool"
)

const forkParentNative = "0b9d6f1e-6c1a-4f3e-9d2b-7a5c3e1f2d40"

// writeForkAdapter adds a fake tool "forky" with a native fork.
func writeForkAdapter(t *testing.T, dir string) string {
	t.Helper()
	tool := testtool.Write(t, t.TempDir(), testtool.Spec{Name: "forky"})
	toml := `name = "forky"
binary = "forky"

[capabilities]
preassign_id = true
resume_by_id = true
fork = true
hooks = "none"

[commands]
start = ["` + tool + `", "start", "{id}"]
resume = ["` + tool + `", "resume", "{native_id}"]
fork = ["` + tool + `", "fork", "{id}", "{new_id}"]
`
	p := filepath.Join(dir, "config/cairn/tools/forky.toml")
	if err := os.WriteFile(p, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return tool
}

func forkParent(t *testing.T, dir, tool, native string) conv.Conversation {
	t.Helper()
	now := time.Now().UTC()
	c := conv.Conversation{ID: "01PARENT0000000000000000AA", Tool: tool, NativeID: native, Name: "plan a", Project: "demo",
		Cwd: dir, State: conv.StateIdle, LaunchArgv: []string{tool, "start"}, CreatedAt: now, LastActivityAt: now, Tags: []string{"x"}}
	if err := testStore(dir).Put(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestForkRefusesWithoutCapability(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	forkParent(t, dir, "fake", forkParentNative)
	out, err := runHost(t, "", "agents", "fork", "plan a")
	if err == nil || !strings.Contains(err.Error(), "no native fork") {
		t.Fatalf("fork of a tool without fork: %v\n%s", err, out)
	}
	if l, _ := testStore(dir).List(conv.Filter{Archived: true}); len(l) != 1 {
		t.Fatalf("a refused fork recorded something: %+v", l)
	}
}

func TestForkRefusesWithoutNativeID(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	writeForkAdapter(t, dir)
	forkParent(t, dir, "forky", "")
	_, err := runHost(t, "", "agents", "fork", "plan a")
	if err == nil || !strings.Contains(err.Error(), "id is not known") {
		t.Fatalf("fork without native id: %v", err)
	}
	if l, _ := testStore(dir).List(conv.Filter{Archived: true}); len(l) != 1 {
		t.Fatalf("a refused fork recorded something: %+v", l)
	}
}

func TestForkRecordsLineage(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	writeForkAdapter(t, dir)
	parent := forkParent(t, dir, "forky", forkParentNative)
	mustRun(t, "", "up")
	before := len(historyEvents(t))
	out := mustRun(t, "", "agents", "fork", "plan a", "--name", "plan b")
	l, err := testStore(dir).List(conv.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var f conv.Conversation
	for _, c := range l {
		if c.ID != parent.ID {
			f = c
		}
	}
	if f.Name != "plan b" || f.Tool != "forky" || f.Project != "demo" || f.Cwd != dir || f.State != conv.StateStarting {
		t.Fatalf("fork record %+v", f)
	}
	if f.ForkedFrom != parent.ID || f.ForkedFromNative != forkParentNative || len(f.NativeID) != 36 || f.NativeID == forkParentNative {
		t.Fatalf("lineage %+v", f)
	}
	if len(f.LaunchArgv) != 0 || len(f.Tags) != 0 {
		t.Fatalf("fork copied launch state or tags: %+v", f)
	}
	if evs := historyEvents(t); len(evs) != before+1 || evs[0].Kind != "agents.fork" {
		t.Fatalf("history %+v", evs)
	}
	if p := fd.pane(f.Pane); p == nil || !slices.Equal(p.argv, []string{testSelf, "agents", "pane", f.ID}) {
		t.Fatalf("pane %q: %v", f.Pane, fd.calls)
	}
	if f.Pane != convPane(f.ID) || fd.windowOf(f.Pane) == nil || fd.windowOf(f.Pane).name != "✻ plan b" {
		t.Fatalf("fork not in a window of its own: %q %+v", f.Pane, fd.windowOf(f.Pane))
	}
	if !strings.Contains(out, "forked plan a") {
		t.Fatalf("out:\n%s", out)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "", "agents", "ls", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r["id"] == f.ID {
			found = r["forked_from"] == parent.ID
		}
	}
	if !found {
		t.Fatalf("ls --json lacks forked_from: %v", rows)
	}
	// Default name.
	mustRun(t, "", "agents", "fork", "plan a")
	if l, _ := testStore(dir).List(conv.Filter{}); len(l) != 3 {
		t.Fatalf("second fork: %d records", len(l))
	}
}

// Review 2: an unnamed original (an imported one) gives the fork the
// <tool>-<id suffix> name agents new uses, never one starting with "-".
func TestForkDefaultNameOfUnnamedParent(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	writeForkAdapter(t, dir)
	p := forkParent(t, dir, "forky", forkParentNative)
	if _, err := testStore(dir).Update(p.ID, func(r *conv.Conversation) error { r.Name = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "agents", "fork", p.ID)
	l, _ := testStore(dir).List(conv.Filter{})
	for _, c := range l {
		if c.ID == p.ID {
			continue
		}
		if want := "forky-" + strings.ToLower(c.ID[len(c.ID)-6:]); c.Name != want {
			t.Fatalf("fork name %q, want %q", c.Name, want)
		}
	}
	if _, err := runHost(t, "", "agents", "fork", p.ID, "--name", "-x"); err == nil {
		t.Fatal("a name starting with - accepted")
	}
}
