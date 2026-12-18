package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/rev"
)

// wantChanged fails unless err is a ChangedError naming what.
func wantChanged(t *testing.T, err error, what string) {
	t.Helper()
	var ce *ChangedError
	if !errors.As(err, &ce) || ce.ExitCode() != 3 || !strings.Contains(ce.Error(), what) {
		t.Fatalf("want changed elsewhere (%s), got %v", what, err)
	}
}

// A conversation command given the revisions the UI showed writes only
// when they still match; otherwise it changes nothing and exits 3. Live
// state from hooks does not change a revision.
func TestExpectRevConversations(t *testing.T) {
	const idA, idB, idZ = "01JX0000000000000000000001", "01JX0000000000000000000002", "01JX0000000000000000000099"
	dir, _, _ := agentsTestEnv(t)
	putConvs(t, dir,
		conv.Conversation{ID: idA, Tool: "fake", Name: "alpha", State: conv.StateStopped},
		conv.Conversation{ID: idB, Tool: "fake", Name: "beta", State: conv.StateStopped},
	)
	revOf := func(id string) string { return conv.Rev(convByID(t, dir)[id]) }
	a0, b0 := revOf(idA), revOf(idB)

	// A hook's state change is not a change of what the user set.
	if _, err := testStore(dir).Update(idA, func(c *conv.Conversation) error { c.State = conv.StateWorking; return nil }); err != nil {
		t.Fatal(err)
	}
	if revOf(idA) != a0 {
		t.Fatal("a state change moved the revision")
	}

	mustRun(t, "", "agent", "name", "--expect-rev="+a0, idA, "alpha2")
	if c := convByID(t, dir)[idA]; c.Name != "alpha2" || revOf(idA) == a0 {
		t.Fatalf("name with the right revision: %+v", c)
	}
	// The same revision again is stale now: nothing is written.
	_, err := runHost(t, "", "agent", "name", "--expect-rev="+a0, idA, "alpha3")
	wantChanged(t, err, "conversation alpha2 was changed")
	if c := convByID(t, dir)[idA]; c.Name != "alpha2" {
		t.Fatalf("a stale rename wrote: %+v", c)
	}

	// Several: one revision per id, in order; one stale one stops all.
	a1 := revOf(idA)
	_, err = runHost(t, "", "agent", "mark", "--expect-rev="+b0+","+a1, idA, idB, "important")
	wantChanged(t, err, "was changed")
	if cs := convByID(t, dir); conv.Important(cs[idA]) || conv.Important(cs[idB]) {
		t.Fatal("a mark with a stale revision wrote")
	}
	mustRun(t, "", "agent", "mark", "--expect-rev="+a1+","+b0, idA, idB, "important")
	if cs := convByID(t, dir); !conv.Important(cs[idA]) || !conv.Important(cs[idB]) {
		t.Fatal("mark with the right revisions")
	}
	if _, err := runHost(t, "", "agent", "mark", "--expect-rev="+a1, idA, idB, "open"); err == nil || strings.Contains(err.Error(), "changed elsewhere") {
		t.Fatalf("one revision for two ids: %v", err)
	}
	if _, err := runHost(t, "", "agent", "archive", "--expect-rev=-x", idA); err == nil || !strings.Contains(err.Error(), "not a revision") {
		t.Fatalf("a bad revision: %v", err)
	}

	b1 := revOf(idB)
	mustRun(t, "", "agent", "move", "--expect-rev="+b1, idB, "--project", "demo")
	mustRun(t, "", "agent", "archive", "--expect-rev="+revOf(idB), idB)
	mustRun(t, "", "agent", "unarchive", "--expect-rev="+revOf(idB), idB)
	if c := convByID(t, dir)[idB]; c.Project != "demo" || c.ArchivedAt != nil {
		t.Fatalf("move, archive, unarchive: %+v", c)
	}
	// An undo is a change too.
	b2 := revOf(idB)
	mustRun(t, "", "undo")
	_, err = runHost(t, "", "agent", "move", "--expect-rev="+b2, idB, "--project", "none")
	wantChanged(t, err, "conversation beta was changed")

	// An id that no longer exists is a change; without a revision it is
	// the usual error.
	_, err = runHost(t, "", "agent", "archive", "--expect-rev="+b2, idZ)
	wantChanged(t, err, "conversation "+idZ+" no longer exists")
	if _, err := runHost(t, "", "agent", "archive", idZ); err == nil || errors.As(err, new(*ChangedError)) {
		t.Fatalf("archive of an unknown id without a revision: %v", err)
	}

	// A name with a revision is a usage error, not a change.
	if _, err := runHost(t, "", "agent", "archive", "--expect-rev="+b2, "beta"); err == nil || errors.As(err, new(*ChangedError)) || !strings.Contains(err.Error(), "ids, not names") {
		t.Fatalf("a name with --expect-rev: %v", err)
	}

	// agent ls --json shows each revision.
	var rows []struct{ ID, Rev string }
	if err := json.Unmarshal([]byte(mustRun(t, "", "agent", "ls", "--json", "--all")), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Rev != revOf(r.ID) {
			t.Fatalf("ls --json rev of %s: %q, want %q", r.ID, r.Rev, revOf(r.ID))
		}
	}
}

// Project files and cairn.toml: the revision is the file's; a hand edit
// is a change, and so is a file that is gone.
func TestExpectRevFiles(t *testing.T) {
	dir, fd := wsTestEnv(t)
	addProject(t, "web", dir)
	path := filepath.Join(dir, "config/cairn/projects/web.toml")
	fileRev := func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return rev.Of(b)
	}
	var rows []struct{ ID, Rev string }
	if err := json.Unmarshal([]byte(mustRun(t, "", "project", "ls", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Rev != fileRev() {
		t.Fatalf("project ls --json: %+v, want rev %s", rows, fileRev())
	}
	r0 := fileRev()

	// A hand edit since: sync applies nothing, archive writes nothing.
	b, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(b, "\n# by hand\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	r1 := fileRev()
	_, err := runHost(t, "", "sync", "web", "--expect-rev="+r0)
	wantChanged(t, err, "project web was changed")
	if m := fd.mutations(); len(m) != 0 {
		t.Fatalf("a stale sync touched tmux: %v", m)
	}
	_, err = runHost(t, "", "project", "archive", "--expect-rev="+r0, "web")
	wantChanged(t, err, "project web was changed")
	if fileRev() != r1 {
		t.Fatal("a stale archive wrote")
	}
	mustRun(t, "", "project", "archive", "--expect-rev="+r1, "web")
	r2 := fileRev()
	mustRun(t, "", "project", "rm", "--yes", "--expect-rev="+r2, "web")
	_, err = runHost(t, "", "project", "unarchive", "--expect-rev="+r2, "web")
	wantChanged(t, err, "project web no longer exists")

}

// cairn.toml before its first write has the revision of no content; a
// project's default account checks the project file.
func TestExpectRevAccountDefault(t *testing.T) {
	dir, _ := accountsTestEnv(t)
	mustRun(t, "", "account", "add", "fake", "work", "--no-login")
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	_ = os.Remove(cfg)
	mustRun(t, "", "account", "default", "fake", "work", "--expect-rev="+rev.Of(nil))
	_, err := runHost(t, "", "account", "default", "fake", "main", "--expect-rev="+rev.Of(nil))
	wantChanged(t, err, "cairn.toml was changed")
	pf := projectPath(t, "demo")
	r := rev.Of([]byte(readFile(t, pf)))
	mustRun(t, "", "account", "default", "fake", "work", "--project", "demo", "--expect-rev="+r)
	_, err = runHost(t, "", "account", "default", "fake", "main", "--project", "demo", "--expect-rev="+r)
	wantChanged(t, err, "project demo was changed")
}

// An undo takes the edit lock the conversation commands hold between
// their revision check and their write: it waits for one in flight, so a
// checked command never writes over an undo it did not see.
func TestUndoWaitsForConversationEdit(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	putConvs(t, dir, conv.Conversation{ID: "01A", Tool: "fake", Name: "alpha", State: conv.StateStopped})
	mustRun(t, "", "agent", "name", "01A", "beta")
	release, err := testStore(dir).LockEdit()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := runHost(t, "", "undo"); done <- err }()
	select {
	case err := <-done:
		release()
		t.Fatalf("undo ran while a conversation edit held the lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if c := convByID(t, dir)["01A"]; c.Name != "beta" {
		t.Fatalf("undo wrote while locked: %+v", c)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if c := convByID(t, dir)["01A"]; c.Name != "alpha" {
		t.Fatalf("undo after the lock: %+v", c)
	}
}

// commitEdits is a compare-and-swap: an overlay that changed after it was
// read is not written over (exit 3), and nothing is recorded.
func TestCommitEditsRefusesChangedFile(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	putConvs(t, dir, conv.Conversation{ID: "01A", Tool: "fake", Name: "alpha", State: conv.StateStopped})
	e, err := loadAgents()
	if err != nil {
		t.Fatal(err)
	}
	ed, err := e.curatedEdit("01A", func(cu *conv.Curated) { cu.Tags = []string{"mine"} })
	if err != nil {
		t.Fatal(err)
	}
	if err := testStore(dir).UpdateCurated("01A", func(cu *conv.Curated) bool { cu.Tags = []string{"theirs"}; return true }); err != nil {
		t.Fatal(err)
	}
	wantChanged(t, commitEdits(e.dirs, "agents.tag", "tag", []fileEdit{ed}), "changed while this command ran")
	if c := convByID(t, dir)["01A"]; len(c.Tags) != 1 || c.Tags[0] != "theirs" {
		t.Fatalf("the other write was lost: %+v", c.Tags)
	}
}
