package board

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/history"
)

// TestRev: the notes revision is stable, short hex, and differs per text.
func TestRev(t *testing.T) {
	a, b := Rev([]byte("one\n")), Rev([]byte("two\n"))
	if a == b || len(a) != 16 || Rev(nil) != Rev([]byte{}) || !ValidRev(a) || ValidRev("xyz") || ValidRev(a+"0") {
		t.Fatalf("rev %q %q", a, b)
	}
}

// TestDuplicateIDsRefused: a hand-edited file with one id twice: Find and
// Remove refuse to act on it (naming the duplicate), Has still sees it.
func TestDuplicateIDsRefused(t *testing.T) {
	f := File{Project: "api", Tasks: []Task{{ID: "3", Title: "a", Status: Todo}, {ID: "3", Title: "b", Status: Todo}, {ID: "4", Title: "c", Status: Todo}}}
	if _, err := f.Find("3"); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("find: %v", err)
	}
	if _, err := f.Remove("3"); err == nil || len(f.Tasks) != 3 {
		t.Fatalf("remove: %v %d", err, len(f.Tasks))
	}
	if _, err := f.SetStatus("3", Done, t0); err == nil {
		t.Fatal("set status on a duplicate")
	}
	if !f.Has("3") || !f.Has("#4") || f.Has("5") {
		t.Fatal("has")
	}
	if _, err := f.Remove("4"); err != nil || len(f.Tasks) != 2 {
		t.Fatalf("remove 4: %v", err)
	}
}

// TestKeyOfResolvesSymlinks: a root reached through a symlink has the same
// key as the real one (the CLI resolves its directory, the views take the
// conversations' recorded cwd).
func TestKeyOfResolvesSymlinks(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if KeyOf("", link) != KeyOf("", real) {
		t.Fatal("a symlinked root has another key")
	}
	if KeyOf("", "/no/such/dir") == "" || KeyOf("api", "") != "api" {
		t.Fatal("key")
	}
}

// TestCompactRoundTrip: a big board change is recorded as its changed
// lines only, and Expand rebuilds both sides from the file as it is.
func TestCompactRoundTrip(t *testing.T) {
	big := strings.Repeat("line of the notes\n", 2000)
	before := []byte(big + "old tail\n" + big)
	after := []byte(big + "new tail\nmore\n" + big)
	c := history.FileChange{Path: "/s/board/api.md", Before: before, After: after, BeforeExists: true, AfterExists: true}
	cc, ops := Compact(c)
	if ops == nil || len(cc.Before)+len(cc.After) > 100 {
		t.Fatalf("not compact: %d %d %s", len(cc.Before), len(cc.After), ops)
	}
	b, a, err := Expand(cc, ops, after)
	if err != nil || !bytes.Equal(b, before) || !bytes.Equal(a, after) {
		t.Fatalf("expand from after: %v", err)
	}
	b, a, err = Expand(cc, ops, before)
	if err != nil || !bytes.Equal(b, before) || !bytes.Equal(a, after) {
		t.Fatalf("expand from before: %v", err)
	}
	if _, _, err := Expand(cc, ops, []byte("something else")); err == nil {
		t.Fatal("expand from another text")
	}
	// Small changes and new files stay whole.
	for _, c := range []history.FileChange{
		{Path: "p", Before: []byte("a\n"), After: []byte("b\n"), BeforeExists: true, AfterExists: true},
		{Path: "p", After: after, AfterExists: true},
	} {
		if cc, ops := Compact(c); ops != nil || !bytes.Equal(cc.After, c.After) {
			t.Fatalf("compacted %q", ops)
		}
	}
	var o struct{ Pre, Suf int }
	if err := json.Unmarshal(ops, &o); err != nil || o.Pre == 0 || o.Suf == 0 {
		t.Fatalf("ops %s", ops)
	}
}

// TestAddKeepsTasksFileTail: adding a task to a long board changes only
// the end of the tasks file (Next is written after the tasks), so its
// history record stays small.
func TestAddKeepsTasksFileTail(t *testing.T) {
	f := File{Version: 1, Project: "api", Next: 1}
	for range 300 {
		if _, err := f.Add("a task with a title", "", t0); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := encode(f)
	if _, err := f.Add("one more", "", t0); err != nil {
		t.Fatal(err)
	}
	after, _ := encode(f)
	cc, ops := Compact(history.FileChange{Path: "p", Before: before, After: after, BeforeExists: true, AfterExists: true})
	if ops == nil || len(cc.After) > 400 {
		t.Fatalf("add recorded %d bytes", len(cc.After))
	}
}
