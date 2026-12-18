package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/board"
)

// TestNoteStdinBase: --base saves only over the notes it names; a
// mismatch writes nothing, exits 3 and says so plainly.
func TestNoteStdinBase(t *testing.T) {
	_, repo := boardEnv(t)
	t.Chdir(repo)
	mustRun(t, "one\n", "note", "--stdin")
	rev := board.Rev([]byte("one\n"))
	if out := mustRun(t, "two\n", "note", "api", "--stdin", "--base", rev); !strings.Contains(out, "saved the notes of api") {
		t.Fatalf("save with the right base: %q", out)
	}
	out, err := runHost(t, "three\n", "note", "api", "--stdin", "--base", rev)
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != exitNotesChanged || !strings.Contains(out, "notes of api changed since") {
		t.Fatalf("stale base: %v %q", err, out)
	}
	if got := mustRun(t, "", "note", "--print"); got != "two\n" {
		t.Fatalf("a stale save wrote: %q", got)
	}
	for _, args := range [][]string{{"note", "--stdin", "--base", "zz"}, {"note", "--base", rev}, {"note", "--append", "x", "--base", rev}} {
		if _, err := runHost(t, "", args...); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	// No notes yet: the revision of the empty text.
	addProject(t, "web", t.TempDir())
	mustRun(t, "x\n", "note", "web", "--stdin", "--base", board.Rev(nil))
}

// TestTodoAddProjectOnlyByFlagOrDash: the project comes from -p or one
// word before "--"; otherwise every word is the title, on the project of
// the current directory.
func TestTodoAddProjectOnlyByFlagOrDash(t *testing.T) {
	_, repo := boardEnv(t)
	addProject(t, "web", t.TempDir())
	t.Chdir(repo)
	if out := mustRun(t, "", "todo", "add", "web", "is", "slow"); out != "added api#1: web is slow\n" {
		t.Fatalf("words: %q", out)
	}
	if out := mustRun(t, "", "todo", "add", "-p", "web", "fix", "it"); out != "added web#1: fix it\n" {
		t.Fatalf("-p: %q", out)
	}
	if out := mustRun(t, "", "todo", "add", "web", "--", "-v", "flag"); out != "added web#2: -v flag\n" {
		t.Fatalf("dash: %q", out)
	}
	if out := mustRun(t, "", "todo", "add", "--", "-x"); out != "added api#2: -x\n" {
		t.Fatalf("dash only: %q", out)
	}
	for _, c := range [][]string{{"todo", "add", "a", "b", "--", "t"}, {"todo", "add", "nope", "--", "t"}, {"todo", "add", "-p", "web", "x", "--", "t"}} {
		if _, err := runHost(t, "", c...); err == nil {
			t.Errorf("%v: no error", c)
		}
	}
}

// TestProjectRenameMovesBoard: rename moves the board (tasks and notes,
// the file's project rewritten) in the same history event; undo moves it
// back; a target that has a board already is refused.
func TestProjectRenameMovesBoard(t *testing.T) {
	_, repo := boardEnv(t)
	t.Chdir(repo)
	mustRun(t, "", "todo", "add", "keep", "me")
	mustRun(t, "", "note", "--append", "the notes")
	dir := filepath.Join(testDirs(t).State, "board")
	mustRun(t, "", "project", "rename", "api", "backend")
	if _, err := os.Stat(filepath.Join(dir, "api.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old tasks file: %v", err)
	}
	if b := todoLs(t, "backend"); len(b) != 1 || b[0].Project != "backend" || len(b[0].Tasks) != 1 {
		t.Fatalf("moved board: %+v", b)
	}
	if out := mustRun(t, "", "note", "backend", "--print"); out != "the notes\n" {
		t.Fatalf("moved notes: %q", out)
	}
	for _, n := range []string{"backend.json", "backend.md"} {
		if st, err := os.Stat(filepath.Join(dir, n)); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v", n, err)
		}
	}
	mustRun(t, "", "undo")
	if b := todoLs(t, "api"); len(b) != 1 || b[0].Project != "api" || len(b[0].Tasks) != 1 {
		t.Fatalf("after undo: %+v", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "backend.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("undo left the new notes: %v", err)
	}
	// A board already under the new id stops the rename.
	if err := os.WriteFile(filepath.Join(dir, "web.md"), []byte("other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "project", "rename", "api", "web"); err == nil || !strings.Contains(out+err.Error(), "has a board already") {
		t.Fatalf("rename onto a board: %v %q", err, out)
	}
	if ws, err := loadWorkspace(); err != nil {
		t.Fatal(err)
	} else if _, ok := ws.Project("api"); !ok {
		t.Fatal("refused rename renamed")
	}
}

// TestBoardHistoryCompactAndUndo: a change to long notes is recorded as
// its changed lines; undo still restores the whole file, restore is
// refused with a pointer to undo.
func TestBoardHistoryCompactAndUndo(t *testing.T) {
	_, repo := boardEnv(t)
	t.Chdir(repo)
	long := strings.Repeat("a line of notes that stays\n", 2000)
	mustRun(t, long, "note", "--stdin")
	mustRun(t, "", "note", "--append", "one more")
	evs := histEvents(t)
	if e := evs[0]; e.Kind != board.KindNote || len(e.Files[0].Before)+len(e.Files[0].After) > 100 || !board.IsCompact(e.Ops) {
		t.Fatalf("not compact: %d %d %s", len(e.Files[0].Before), len(e.Files[0].After), e.Ops)
	}
	if _, err := runHost(t, "", "history", "restore", evs[0].ID); err == nil {
		t.Fatal("restore of a compact event")
	}
	mustRun(t, "", "undo")
	if out := mustRun(t, "", "note", "--print"); out != long {
		t.Fatalf("undo: %d bytes", len(out))
	}
	mustRun(t, "", "undo", histEvents(t)[0].ID) // redo
	if out := mustRun(t, "", "note", "--print"); out != long+"one more\n" {
		t.Fatalf("redo: %d bytes", len(out))
	}
	// A file changed behind the record is a conflict, not a wrong rebuild.
	mustRun(t, "", "note", "--append", "and another")
	p := filepath.Join(testDirs(t).State, "board", "api.md")
	if err := os.WriteFile(p, []byte("hand edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "undo"); err == nil || !strings.Contains(out, "cannot undo") {
		t.Fatalf("undo over a hand edit: %v %q", err, out)
	}
	if b, _ := os.ReadFile(p); string(b) != "hand edit\n" {
		t.Fatalf("undo wrote %q", b)
	}
}

// TestTodoDuplicateIDRefused: a hand-edited board with an id twice: rm
// refuses (nothing removed) and says why.
func TestTodoDuplicateIDRefused(t *testing.T) {
	_, repo := boardEnv(t)
	t.Chdir(repo)
	mustRun(t, "", "todo", "add", "one")
	p := filepath.Join(testDirs(t).State, "board", "api.json")
	b, _ := os.ReadFile(p)
	f := strings.Replace(string(b), `"tasks": [`, `"tasks": [{"id":"1","title":"dup","status":"todo","created":"2026-12-18T09:00:00Z","updated":"2026-12-18T09:00:00Z"},`, 1)
	if err := os.WriteFile(p, []byte(f), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "todo", "rm", "1"); err == nil || !strings.Contains(out+err.Error(), "more than once") {
		t.Fatalf("rm duplicate: %v %q", err, out)
	}
	if b := todoLs(t); len(b[0].Tasks) != 2 {
		t.Fatalf("removed: %+v", b)
	}
}
