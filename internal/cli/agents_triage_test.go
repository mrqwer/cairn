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

// agents clean proposes only empty conversations by default and old ones
// with --older; never a curated one (own name, a project chosen by hand,
// any tag or mark), a running one, or a continued-after-compaction one;
// it asks (no terminal: nothing happens), --yes archives, undo restores.
func TestCleanNeverArchivesCuratedOrRunning(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	old := time.Now().Add(-60 * 24 * time.Hour)
	recent := time.Now().Add(-time.Hour)
	empty := filepath.Join(dir, "empty.jsonl")
	writeFile(t, empty, `{"type":"assistant","sessionId":"e","message":{"role":"assistant","content":"hello"},"timestamp":"2026-11-01T10:00:00Z"}`+"\n")
	cont := filepath.Join(dir, "cont.jsonl")
	writeFile(t, cont, `{"type":"user","sessionId":"k","message":{"role":"user","content":"This session is being continued from a previous conversation that ran out of context. The conversation is summarized below:\nAnalysis:\nThe owner asked to fix the login retry."},"timestamp":"2026-11-01T10:00:00Z"}`+"\n")
	putConvs(t, dir,
		conv.Conversation{ID: "01OLD", Tool: "fake", State: conv.StateStopped, LastActivityAt: old},
		conv.Conversation{ID: "01NAM", Tool: "fake", Name: "my work", State: conv.StateStopped, LastActivityAt: old},
		conv.Conversation{ID: "01MAN", Tool: "fake", Project: "demo", ProjectManual: true, State: conv.StateStopped, LastActivityAt: old},
		conv.Conversation{ID: "01TAG", Tool: "fake", Tags: []string{"sys"}, State: conv.StateStopped, LastActivityAt: old},
		conv.Conversation{ID: "01IMP", Tool: "fake", State: conv.StateStopped, LastActivityAt: old, Tags: []string{conv.MarkImportant}},
		conv.Conversation{ID: "01OPN", Tool: "fake", State: conv.StateStopped, LastActivityAt: old, Tags: []string{conv.MarkOpen}},
		conv.Conversation{ID: "01RUN", Tool: "fake", State: conv.StateWorking, LastActivityAt: old},
		conv.Conversation{ID: "01LCK", Tool: "fake", State: conv.StateIdle, LastActivityAt: old},
		conv.Conversation{ID: "01NEW", Tool: "fake", State: conv.StateStopped, LastActivityAt: recent},
		conv.Conversation{ID: "01EMP", Tool: "claude", NativeID: "e", TranscriptRef: empty, State: conv.StateStopped, LastActivityAt: recent},
		conv.Conversation{ID: "01CNT", Tool: "claude", NativeID: "k", TranscriptRef: cont, State: conv.StateStopped, LastActivityAt: recent},
	)
	rel, err := agents.AcquireConvLocks(testStore(dir), convByID(t, dir)["01LCK"])
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	archived := func() map[string]bool {
		m := map[string]bool{}
		for id, c := range convByID(t, dir) {
			if c.ArchivedAt != nil {
				m[id] = true
			}
		}
		return m
	}
	out := mustRun(t, "", "agents", "clean")
	if !strings.Contains(out, "emp") && !strings.Contains(out, "claude conversation") || !strings.Contains(out, "nothing archived") {
		t.Fatalf("proposal:\n%s", out)
	}
	if a := archived(); len(a) != 0 {
		t.Fatalf("archived without --yes: %v", a)
	}
	mustRun(t, "", "agents", "clean", "--yes")
	if a := archived(); len(a) != 1 || !a["01EMP"] {
		t.Fatalf("default clean archived %v, want only the empty one", a)
	}
	mustRun(t, "", "undo")
	if a := archived(); len(a) != 0 {
		t.Fatalf("after undo %v", a)
	}
	mustRun(t, "", "agents", "clean", "--older", "30d", "--yes")
	if a := archived(); len(a) != 1 || !a["01OLD"] {
		t.Fatalf("--older archived %v, want 01OLD", a)
	}
	mustRun(t, "", "undo")
	mustRun(t, "", "agents", "clean", "--older", "30d", "--empty", "--yes")
	if a := archived(); len(a) != 2 || !a["01OLD"] || !a["01EMP"] {
		t.Fatalf("--older --empty archived %v", a)
	}
	mustRun(t, "", "undo")
	for _, bad := range [][]string{{"--project", "nosuch"}, {"--older", "0d"}} {
		if _, err := runHost(t, "", append([]string{"agents", "clean"}, bad...)...); err == nil {
			t.Fatalf("clean %v accepted", bad)
		}
	}
}

// A bulk move leaves task conversations where they are, one line each,
// and moves the rest; re-archiving keeps the first archive time; an
// unarchive of a live one says so.
func TestMoveSkipsTaskAndArchiveKeepsTime(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	putConvs(t, dir,
		conv.Conversation{ID: "01A", Tool: "fake", State: conv.StateStopped},
		conv.Conversation{ID: "01T", Tool: "fake", Task: "01TASK", Project: "demo", State: conv.StateStopped},
	)
	out := mustRun(t, "", "agents", "move", "01A", "01T", "--project", "demo")
	if !strings.Contains(out, "skipped 01T") {
		t.Fatalf("move:\n%s", out)
	}
	if cs := convByID(t, dir); cs["01A"].Project != "demo" {
		t.Fatalf("01A not moved: %+v", cs["01A"])
	}
	if _, err := runHost(t, "", "agents", "move", "01T", "--project", "none"); err == nil {
		t.Fatal("a move of only task conversations succeeded")
	}
	if out := mustRun(t, "", "agents", "unarchive", "01A"); !strings.Contains(out, "not archived") {
		t.Fatalf("unarchive live: %s", out)
	}
	mustRun(t, "", "agents", "archive", "01A")
	first := *convByID(t, dir)["01A"].ArchivedAt
	time.Sleep(10 * time.Millisecond)
	mustRun(t, "", "agents", "archive", "01A")
	if got := *convByID(t, dir)["01A"].ArchivedAt; !got.Equal(first) {
		t.Fatalf("archive time moved %v -> %v", first, got)
	}
}
