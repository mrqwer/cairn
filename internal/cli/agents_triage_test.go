package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents"
	"github.com/mrqwer/cairn/internal/agents/conv"
)

func convByID(t *testing.T, dir string) map[string]conv.Conversation {
	t.Helper()
	l, err := testStore(dir).List(conv.Filter{Archived: true})
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]conv.Conversation{}
	for _, c := range l {
		m[c.ID] = c
	}
	return m
}

// agents mark sets and clears the reserved open and important tags of
// many conversations as one undoable event, keeps other tags, and ls
// shows the marks and filters by them.
func TestAgentsMarkAndLsFilters(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	putConvs(t, dir,
		conv.Conversation{ID: "01A", Tool: "fake", Name: "alpha", Tags: []string{"sys"}, State: conv.StateStopped},
		conv.Conversation{ID: "01B", Tool: "fake", Name: "beta", State: conv.StateStopped},
		conv.Conversation{ID: "01C", Tool: "fake", Name: "gamma", State: conv.StateStopped},
	)
	mustRun(t, "", "agents", "mark", "alpha", "01B", "important")
	mustRun(t, "", "agents", "mark", "beta", "open")
	cs := convByID(t, dir)
	if !conv.Important(cs["01A"]) || !conv.Important(cs["01B"]) || !conv.Open(cs["01B"]) || conv.Open(cs["01A"]) {
		t.Fatalf("marks %+v", cs)
	}
	if !strings.Contains(strings.Join(cs["01A"].Tags, ","), "sys") {
		t.Fatalf("other tag lost: %v", cs["01A"].Tags)
	}
	out := mustRun(t, "", "agents", "ls", "--important")
	if !strings.Contains(out, "alpha") || !strings.Contains(out, "beta") || strings.Contains(out, "gamma") {
		t.Fatalf("ls --important:\n%s", out)
	}
	if !strings.Contains(out, conv.GlyphImportant) {
		t.Fatalf("no important glyph:\n%s", out)
	}
	out = mustRun(t, "", "agents", "ls", "--open")
	if strings.Contains(out, "alpha") || !strings.Contains(out, "beta") {
		t.Fatalf("ls --open:\n%s", out)
	}
	mustRun(t, "", "agents", "mark", "beta", "done")
	if c := convByID(t, dir)["01B"]; conv.Open(c) || !conv.Important(c) {
		t.Fatalf("done: %+v", c.Tags)
	}
	mustRun(t, "", "agents", "mark", "alpha", "beta", "none")
	if c := convByID(t, dir)["01A"]; conv.Important(c) || len(c.Tags) != 1 {
		t.Fatalf("none: %+v", c.Tags)
	}
	mustRun(t, "", "undo")
	if cs := convByID(t, dir); !conv.Important(cs["01A"]) || !conv.Important(cs["01B"]) {
		t.Fatalf("undo of none: %+v %+v", cs["01A"].Tags, cs["01B"].Tags)
	}
	mustRun(t, "", "agents", "mark", "alpha", "-important")
	if conv.Important(convByID(t, dir)["01A"]) {
		t.Fatal("-important kept the mark")
	}
	if _, err := runHost(t, "", "agents", "mark", "alpha", "urgent"); err == nil {
		t.Fatal("unknown marker accepted")
	}
}

// Archiving several conversations is one event: their windows go from
// the project file together and one undo brings both back; unarchive
// shows them again.
func TestArchiveManyAndUnarchive(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "one")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "two")
	ids := []string{}
	for id := range convByID(t, dir) {
		ids = append(ids, id)
	}
	mustRun(t, "", "agents", "archive", "one", "two")
	for _, id := range ids {
		if c := convByID(t, dir)[id]; c.ArchivedAt == nil || strings.Contains(projectText(t, dir), id) {
			t.Fatalf("%s not archived and unbound: %+v\n%s", id, c, projectText(t, dir))
		}
	}
	mustRun(t, "", "undo")
	for _, id := range ids {
		if c := convByID(t, dir)[id]; c.ArchivedAt != nil || !strings.Contains(projectText(t, dir), id) {
			t.Fatalf("%s not restored by one undo: %+v\n%s", id, c, projectText(t, dir))
		}
	}
	mustRun(t, "", "agents", "archive", "one", "two")
	mustRun(t, "", "agents", "unarchive", "one", "two")
	for _, id := range ids {
		if c := convByID(t, dir)[id]; c.ArchivedAt != nil {
			t.Fatalf("%s still archived", id)
		}
	}
}

// agents clean proposes archiving old and empty conversations, never an
// open or important one or one whose tool runs; it asks (no terminal:
// nothing happens), --yes archives, and undo restores.
func TestCleanNeverArchivesMarkedOrRunning(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	old := time.Now().Add(-60 * 24 * time.Hour)
	recent := time.Now().Add(-time.Hour)
	empty := filepath.Join(dir, "empty.jsonl")
	writeFile(t, empty, `{"type":"assistant","sessionId":"e","message":{"role":"assistant","content":"hello"},"timestamp":"2026-11-01T10:00:00Z"}`+"\n")
	putConvs(t, dir,
		conv.Conversation{ID: "01OLD", Tool: "fake", Name: "old", State: conv.StateStopped, LastActivityAt: old},
		conv.Conversation{ID: "01IMP", Tool: "fake", Name: "imp", State: conv.StateStopped, LastActivityAt: old, Tags: []string{conv.MarkImportant}},
		conv.Conversation{ID: "01OPN", Tool: "fake", Name: "opn", State: conv.StateStopped, LastActivityAt: old, Tags: []string{conv.MarkOpen}},
		conv.Conversation{ID: "01RUN", Tool: "fake", Name: "run", State: conv.StateWorking, LastActivityAt: old},
		conv.Conversation{ID: "01LCK", Tool: "fake", Name: "lck", State: conv.StateIdle, LastActivityAt: old},
		conv.Conversation{ID: "01NEW", Tool: "fake", Name: "new", State: conv.StateStopped, LastActivityAt: recent},
		conv.Conversation{ID: "01EMP", Tool: "claude", NativeID: "e", TranscriptRef: empty, State: conv.StateStopped, LastActivityAt: recent},
	)
	rel, err := agents.AcquireConvLocks(testStore(dir), convByID(t, dir)["01LCK"])
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	out := mustRun(t, "", "agents", "clean")
	if !strings.Contains(out, "old") || strings.Contains(out, "imp") || !strings.Contains(out, "nothing archived") {
		t.Fatalf("proposal:\n%s", out)
	}
	for id, c := range convByID(t, dir) {
		if c.ArchivedAt != nil {
			t.Fatalf("%s archived without --yes", id)
		}
	}
	mustRun(t, "", "agents", "clean", "--yes")
	got := map[string]bool{}
	for id, c := range convByID(t, dir) {
		got[id] = c.ArchivedAt != nil
	}
	want := map[string]bool{"01OLD": true, "01EMP": true}
	for id, a := range got {
		if a != want[id] {
			t.Fatalf("archived %v, want %v", got, want)
		}
	}
	mustRun(t, "", "undo")
	for id, c := range convByID(t, dir) {
		if c.ArchivedAt != nil {
			t.Fatalf("%s still archived after undo", id)
		}
	}
	// --empty alone leaves the old one; --older alone the empty one.
	mustRun(t, "", "agents", "clean", "--empty", "--yes")
	if cs := convByID(t, dir); cs["01OLD"].ArchivedAt != nil || cs["01EMP"].ArchivedAt == nil {
		t.Fatal("--empty chose wrong")
	}
	mustRun(t, "", "undo")
	mustRun(t, "", "agents", "clean", "--older", "30d", "--project", "none", "--yes")
	if cs := convByID(t, dir); cs["01OLD"].ArchivedAt == nil || cs["01EMP"].ArchivedAt != nil {
		t.Fatal("--older chose wrong")
	}
}
