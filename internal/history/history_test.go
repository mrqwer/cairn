package history_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/history"
)

var cfgPath = P("/home/u/.config/cairn/projects/demo.toml")

// P is the Unix fixture path p as an absolute path of this OS: unchanged
// on Unix, C:\a\b for /a/b on Windows (fsx.Root drops the volume).
func P(p string) string {
	if runtime.GOOS == "windows" {
		return "C:" + filepath.FromSlash(p)
	}
	return p
}

func newStore(t *testing.T) (history.Store, fsx.Root) {
	t.Helper()
	root := fsx.Root{Dir: t.TempDir()}
	return history.Store{
		Root:         root,
		Path:         P("/home/u/.local/state/cairn/history.jsonl"),
		AllowedRoots: []string{P("/home/u/.config/cairn")},
	}, root
}

func write(t *testing.T, r fsx.Root, p, s string) {
	t.Helper()
	if err := r.WriteAtomic(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, r fsx.Root, p string) string {
	t.Helper()
	b, err := r.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func change(before, after string) history.FileChange {
	return history.FileChange{Path: cfgPath, Before: []byte(before), After: []byte(after), BeforeExists: true, AfterExists: true}
}

func TestAppendList(t *testing.T) {
	s, root := newStore(t)
	e1, err := s.Append("edit", "first", []history.FileChange{change("a\n", "b\n")})
	if err != nil {
		t.Fatal(err)
	}
	e2, err := s.Append("edit", "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e1.ID != "000001" || e2.ID != "000002" {
		t.Fatalf("ids = %s %s", e1.ID, e2.ID)
	}
	if e1.TS.IsZero() || e1.TS.Location() != nil && e1.TS.Location().String() != "UTC" {
		t.Fatalf("ts not UTC: %v", e1.TS)
	}
	evs, err := s.List(0)
	if err != nil || len(evs) != 2 {
		t.Fatalf("list = %v %v", evs, err)
	}
	if evs[0].ID != "000002" || evs[1].ID != "000001" {
		t.Fatalf("not newest first: %v", evs)
	}
	if !bytes.Equal(evs[1].Files[0].After, []byte("b\n")) || evs[1].Files[0].Path != cfgPath {
		t.Fatalf("snapshot lost: %+v", evs[1].Files)
	}
	if got, _ := s.List(1); len(got) != 1 || got[0].ID != "000002" {
		t.Fatalf("limit: %v", got)
	}
	g, err := s.Get("000001")
	if err != nil || g.Summary != "first" {
		t.Fatalf("get = %+v %v", g, err)
	}
	if _, err := s.Get("999999"); err == nil {
		t.Fatal("want error for unknown id")
	}
	st, err := os.Stat(root.Path(s.Path))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode().Perm())
	}
	raw := read(t, root, s.Path)
	for _, k := range []string{`"id":"000001"`, `"ts":"`, `"before_exists":true`, `"after_exists":true`, `"before":"YQo="`} {
		if !strings.Contains(raw, k) {
			t.Errorf("missing %s in %s", k, raw)
		}
	}
}

func TestListMissingFile(t *testing.T) {
	s, _ := newStore(t)
	evs, err := s.List(0)
	if err != nil || len(evs) != 0 {
		t.Fatalf("%v %v", evs, err)
	}
}

func TestTornLineThenAppend(t *testing.T) {
	s, root := newStore(t)
	if _, err := s.Append("edit", "one", nil); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(root.Path(s.Path), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"id":"000002","ts":"2026-`)
	_ = f.Close()
	e, err := s.Append("edit", "two", nil)
	if err != nil {
		t.Fatal(err)
	}
	// The torn line's id stays taken (WP27: a damaged id is never reused);
	// the line is kept aside and marked by a damaged event.
	if e.ID != "000003" {
		t.Fatalf("torn line id reused: id %s", e.ID)
	}
	evs, _ := s.List(0)
	if len(evs) != 3 || evs[0].Summary != "two" || evs[1].Kind != history.KindDamaged || evs[2].Summary != "one" {
		t.Fatalf("list = %+v", evs)
	}
}

func TestConcurrentAppendUniqueIDs(t *testing.T) {
	s, _ := newStore(t)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Append("edit", "x", nil); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	evs, _ := s.List(0)
	seen := map[string]bool{}
	for _, e := range evs {
		if seen[e.ID] {
			t.Fatalf("duplicate id %s", e.ID)
		}
		seen[e.ID] = true
	}
	if len(evs) != 20 {
		t.Fatalf("len = %d", len(evs))
	}
}

func TestUndoRestoresBeforeAndRecords(t *testing.T) {
	s, root := newStore(t)
	write(t, root, cfgPath, "new\n")
	e, _ := s.Append("edit", "change", []history.FileChange{change("old\n", "new\n")})
	u, err := s.Undo(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, cfgPath); got != "old\n" {
		t.Fatalf("content = %q", got)
	}
	if u.Kind != "undo" || len(u.Files) != 1 {
		t.Fatalf("undo event = %+v", u)
	}
	f := u.Files[0]
	if string(f.Before) != "new\n" || string(f.After) != "old\n" {
		t.Fatalf("reversed change = %+v", f)
	}
	// the undo itself is undoable
	if _, err := s.Undo(u.ID); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, cfgPath); got != "new\n" {
		t.Fatalf("redo content = %q", got)
	}
}

func TestUndoRemovesCreatedFile(t *testing.T) {
	s, root := newStore(t)
	write(t, root, cfgPath, "x\n")
	e, _ := s.Append("create", "c", []history.FileChange{{Path: cfgPath, After: []byte("x\n"), AfterExists: true}})
	if _, err := s.Undo(e.ID); err != nil {
		t.Fatal(err)
	}
	if root.Exists(cfgPath) {
		t.Fatal("file should be removed")
	}
}

func TestUndoRecreatesRemovedFile(t *testing.T) {
	s, root := newStore(t)
	e, _ := s.Append("rm", "r", []history.FileChange{{Path: cfgPath, Before: []byte("x\n"), BeforeExists: true}})
	if _, err := s.Undo(e.ID); err != nil {
		t.Fatal(err)
	}
	if read(t, root, cfgPath) != "x\n" {
		t.Fatal("not recreated")
	}
}

func TestUndoConflictWhenFileChangedSince(t *testing.T) {
	s, root := newStore(t)
	other := P("/home/u/.config/cairn/projects/web.toml")
	write(t, root, cfgPath, "edited later\n")
	write(t, root, other, "b\n")
	e, _ := s.Append("edit", "c", []history.FileChange{
		change("old\n", "new\n"),
		{Path: other, Before: []byte("a\n"), After: []byte("b\n"), BeforeExists: true, AfterExists: true},
	})
	_, err := s.Undo(e.ID)
	if !errors.Is(err, history.ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), cfgPath) || strings.Contains(err.Error(), other) {
		t.Fatalf("error should name only the conflicting path: %v", err)
	}
	if read(t, root, cfgPath) != "edited later\n" || read(t, root, other) != "b\n" {
		t.Fatal("nothing may be written on conflict")
	}
	if evs, _ := s.List(0); len(evs) != 1 {
		t.Fatal("no undo event on conflict")
	}
	// absence conflict
	root.Remove(cfgPath) //nolint:errcheck
	if _, err := s.Undo(e.ID); !errors.Is(err, history.ErrConflict) {
		t.Fatalf("absent file vs AfterExists: %v", err)
	}
}

func TestRestore(t *testing.T) {
	s, root := newStore(t)
	write(t, root, cfgPath, "later\n")
	e, _ := s.Append("edit", "c", []history.FileChange{change("old\n", "new\n")})
	r, err := s.Restore(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if read(t, root, cfgPath) != "new\n" {
		t.Fatal("not restored")
	}
	if r.Kind != "restore" || string(r.Files[0].Before) != "later\n" || string(r.Files[0].After) != "new\n" {
		t.Fatalf("restore event = %+v", r)
	}
	// restore of an event whose file did not exist after: removes
	e2, _ := s.Append("rm", "r", []history.FileChange{{Path: cfgPath, Before: []byte("new\n"), BeforeExists: true}})
	if _, err := s.Restore(e2.ID); err != nil {
		t.Fatal(err)
	}
	if root.Exists(cfgPath) {
		t.Fatal("should be removed")
	}
}

func TestPathsOutsideAllowedRootsRefused(t *testing.T) {
	for _, bad := range []string{
		P("/etc/passwd"),
		P("/home/u/.config/cairn/../x"),
		P("/home/u/.config/cairn-evil/x"),
		"relative/path",
	} {
		s, root := newStore(t)
		write(t, root, P("/etc/passwd"), "root\n")
		write(t, root, P("/home/u/.config/x"), "x\n")
		fc := history.FileChange{Path: bad, Before: []byte("pwn\n"), After: []byte("pwn\n"), BeforeExists: true, AfterExists: true}
		// craft the event file directly, bypassing Append
		line := `{"id":"000001","ts":"2026-01-01T00:00:00Z","kind":"edit","summary":"x","files":[{"path":` + strconv.Quote(fc.Path) +
			`,"before":"cHduCg==","after":"cHduCg==","before_exists":true,"after_exists":true}]}` + "\n"
		if err := root.WriteAtomic(s.Path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		for name, fn := range map[string]func(string) (history.Event, error){"undo": s.Undo, "restore": s.Restore} {
			_, err := fn("000001")
			if err == nil || !strings.Contains(err.Error(), "outside") {
				t.Errorf("%s %q: err = %v", name, bad, err)
			}
		}
		if got := read(t, root, P("/etc/passwd")); got != "root\n" {
			t.Errorf("%q: /etc/passwd modified: %q", bad, got)
		}
		if _, err := os.Stat(root.Path(P("/home/u/.config/x"))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if read(t, root, P("/home/u/.config/x")) != "x\n" {
			t.Errorf("%q: sibling modified", bad)
		}
	}
}

func TestOutsideRootRefusesWholeEventBeforeWriting(t *testing.T) {
	s, root := newStore(t)
	write(t, root, cfgPath, "new\n")
	line := `{"id":"000001","ts":"2026-01-01T00:00:00Z","kind":"edit","summary":"x","files":[` +
		`{"path":"` + cfgPath + `","before":"b2xkCg==","after":"bmV3Cg==","before_exists":true,"after_exists":true},` +
		`{"path":"/etc/passwd","before":"eAo=","after":"eAo=","before_exists":true,"after_exists":true}]}` + "\n"
	if err := root.WriteAtomic(s.Path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore("000001"); err == nil {
		t.Fatal("want error")
	}
	if read(t, root, cfgPath) != "new\n" {
		t.Fatal("first file written despite refusal")
	}
}

func TestNoAllowedRootsRefusesAll(t *testing.T) {
	s, root := newStore(t)
	s.AllowedRoots = nil
	write(t, root, cfgPath, "new\n")
	e, _ := s.Append("edit", "c", []history.FileChange{change("old\n", "new\n")})
	if _, err := s.Undo(e.ID); err == nil {
		t.Fatal("want refusal")
	}
}

func TestExistingHistoryModeNotChanged(t *testing.T) {
	s, root := newStore(t)
	if err := root.WriteAtomic(s.Path, nil, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("edit", "x", nil); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(root.Path(s.Path))
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 {
		t.Fatalf("mode changed: %v", st.Mode().Perm())
	}
}

func TestDiff(t *testing.T) {
	got := history.Diff(change("a\nb\nc\n", "a\nB\nc\n"))
	want := "--- " + cfgPath + "\n+++ " + cfgPath + "\n- b\n+ B\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	n := history.Diff(history.FileChange{Path: P("/p"), After: []byte("x\ny\n"), AfterExists: true})
	if n != "--- "+P("/p")+"\n+++ "+P("/p")+"\n(new file)\n+ x\n+ y\n" {
		t.Fatalf("new:\n%s", n)
	}
	r := history.Diff(history.FileChange{Path: P("/p"), Before: []byte("x\n"), BeforeExists: true})
	if r != "--- "+P("/p")+"\n+++ "+P("/p")+"\n(removed)\n- x\n" {
		t.Fatalf("removed:\n%s", r)
	}
	if same := history.Diff(change("a\n", "a\n")); same != "--- "+cfgPath+"\n+++ "+cfgPath+"\n" {
		t.Fatalf("same:\n%s", same)
	}
}

func twoFiles(t *testing.T, s history.Store, root fsx.Root) (history.Event, string, string) {
	t.Helper()
	p1 := P("/home/u/.config/cairn/projects/a.toml")
	p2 := P("/home/u/.config/cairn/projects/b.toml")
	write(t, root, p1, "a-new\n")
	write(t, root, p2, "b-new\n")
	e, err := s.Append("edit", "two", []history.FileChange{
		{Path: p1, Before: []byte("a-old\n"), After: []byte("a-new\n"), BeforeExists: true, AfterExists: true},
		{Path: p2, Before: []byte("b-old\n"), After: []byte("b-new\n"), BeforeExists: true, AfterExists: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e, p1, p2
}

func TestUndoResumableAfterPartialRevert(t *testing.T) {
	s, root := newStore(t)
	e, p1, p2 := twoFiles(t, s, root)
	write(t, root, p1, "a-old\n") // simulated crash after first file
	u, err := s.Undo(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if read(t, root, p1) != "a-old\n" || read(t, root, p2) != "b-old\n" {
		t.Fatal("not fully reverted")
	}
	if u.Kind != "undo" || len(u.Files) != 2 {
		t.Fatalf("event = %+v", u)
	}
	if string(u.Files[0].Before) != "a-new\n" {
		t.Fatalf("skipped file should record the true pre-undo state: %q", u.Files[0].Before)
	}
	// neither At nor Before -> conflict
	s2, root2 := newStore(t)
	e2, q1, _ := twoFiles(t, s2, root2)
	write(t, root2, q1, "something else\n")
	if _, err := s2.Undo(e2.ID); !errors.Is(err, history.ErrConflict) {
		t.Fatalf("err = %v", err)
	}
}

func TestUndoAlreadyApplied(t *testing.T) {
	s, root := newStore(t)
	e, _, _ := twoFiles(t, s, root)
	if _, err := s.Undo(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(e.ID); !errors.Is(err, history.ErrAlreadyApplied) {
		t.Fatalf("err = %v", err)
	}
}

func TestConcurrentUndoRecordsOneEvent(t *testing.T) {
	s, root := newStore(t)
	e, _, _ := twoFiles(t, s, root)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); _, errs[i] = s.Undo(e.ID) }()
	}
	wg.Wait()
	evs, _ := s.List(0)
	n := 0
	for _, x := range evs {
		if x.Kind == "undo" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("undo events = %d (errs %v)", n, errs)
	}
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, history.ErrAlreadyApplied) {
			t.Fatalf("unexpected %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("errs = %v", errs)
	}
}

func TestWriteFailureRollsBack(t *testing.T) {
	s, root := newStore(t)
	p1 := P("/home/u/.config/cairn/projects/a.toml")
	blocked := P("/home/u/.config/cairn/blocked")
	p2 := filepath.Join(blocked, "b.toml")
	write(t, root, p1, "a-new\n")
	write(t, root, blocked, "i am a file\n")
	e, _ := s.Append("edit", "x", []history.FileChange{
		{Path: p1, Before: []byte("a-old\n"), After: []byte("a-new\n"), BeforeExists: true, AfterExists: true},
		{Path: p2, Before: []byte("b-old\n"), BeforeExists: true},
	})
	if _, err := s.Undo(e.ID); err == nil || errors.Is(err, history.ErrConflict) {
		t.Fatalf("want write error, got %v", err)
	}
	if read(t, root, p1) != "a-new\n" {
		t.Fatal("first file not rolled back")
	}
	if evs, _ := s.List(0); len(evs) != 1 {
		t.Fatal("no event on failure")
	}
}

func TestRestoreSkipsFilesAlreadyAtAfter(t *testing.T) {
	s, root := newStore(t)
	e, p1, p2 := twoFiles(t, s, root)
	write(t, root, p2, "drift\n")
	if _, err := s.Restore(e.ID); err != nil {
		t.Fatal(err)
	}
	if read(t, root, p1) != "a-new\n" || read(t, root, p2) != "b-new\n" {
		t.Fatal("restore incomplete")
	}
}

func TestNextIDIsMaxPlusOne(t *testing.T) {
	s, root := newStore(t)
	for i := 0; i < 3; i++ {
		if _, err := s.Append("edit", "x", nil); err != nil {
			t.Fatal(err)
		}
	}
	raw := strings.SplitAfter(read(t, root, s.Path), "\n")
	if err := os.WriteFile(root.Path(s.Path), []byte(raw[0]+raw[2]), 0o600); err != nil { // drop event 2
		t.Fatal(err)
	}
	e, err := s.Append("edit", "y", nil)
	if err != nil || e.ID != "000004" {
		t.Fatalf("id = %s %v", e.ID, err)
	}
	// 000003 was max; deleting the last would reuse, which is acceptable; check no dup:
	evs, _ := s.List(0)
	seen := map[string]bool{}
	for _, x := range evs {
		if seen[x.ID] {
			t.Fatal("dup")
		}
		seen[x.ID] = true
	}
}

func TestHugeEventLine(t *testing.T) {
	s, _ := newStore(t)
	big := bytes.Repeat([]byte("x"), 2<<20)
	if _, err := s.Append("edit", "big", []history.FileChange{{Path: cfgPath, After: big, AfterExists: true}}); err != nil {
		t.Fatal(err)
	}
	e, err := s.Append("edit", "next", nil)
	if err != nil || e.ID != "000002" {
		t.Fatalf("%v %v", e.ID, err)
	}
	g, err := s.Get("000001")
	if err != nil || len(g.Files[0].After) != len(big) {
		t.Fatalf("get: %v", err)
	}
	if evs, _ := s.List(0); len(evs) != 2 {
		t.Fatalf("list = %d", len(evs))
	}
}

func TestAllowedRootEdgeCases(t *testing.T) {
	craft := func(s history.Store, root fsx.Root, path string) {
		line := `{"id":"000001","ts":"2026-01-01T00:00:00Z","kind":"edit","summary":"x","files":[{"path":` + strconv.Quote(path) +
			`,"before":"cHduCg==","after":"cHduCg==","before_exists":true,"after_exists":true}]}` + "\n"
		if err := root.WriteAtomic(s.Path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{P("/home/u/.config/cairn"), P("/home/u/.config/cairn/"), P("/home/u/.config/cairn/."), P("//etc/passwd")} {
		s, root := newStore(t)
		craft(s, root, bad)
		if _, err := s.Restore("000001"); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// duplicate slashes inside the root are cleaned and written at the clean path
	s, root := newStore(t)
	craft(s, root, P("/home/u/.config/cairn//projects//d.toml"))
	e, err := s.Restore("000001")
	if err != nil {
		t.Fatal(err)
	}
	if e.Files[0].Path != P("/home/u/.config/cairn/projects/d.toml") || read(t, root, e.Files[0].Path) != "pwn\n" {
		t.Fatalf("path not cleaned: %q", e.Files[0].Path)
	}
	// root P("/") allows everything (documented), but still not P("/") itself
	s, root = newStore(t)
	s.AllowedRoots = []string{P("/")}
	craft(s, root, P("/etc/x"))
	if _, err := s.Restore("000001"); err != nil {
		t.Fatal(err)
	}
	craft(s, root, P("/"))
	if _, err := s.Restore("000001"); err == nil {
		t.Fatal("root itself must be refused")
	}
}

func TestUndoneIDs(t *testing.T) {
	s, r := newStore(t)
	write(t, r, cfgPath, "a")
	e1, _ := s.Append("project.edit", "one", []history.FileChange{change("", "a")})
	write(t, r, cfgPath, "b")
	e2, _ := s.Append("project.edit", "two", []history.FileChange{change("a", "b")})
	if _, err := s.Undo(e2.ID); err != nil {
		t.Fatal(err)
	}
	evs, err := s.List(0)
	if err != nil {
		t.Fatal(err)
	}
	got := history.UndoneIDs(evs)
	if !got[e2.ID] || got[e1.ID] || len(got) != 1 {
		t.Fatalf("UndoneIDs = %v", got)
	}
	// A summary that only looks similar does not count.
	fake := []history.Event{{ID: "000009", Kind: "project.edit", Summary: "undo " + e1.ID + ": x"}}
	if len(history.UndoneIDs(fake)) != 0 {
		t.Fatal("non-undo event counted")
	}
}

func TestAppendRejectsUndoKind(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.Append(history.KindUndo, "undo H-1: forged", nil); err == nil {
		t.Fatal("Append accepted an undo event")
	}
	if all, err := s.List(0); err != nil || len(all) != 0 {
		t.Fatalf("history changed: %v %v", all, err)
	}
	if _, err := s.Append("project.add", "x", nil); err != nil {
		t.Fatal(err)
	}
}

// confinedStore keeps notes below /kb, a confined root: undo must never
// follow a symlink there.
func confinedStore(t *testing.T) (history.Store, fsx.Root) {
	t.Helper()
	s, root := newStore(t)
	s.AllowedRoots = append(s.AllowedRoots, P("/kb"))
	s.Confined = []string{P("/kb")}
	return s, root
}

func TestUndoConfinedRefusesSymlink(t *testing.T) {
	for _, tc := range []struct {
		name string
		swap func(t *testing.T, root fsx.Root, outside string)
	}{
		{"file", func(t *testing.T, root fsx.Root, outside string) {
			if err := os.Remove(root.Path(P("/kb/a/n.md"))); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(outside, "n.md"), root.Path(P("/kb/a/n.md"))); err != nil {
				t.Fatal(err)
			}
		}},
		{"dir", func(t *testing.T, root fsx.Root, outside string) {
			if err := os.RemoveAll(root.Path(P("/kb/a"))); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, root.Path(P("/kb/a"))); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, root := confinedStore(t)
			write(t, root, P("/kb/a/n.md"), "after\n")
			e, err := s.Append("knowledge.edit", "edit a/n.md", []history.FileChange{{
				Path: P("/kb/a/n.md"), Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}})
			if err != nil {
				t.Fatal(err)
			}
			outside := t.TempDir()
			// The outside file holds the event's After bytes, so an undo that
			// followed the symlink would see a clean state and overwrite it.
			if err := os.WriteFile(filepath.Join(outside, "n.md"), []byte("after\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			tc.swap(t, root, outside)
			if _, err := s.Undo(e.ID); err == nil {
				t.Fatal("undo through a symlink succeeded")
			}
			if b, _ := os.ReadFile(filepath.Join(outside, "n.md")); string(b) != "after\n" {
				t.Fatalf("symlink target changed: %q", b)
			}
			if _, err := s.Restore(e.ID); err == nil {
				t.Fatal("restore through a symlink succeeded")
			}
		})
	}
}

func TestUndoConfinedRestoresRemovedFile(t *testing.T) {
	s, root := confinedStore(t)
	if err := root.MkdirAll(P("/kb"), 0o700); err != nil {
		t.Fatal(err)
	}
	e, err := s.Append("knowledge.rm", "remove a/n.md", []history.FileChange{{
		Path: P("/kb/a/n.md"), Before: []byte("note\n"), BeforeExists: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(e.ID); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, P("/kb/a/n.md")); got != "note\n" {
		t.Fatalf("got %q", got)
	}
	u, err := s.List(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(u[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat(P("/kb/a/n.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("undo of the undo left the file: %v", err)
	}
}

// An unmounted or moved vault: undo must not recreate the root and put the
// note under the bare mountpoint.
func TestUndoConfinedRootMissingRefused(t *testing.T) {
	s, root := confinedStore(t)
	e, err := s.Append("knowledge.rm", "remove a/n.md", []history.FileChange{{
		Path: P("/kb/a/n.md"), Before: []byte("note\n"), BeforeExists: true}})
	if err != nil {
		t.Fatal(err)
	}
	for name, op := range map[string]func(string) (history.Event, error){"undo": s.Undo, "restore": s.Restore} {
		_, err := op(e.ID)
		if !errors.Is(err, history.ErrRootMissing) || !strings.Contains(err.Error(), filepath.FromSlash("/kb")) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := root.Stat(P("/kb")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("root recreated: %v", err)
	}
}

// Undo and restore take the writers' lock first (the knowledge write lock in
// the CLI); a busy lock writes nothing.
func TestUndoTakesWriterLock(t *testing.T) {
	s, root := confinedStore(t)
	write(t, root, P("/kb/n.md"), "after\n")
	e, err := s.Append("knowledge.edit", "edit n.md", []history.FileChange{{
		Path: P("/kb/n.md"), Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}})
	if err != nil {
		t.Fatal(err)
	}
	busy := errors.New("busy")
	s.Lock = func() (func(), error) { return nil, busy }
	for name, op := range map[string]func(string) (history.Event, error){"undo": s.Undo, "restore": s.Restore} {
		if _, err := op(e.ID); !errors.Is(err, busy) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if got := read(t, root, P("/kb/n.md")); got != "after\n" {
		t.Fatalf("written while locked: %q", got)
	}
	held, released := 0, 0
	s.Lock = func() (func(), error) { held++; return func() { released++ }, nil }
	if _, err := s.Undo(e.ID); err != nil {
		t.Fatal(err)
	}
	if held != 1 || released != 1 || read(t, root, P("/kb/n.md")) != "before\n" {
		t.Fatalf("held %d released %d", held, released)
	}
}

func TestAppendOpsRoundTrip(t *testing.T) {
	s, root := newStore(t)
	ops := json.RawMessage(`[{"target":"/kb/s.json","key":"mcpServers.x","before":"","after":"ab12"}]`)
	e, err := s.AppendOps("config.apply", "apply 1 item", []history.FileChange{change("a\n", "b\n")}, ops)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(e.ID)
	if err != nil || !bytes.Equal(got.Ops, ops) || got.Kind != "config.apply" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := s.AppendOps(history.KindUndo, "undo 1: x", nil, ops); err == nil {
		t.Fatal("AppendOps wrote an undo event")
	}
	// An event without ops has no "ops" key at all (old readers, old files).
	plain, err := s.Append("project.add", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(plain.ID); got.Ops != nil {
		t.Fatalf("ops %q", got.Ops)
	}
	if b := read(t, root, s.Path); strings.Count(b, `"ops"`) != 1 {
		t.Fatalf("ops keys in file:\n%s", b)
	}
	// A line written before Ops existed still decodes.
	old := `{"id":"000009","ts":"2026-01-01T00:00:00Z","kind":"edit","summary":"old","files":[]}` + "\n"
	f, err := os.OpenFile(root.Path(s.Path), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(old)
	_ = f.Close()
	if got, err := s.Get("000009"); err != nil || got.Ops != nil || got.Summary != "old" {
		t.Fatalf("%+v %v", got, err)
	}
}

// hookStore: two config files below the confined base /cfg, with an event
// that changed both.
func hookStore(t *testing.T) (history.Store, fsx.Root, history.Event) {
	t.Helper()
	s, root := newStore(t)
	s.AllowedRoots = append(s.AllowedRoots, P("/cfg"))
	s.Confined = []string{P("/cfg")}
	write(t, root, P("/cfg/a.json"), "a-after\n")
	write(t, root, P("/cfg/b.json"), "b-after\n")
	e, err := s.AppendOps("config.apply", "apply 2 items", []history.FileChange{
		{Path: P("/cfg/a.json"), Before: []byte("a-before\n"), After: []byte("a-after\n"), BeforeExists: true, AfterExists: true},
		{Path: P("/cfg/b.json"), Before: []byte("b-before\n"), After: []byte("b-after\n"), BeforeExists: true, AfterExists: true},
	}, json.RawMessage(`[{"key":"a"},{"key":"b"}]`))
	if err != nil {
		t.Fatal(err)
	}
	return s, root, e
}

// A config.* undo is the hook's plan: it undoes one entry and reports the
// other as a conflict; the rest is written, the undo event recorded with the
// hook's ops, and a PartialError names the conflict.
func TestUndoHookPerEntry(t *testing.T) {
	s, root, e := hookStore(t)
	write(t, root, P("/cfg/b.json"), "b-hand-edit\n")
	called := 0
	s.UndoHooks = map[string]history.UndoHook{"config.": func(got history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		called++
		if got.ID != e.ID || string(got.Ops) != string(e.Ops) {
			t.Errorf("hook got %+v", got)
		}
		a, ok, err := cur(P("/cfg/a.json"))
		if err != nil || !ok || string(a) != "a-after\n" {
			t.Errorf("cur a: %q %v %v", a, ok, err)
		}
		if _, _, err := cur(P("/etc/passwd")); err == nil {
			t.Error("cur read outside the allowed roots")
		}
		return history.UndoPlan{
			Files:     []history.FileChange{{Path: P("/cfg/a.json"), Before: a, After: []byte("a-before\n"), BeforeExists: true, AfterExists: true}},
			Ops:       json.RawMessage(`[{"key":"a","undo":true}]`),
			Conflicts: []string{P("/cfg/b.json mcpServers.b")},
		}, nil
	}}
	u, err := s.Undo(e.ID)
	var pe *history.PartialError
	if !errors.As(err, &pe) || !errors.Is(err, history.ErrConflict) {
		t.Fatalf("err %v", err)
	}
	if len(pe.Conflicts) != 1 || pe.Conflicts[0] != P("/cfg/b.json mcpServers.b") ||
		!strings.HasSuffix(err.Error(), "run cairn history restore <id> to put a target back") {
		t.Fatalf("partial %+v: %v", pe, err)
	}
	if called != 1 || read(t, root, P("/cfg/a.json")) != "a-before\n" || read(t, root, P("/cfg/b.json")) != "b-hand-edit\n" {
		t.Fatalf("files a=%q b=%q", read(t, root, P("/cfg/a.json")), read(t, root, P("/cfg/b.json")))
	}
	if u.Kind != history.KindUndo || string(u.Ops) != `[{"key":"a","undo":true}]` || len(u.Files) != 1 {
		t.Fatalf("undo event %+v", u)
	}
	all, _ := s.List(0)
	if all[0].ID != u.ID || !history.UndoneIDs(all)[e.ID] {
		t.Fatalf("undo event not recorded: %+v", all[0])
	}
}

// The hook's plan still goes through the path guard and compare-and-swap:
// a path outside the roots refuses the whole undo, and a file that changed
// after the hook read it is a conflict, not overwritten.
func TestUndoHookPlanGuarded(t *testing.T) {
	s, root, e := hookStore(t)
	s.UndoHooks = map[string]history.UndoHook{"config.": func(history.Event, func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		return history.UndoPlan{Files: []history.FileChange{
			{Path: P("/cfg/a.json"), Before: []byte("a-after\n"), After: []byte("x\n"), BeforeExists: true, AfterExists: true},
			{Path: P("/etc/x"), After: []byte("x\n"), AfterExists: true},
		}}, nil
	}}
	if _, err := s.Undo(e.ID); err == nil || !strings.Contains(err.Error(), "outside the allowed roots") {
		t.Fatalf("err %v", err)
	}
	if read(t, root, P("/cfg/a.json")) != "a-after\n" {
		t.Fatal("written despite a refused path")
	}
	s.UndoHooks["config."] = func(history.Event, func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		return history.UndoPlan{Files: []history.FileChange{
			{Path: P("/cfg/a.json"), Before: []byte("stale\n"), After: []byte("x\n"), BeforeExists: true, AfterExists: true},
			{Path: P("/cfg/b.json"), Before: []byte("b-after\n"), After: []byte("b-before\n"), BeforeExists: true, AfterExists: true},
		}}, nil
	}
	_, err := s.Undo(e.ID)
	var pe *history.PartialError
	if !errors.As(err, &pe) || len(pe.Conflicts) != 1 || pe.Conflicts[0] != P("/cfg/a.json") {
		t.Fatalf("err %v", err)
	}
	if read(t, root, P("/cfg/a.json")) != "a-after\n" || read(t, root, P("/cfg/b.json")) != "b-before\n" {
		t.Fatal("CAS not honoured")
	}
	// Everything a conflict: nothing written, no undo event, plain ErrConflict.
	s2, root2, e2 := hookStore(t)
	s2.UndoHooks = map[string]history.UndoHook{"config.": func(history.Event, func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		return history.UndoPlan{Conflicts: []string{P("/cfg/a.json")}}, nil
	}}
	_, err = s2.Undo(e2.ID)
	if !errors.Is(err, history.ErrConflict) || errors.As(err, &pe) {
		t.Fatalf("err %v", err)
	}
	if all, _ := s2.List(0); len(all) != 1 || read(t, root2, P("/cfg/a.json")) != "a-after\n" {
		t.Fatalf("recorded %d events", len(all))
	}
	// A hook error writes nothing.
	boom := errors.New("boom")
	s2.UndoHooks["config."] = func(history.Event, func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		return history.UndoPlan{}, boom
	}
	if _, err := s2.Undo(e2.ID); !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
}

// Native runs after the file writes; nothing to do on an undone event is
// ErrAlreadyApplied.
func TestUndoHookNativeAndAlreadyApplied(t *testing.T) {
	s, root, e := hookStore(t)
	var order []string
	s.UndoHooks = map[string]history.UndoHook{"config.": func(_ history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		a, _, _ := cur(P("/cfg/a.json"))
		if string(a) != "a-after\n" {
			return history.UndoPlan{}, nil
		}
		return history.UndoPlan{
			Files:  []history.FileChange{{Path: P("/cfg/a.json"), Before: a, After: []byte("a-before\n"), BeforeExists: true, AfterExists: true}},
			Native: func() error { order = append(order, "native:"+read(t, root, P("/cfg/a.json"))); return nil },
		}, nil
	}}
	if _, err := s.Undo(e.ID); err != nil {
		t.Fatal(err)
	}
	if len(order) != 1 || order[0] != "native:a-before\n" {
		t.Fatalf("native ran %v", order)
	}
	if _, err := s.Undo(e.ID); !errors.Is(err, history.ErrAlreadyApplied) {
		t.Fatalf("err %v", err)
	}
}

// Review Focus 5: a confined tool base removed before undo is refused with
// ErrRootMissing and never recreated, whether or not the hook reads it.
func TestConfigUndoRefusesMissingBase(t *testing.T) {
	for _, reads := range []bool{true, false} {
		s, root, e := hookStore(t)
		s.UndoHooks = map[string]history.UndoHook{"config.": func(_ history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
			if reads {
				if _, _, err := cur(P("/cfg/a.json")); err != nil {
					return history.UndoPlan{}, err
				}
			}
			return history.UndoPlan{Files: []history.FileChange{
				{Path: P("/cfg/a.json"), Before: []byte("a-after\n"), After: []byte("a-before\n"), BeforeExists: true, AfterExists: true},
				{Path: P("/cfg/new.json"), After: []byte("n\n"), AfterExists: true},
				{Path: P("/cfg/b.json"), Before: []byte("b-after\n"), BeforeExists: true},
			}}, nil
		}}
		if err := os.RemoveAll(root.Path(P("/cfg"))); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Undo(e.ID); !errors.Is(err, history.ErrRootMissing) || !strings.Contains(err.Error(), filepath.FromSlash("/cfg")) {
			t.Fatalf("reads=%v: %v", reads, err)
		}
		if _, err := root.Stat(P("/cfg")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("base recreated: %v", err)
		}
		if all, _ := s.List(0); len(all) != 1 {
			t.Fatal("undo event recorded")
		}
	}
}

// Kinds without a hook (knowledge, workspace, agents) keep whole-file undo
// even when a config. hook is registered.
func TestUndoHookNoHookKindsUnchanged(t *testing.T) {
	s, root := confinedStore(t)
	s.UndoHooks = map[string]history.UndoHook{"config.": func(history.Event, func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		t.Error("hook called for a non-config event")
		return history.UndoPlan{}, nil
	}}
	write(t, root, P("/kb/n.md"), "after\n")
	write(t, root, cfgPath, "b\n")
	kn, err := s.Append("knowledge.edit", "edit n.md", []history.FileChange{{
		Path: P("/kb/n.md"), Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.Append("project.edit", "edit demo", []history.FileChange{change("a\n", "b\n")})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{kn.ID, ws.ID} {
		u, err := s.Undo(id)
		if err != nil || u.Ops != nil || len(u.Files) != 1 {
			t.Fatalf("%s: %+v %v", id, u, err)
		}
	}
	if read(t, root, P("/kb/n.md")) != "before\n" || read(t, root, cfgPath) != "a\n" {
		t.Fatal("not reverted whole-file")
	}
	// Whole-file conflicts are still all-or-nothing ErrConflict, not partial.
	write(t, root, cfgPath, "hand\n")
	redo, _ := s.Append("project.edit", "edit demo", []history.FileChange{change("hand\n", "c\n")})
	write(t, root, cfgPath, "other\n")
	_, err = s.Undo(redo.ID)
	var pe *history.PartialError
	if !errors.Is(err, history.ErrConflict) || errors.As(err, &pe) {
		t.Fatalf("err %v", err)
	}
}

// kindStore allows /cfg and /repo only for config.* events (and undo or
// restore events that reverted one), through KindRoots.
func kindStore(t *testing.T) (history.Store, fsx.Root, *int) {
	t.Helper()
	s, root := newStore(t)
	calls := 0
	s.KindRoots = map[string]history.RootsFunc{"config.": func() ([]string, error) {
		calls++
		return []string{P("/cfg"), P("/repo")}, nil
	}}
	return s, root, &calls
}

// Review fix 2: tool bases are allowed for config.* kinds only; a project,
// knowledge or task event naming a path there is refused (undo and
// restore), and a .git component below a kind root is refused even for a
// config event. Undo of the undo of a config event keeps the bases.
func TestKindRootsScopedToConfigKinds(t *testing.T) {
	s, root, calls := kindStore(t)
	write(t, root, P("/cfg/a.json"), "after\n")
	fc := history.FileChange{Path: P("/cfg/a.json"), Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}
	for _, kind := range []string{"project.edit", "knowledge.edit", "task.new"} {
		e, err := s.Append(kind, "x", []history.FileChange{fc})
		if err != nil {
			t.Fatal(err)
		}
		for name, op := range map[string]func(string) (history.Event, error){"undo": s.Undo, "restore": s.Restore} {
			if _, err := op(e.ID); err == nil || !strings.Contains(err.Error(), "outside the allowed roots") {
				t.Fatalf("%s %s: %v", kind, name, err)
			}
		}
	}
	if *calls != 0 {
		t.Fatalf("kind roots loaded for non-config kinds: %d", *calls)
	}
	if read(t, root, P("/cfg/a.json")) != "after\n" {
		t.Fatal("written by a non-config event")
	}
	for _, p := range []string{P("/repo/.git/hooks/pre-commit"), P("/repo/.git/config"), P("/repo/sub/.git/x"), P("/cfg/.git/config")} {
		e, err := s.AppendOps("config.apply", "x", []history.FileChange{{Path: p, After: []byte("evil\n"), AfterExists: true}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for name, op := range map[string]func(string) (history.Event, error){"undo": s.Undo, "restore": s.Restore} {
			if _, err := op(e.ID); err == nil || !strings.Contains(err.Error(), ".git") {
				t.Fatalf("%s %s: %v", p, name, err)
			}
		}
		if _, err := root.Stat(p); err == nil {
			t.Fatalf("%s written", p)
		}
	}
	e, err := s.AppendOps("config.apply", "apply", []history.FileChange{fc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.Undo(e.ID)
	if err != nil || read(t, root, P("/cfg/a.json")) != "before\n" {
		t.Fatalf("config undo: %v", err)
	}
	if _, err := s.Undo(u.ID); err != nil || read(t, root, P("/cfg/a.json")) != "after\n" {
		t.Fatalf("undo of the undo: %v", err)
	}
	r, err := s.Restore(e.ID)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, err := s.Undo(r.ID); err != nil {
		t.Fatalf("undo of the restore: %v", err)
	}
	if *calls == 0 {
		t.Fatal("kind roots never loaded")
	}
}

// Review fix 6: why a kind root is missing is said in the refusal.
func TestKindRootsHintInRefusal(t *testing.T) {
	s, root := newStore(t)
	s.KindRoots = map[string]history.RootsFunc{"config.": func() ([]string, error) {
		return nil, errors.New("claude descriptor: unknown key")
	}}
	e, err := s.AppendOps("config.apply", "x", []history.FileChange{{Path: P("/cfg/a.json"), After: []byte("x"), AfterExists: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = root
	_, err = s.Undo(e.ID)
	if err == nil || !strings.Contains(err.Error(), "outside the allowed roots") || !strings.Contains(err.Error(), "claude descriptor: unknown key") {
		t.Fatalf("err %v", err)
	}
}

// Review fix 5: a missing tool base gets the generic message; knowledge
// roots keep the vault wording.
func TestRootMissingWording(t *testing.T) {
	s, _, _ := kindStore(t)
	e, err := s.AppendOps("config.apply", "x", []history.FileChange{{Path: P("/cfg/a.json"), Before: []byte("b"), BeforeExists: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Undo(e.ID)
	if !errors.Is(err, history.ErrRootMissing) || !strings.Contains(err.Error(), "base directory ") ||
		!strings.Contains(err.Error(), "does not exist; is the volume mounted?") || strings.Contains(err.Error(), "vault") {
		t.Fatalf("err %v", err)
	}
	ks, _ := confinedStore(t)
	ke, _ := ks.Append("knowledge.rm", "x", []history.FileChange{{Path: P("/kb/n.md"), Before: []byte("b"), BeforeExists: true}})
	if _, err := ks.Undo(ke.ID); !errors.Is(err, history.ErrRootMissing) || !strings.Contains(err.Error(), "vault") {
		t.Fatalf("knowledge err %v", err)
	}
}

// Review fix 1: a failed Native step is a *NativeError naming the recorded
// undo event, and is found next to a PartialError.
func TestUndoHookNativeErrorReported(t *testing.T) {
	for _, withConflict := range []bool{false, true} {
		s, root, e := hookStore(t)
		boom := errors.New("native remove failed")
		s.UndoHooks = map[string]history.UndoHook{"config.": func(_ history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
			a, _, _ := cur(P("/cfg/a.json"))
			p := history.UndoPlan{
				Files:  []history.FileChange{{Path: P("/cfg/a.json"), Before: a, After: []byte("a-before\n"), BeforeExists: true, AfterExists: true}},
				Native: func() error { return boom },
			}
			if withConflict {
				p.Conflicts = []string{P("/cfg/b.json")}
			}
			return p, nil
		}}
		u, err := s.Undo(e.ID)
		var ne *history.NativeError
		if !errors.As(err, &ne) || !errors.Is(err, boom) || ne.ID != e.ID || u.ID == "" {
			t.Fatalf("conflict=%v: %v %+v", withConflict, err, u)
		}
		var pe *history.PartialError
		if errors.As(err, &pe) != withConflict {
			t.Fatalf("conflict=%v: partial %v", withConflict, err)
		}
		if read(t, root, P("/cfg/a.json")) != "a-before\n" {
			t.Fatal("files not undone")
		}
	}
}

// Review fix 4: an already undone event is not undone again: its hook's
// Native step does not run and no second undo event is recorded.
func TestUndoHookAlreadyUndoneRunsNothing(t *testing.T) {
	s, root, e := hookStore(t)
	natives := 0
	s.UndoHooks = map[string]history.UndoHook{"config.": func(_ history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		a, _, _ := cur(P("/cfg/a.json"))
		p := history.UndoPlan{Native: func() error { natives++; return nil }}
		if string(a) == "a-after\n" {
			p.Files = []history.FileChange{{Path: P("/cfg/a.json"), Before: a, After: []byte("a-before\n"), BeforeExists: true, AfterExists: true}}
		}
		return p, nil
	}}
	if _, err := s.Undo(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(e.ID); !errors.Is(err, history.ErrAlreadyApplied) {
		t.Fatalf("err %v", err)
	}
	all, _ := s.List(0)
	if natives != 1 || len(all) != 2 || read(t, root, P("/cfg/a.json")) != "a-before\n" {
		t.Fatalf("natives %d events %d", natives, len(all))
	}
}

// Review fix 7: a changed line whose secret is masked is still shown, with
// a marker, never dropped because both sides redact alike.
func TestRedactedDiffKeepsChangedSecretLines(t *testing.T) {
	tok1 := "gh" + "p_" + strings.Repeat("Ab1", 12)
	tok2 := "gh" + "p_" + strings.Repeat("Cd2", 12)
	c := history.FileChange{Path: P("/cfg/s.json"), BeforeExists: true, AfterExists: true,
		Before: []byte("a\ntoken " + tok1 + "\nz\n"), After: []byte("a\ntoken " + tok2 + "\nz\n")}
	red := func(s string) string { return strings.NewReplacer(tok1, "[redacted]", tok2, "[redacted]").Replace(s) }
	d := history.RedactedDiff(c, red)
	if strings.Contains(d, tok1) || strings.Contains(d, tok2) ||
		!strings.Contains(d, "- [line 2 redacted] token [redacted]\n") || !strings.Contains(d, "+ [line 2 redacted] token [redacted]\n") {
		t.Fatalf("diff:\n%s", d)
	}
	// A redaction spanning lines changes the line count: the diff falls back
	// to the redacted texts and says that masked lines changed.
	block := regexp.MustCompile(`token \S+\ny\n`)
	c.Before, c.After = []byte("a\ntoken x\ny\nz\n"), []byte("a\ntoken w\ny\nz\n")
	d = history.RedactedDiff(c, func(s string) string { return block.ReplaceAllString(s, "[redacted]\n") })
	if !strings.Contains(d, "[changed lines redacted]") || strings.Contains(d, "token") {
		t.Fatalf("fallback diff:\n%s", d)
	}
	// Plain lines are unchanged from Diff.
	plain := history.FileChange{Path: P("/p"), BeforeExists: true, AfterExists: true, Before: []byte("a\nb\n"), After: []byte("a\nc\n")}
	if history.RedactedDiff(plain, func(s string) string { return s }) != history.Diff(plain) {
		t.Fatal("identity redaction changed the diff")
	}
}

// KindGuards re-check every path of a config.* event (and of an undo or
// restore of one) for Undo and Restore, after the root checks; they are
// loaded only then, and a refused path writes nothing.
func TestKindGuardsRefuseForUndoAndRestore(t *testing.T) {
	s, root, _ := kindStore(t)
	loads := 0
	s.KindGuards = map[string]history.GuardFunc{"config.": func() func(string) error {
		loads++
		return func(p string) error {
			if p != P("/cfg/ok.json") {
				return errors.New("no enabled target produces it")
			}
			return nil
		}
	}}
	write(t, root, P("/cfg/a.json"), "after\n")
	write(t, root, P("/cfg/ok.json"), "after\n")
	fc := func(p string) history.FileChange {
		return history.FileChange{Path: p, Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}
	}
	if _, err := s.Append("project.edit", "x", nil); err != nil || loads != 0 {
		t.Fatalf("append loaded guards: %d %v", loads, err)
	}
	bad, err := s.AppendOps("config.apply", "x", []history.FileChange{fc(P("/cfg/ok.json")), fc(P("/cfg/a.json"))}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, op := range map[string]func(string) (history.Event, error){"undo": s.Undo, "restore": s.Restore} {
		if _, err := op(bad.ID); err == nil || !strings.Contains(err.Error(), "no enabled target produces it") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if read(t, root, P("/cfg/ok.json")) != "after\n" || read(t, root, P("/cfg/a.json")) != "after\n" {
		t.Fatal("written although a path was refused")
	}
	good, err := s.AppendOps("config.apply", "x", []history.FileChange{fc(P("/cfg/ok.json"))}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Undo(good.ID); err != nil || read(t, root, P("/cfg/ok.json")) != "before\n" {
		t.Fatalf("undo: %v", err)
	}
	if loads == 0 {
		t.Fatal("guards never loaded")
	}
}

// RestoreChecks refuse the restore of a whole event of their kind before
// anything is written; other kinds are not asked.
func TestRestoreChecksRefuse(t *testing.T) {
	s, root, _ := kindStore(t)
	asked := 0
	s.RestoreChecks = map[string]func(history.Event) error{"config.": func(history.Event) error {
		asked++
		return errors.New("recorded without ops")
	}}
	write(t, root, P("/cfg/a.json"), "before\n")
	ev, err := s.AppendOps("config.apply", "x", []history.FileChange{{Path: P("/cfg/a.json"), Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(ev.ID); err == nil || !strings.Contains(err.Error(), "without ops") || asked != 1 {
		t.Fatalf("restore: %v asked %d", err, asked)
	}
	if read(t, root, P("/cfg/a.json")) != "before\n" {
		t.Fatal("written")
	}
}

func TestOriginRecordedOnAppendAndUndo(t *testing.T) {
	s, root := newStore(t)
	s.Origin = "web"
	write(t, root, cfgPath, "b\n")
	e, err := s.Append("edit", "first", []history.FileChange{change("a\n", "b\n")})
	if err != nil || e.Origin != "web" {
		t.Fatalf("append: %+v %v", e, err)
	}
	s.Origin = "tui"
	u, err := s.Undo(e.ID)
	if err != nil || u.Origin != "tui" {
		t.Fatalf("undo: %+v %v", u, err)
	}
	r, err := s.Restore(e.ID)
	if err != nil || r.Origin != "tui" {
		t.Fatalf("restore: %+v %v", r, err)
	}
	evs, err := s.List(0)
	if err != nil || len(evs) != 3 {
		t.Fatalf("list %v %v", evs, err)
	}
	if evs[0].Origin != "tui" || evs[1].Origin != "tui" || evs[2].Origin != "web" {
		t.Fatalf("origins read back: %q %q %q", evs[0].Origin, evs[1].Origin, evs[2].Origin)
	}
	s.Origin = ""
	plain, err := s.Append("edit", "plain", nil)
	if err != nil || plain.Origin != "" {
		t.Fatalf("plain: %+v %v", plain, err)
	}
	b, _ := json.Marshal(plain)
	if bytes.Contains(b, []byte(`"origin"`)) {
		t.Fatalf("an event without origin encodes the key: %s", b)
	}
}

func TestOldEventsRoundTripWithoutOrigin(t *testing.T) {
	old := `{"id":"000001","ts":"2026-11-02T09:30:00Z","kind":"edit","summary":"s","files":[{"path":"/p","before":"YQo=","after":"Ygo=","before_exists":true,"after_exists":true}]}`
	var e history.Event
	if err := json.Unmarshal([]byte(old), &e); err != nil {
		t.Fatal(err)
	}
	if e.Origin != "" {
		t.Fatalf("origin %q", e.Origin)
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != old {
		t.Fatalf("re-encoded differently:\n%s\n%s", b, old)
	}
}

func TestNotifyOnEveryAppend(t *testing.T) {
	s, root := newStore(t)
	var got []string
	s.Notify = func(e history.Event) { got = append(got, e.Kind+" "+e.ID) }
	write(t, root, cfgPath, "new\n")
	e, _ := s.Append("edit", "change", []history.FileChange{change("old\n", "new\n")})
	if _, err := s.Undo(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(e.ID); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "edit 000001,undo 000002,restore 000003" {
		t.Fatalf("notified %q", got)
	}
}

// TestDamagedNewestLine: a truncated newest line is reported, its id is
// never reused, and the next write moves it aside, leaving a damaged event
// that cannot be undone.
func TestDamagedNewestLine(t *testing.T) {
	s, root := newStore(t)
	if _, err := s.Append("edit", "first", nil); err != nil {
		t.Fatal(err)
	}
	e2, err := s.Append("edit", "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	full := read(t, root, s.Path)
	// Truncate the second line in the middle (after its id).
	cut := strings.Index(full, `"id":"000002"`) + len(`"id":"000002"`) + 5
	write(t, root, s.Path, full[:cut])
	d, err := s.Damaged()
	if err != nil || len(d.Lines) != 1 || d.Lines[0] != 2 || !d.Newest {
		t.Fatalf("damage %+v %v", d, err)
	}
	e3, err := s.Append("edit", "third", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e3.ID != "000003" {
		t.Fatalf("the damaged id %s was reused: %s", e2.ID, e3.ID)
	}
	if kept := read(t, root, s.DamagedPath()); !strings.Contains(kept, `"id":"000002"`) {
		t.Fatalf("damaged line not kept: %q", kept)
	}
	evs, err := s.List(0)
	if err != nil || len(evs) != 3 || evs[1].Kind != history.KindDamaged || evs[1].ID != "000002" {
		t.Fatalf("events %+v %v", evs, err)
	}
	if d, _ := s.Damaged(); len(d.Lines) != 0 || d.Marked != 1 || d.Newest {
		t.Fatalf("after the move: %+v", d)
	}
	if _, err := s.Undo("000002"); !errors.Is(err, history.ErrDamaged) {
		t.Fatalf("undo of a damaged event: %v", err)
	}
}

// TestDamagedLineWithTakenID: a damaged line whose readable id a valid
// event already has gets a fresh id on its damaged event, so ids stay unique.
func TestDamagedLineWithTakenID(t *testing.T) {
	s, root := newStore(t)
	if _, err := s.Append("edit", "first", nil); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(root.Path(s.Path), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"id":"000001","ts":"2026-` + "\n")
	_ = f.Close()
	e, err := s.Append("edit", "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := s.List(0)
	if err != nil || len(evs) != 3 {
		t.Fatalf("events %+v %v", evs, err)
	}
	seen := map[string]bool{}
	for _, ev := range evs {
		if seen[ev.ID] {
			t.Fatalf("duplicate id %s in %+v", ev.ID, evs)
		}
		seen[ev.ID] = true
	}
	if d := evs[1]; d.Kind != history.KindDamaged || d.ID != "000002" || !strings.Contains(d.Summary, "had id 000001") {
		t.Fatalf("damaged event %+v", d)
	}
	if e.ID != "000003" {
		t.Fatalf("next id %s", e.ID)
	}
}

// TestRepairFailureStillAppends: when the damaged lines cannot be moved
// aside the record is still written and the lines stay for the next write.
func TestRepairFailureStillAppends(t *testing.T) {
	s, root := newStore(t)
	if _, err := s.Append("edit", "first", nil); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(root.Path(s.Path), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"id":"000002","ts":"2026-` + "\n")
	_ = f.Close()
	// A directory where the damaged file goes makes the move fail.
	if err := os.Mkdir(root.Path(s.DamagedPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	e, err := s.Append("edit", "second", nil)
	if err != nil || e.ID != "000003" {
		t.Fatalf("append %+v %v", e, err)
	}
	if d, _ := s.Damaged(); len(d.Lines) != 1 {
		t.Fatalf("damage %+v", d)
	}
	if err := os.Remove(root.Path(s.DamagedPath())); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append("edit", "third", nil); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.Damaged(); len(d.Lines) != 0 || d.Marked != 1 {
		t.Fatalf("after the retry %+v", d)
	}
}

func TestUndoWritesPrivateRootsOwnerOnly(t *testing.T) {
	s, root := newStore(t)
	p := P("/home/u/.config/cairn/board/api.json")
	s.Private = []string{P("/home/u/.config/cairn/board")}
	if err := root.WriteAtomic(p, []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, _ := s.Append("board.task", "edit", []history.FileChange{{Path: p, Before: []byte("old\n"), After: []byte("new\n"), BeforeExists: true, AfterExists: true}})
	if _, err := s.Undo(e.ID); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(root.Path(p))
	if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 || read(t, root, p) != "old\n" {
		t.Fatalf("after undo: %v %v", st.Mode().Perm(), err)
	}
}
