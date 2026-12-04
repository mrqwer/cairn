package knowledge

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/history"
)

var fixedNow = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// writeStore is a store with a fixed clock and a history store that may
// undo below the knowledge root (confined, as the CLI wires it).
func writeStore(t *testing.T, projects ...Project) (Store, history.Store) {
	t.Helper()
	s, _ := newStore(t)
	s.Projects = projects
	s.Now = func() time.Time { return fixedNow }
	h := history.Store{
		Root:         fsx.Root{Dir: "/"},
		Path:         filepath.Join(filepath.Dir(s.LockPath), "..", "history.jsonl"),
		AllowedRoots: []string{s.Root.Path},
		Confined:     []string{s.Root.Path},
	}
	h.Path = filepath.Clean(h.Path)
	return s, h
}

func prep(t *testing.T, s Store, c Change) Edit {
	t.Helper()
	e, err := s.Prepare(context.Background(), c)
	if err != nil {
		t.Fatalf("prepare %s: %v", c.Verb, err)
	}
	return e
}

func apply(t *testing.T, s Store, h history.Store, e Edit) history.Event {
	t.Helper()
	ev, err := s.Apply(context.Background(), e, h)
	if err != nil {
		t.Fatalf("apply %s: %v", e.Verb, err)
	}
	return ev
}

func readNote(t *testing.T, s Store, ref string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.Root.Resolved, ref))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func events(t *testing.T, h history.Store) []history.Event {
	t.Helper()
	evs, err := h.List(0)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

// addManaged writes a managed note through Prepare/Apply and returns its ref.
func addManaged(t *testing.T, s Store, h history.Store, title string) string {
	t.Helper()
	e := prep(t, s, Change{Verb: VerbAdd, Title: title, Body: "Body of " + title + ".\n"})
	apply(t, s, h, e)
	return e.Ref
}

func TestPrepareAddManagedNote(t *testing.T) {
	s, _ := writeStore(t)
	e := prep(t, s, Change{Verb: VerbAdd, Title: "Pool size: 20", Type: TypeDecision, Tags: []string{"db", "pool"},
		Conversations: []string{"01JDQ7C9AAAAAAAAAAAAAAAAAA"}, Body: "Context.\n"})
	if e.Ref != "notes/pool-size-20.md" || e.BeforeExists || !e.AfterExists {
		t.Fatalf("edit %+v", e)
	}
	n := ParseNote(e.Ref, e.After, FileMeta{}, nil)
	if !n.Managed || n.ID == nil || !ValidNoteID(*n.ID) || n.Title != "Pool size: 20" || n.Type != TypeDecision ||
		strings.Join(n.Tags, ",") != "db,pool" || len(n.Conversations) != 1 || n.Body != "Context.\n" {
		t.Fatalf("note %+v\n%s", n, e.After)
	}
	fm := ParseFrontmatter(e.After)
	if v, _ := fm.Get("created"); v.Scalar != "2026-12-04T10:00:00Z" {
		t.Fatalf("created %q\n%s", v.Scalar, e.After)
	}
	if !strings.HasPrefix(string(e.After), "---\ncairn: 1\nid: ") {
		t.Fatalf("key order:\n%s", e.After)
	}
}

func TestPrepareAddPathCollision(t *testing.T) {
	s, h := writeStore(t)
	refs := []string{addManaged(t, s, h, "Pool size"), addManaged(t, s, h, "Pool size"), addManaged(t, s, h, "Pool size")}
	if strings.Join(refs, " ") != "notes/pool-size.md notes/pool-size-2.md notes/pool-size-3.md" {
		t.Fatalf("refs %v", refs)
	}
	// An explicit --path that exists is refused, never renamed.
	if _, err := s.Prepare(context.Background(), Change{Verb: VerbAdd, Title: "x", Path: "notes/pool-size", Body: "b\n"}); err == nil {
		t.Fatal("existing --path accepted")
	}
	if _, err := s.Prepare(context.Background(), Change{Verb: VerbAdd, Title: "x", Path: "../x.md", Body: "b\n"}); !errors.Is(err, fsx.ErrUnsafePath) {
		t.Fatalf("traversal: %v", err)
	}
}

func TestPrepareAddUnknownAnchorNamedNotAnchored(t *testing.T) {
	r := newTestRepo(t)
	r.write("a.go", "package a\n")
	head := r.commit("one")
	s, _ := writeStore(t, Project{ID: "api", Root: r.Dir})
	e := prep(t, s, Change{Verb: VerbAdd, Title: "t", Project: "api", Anchors: anchors(t, "a.go#L1", "api:nope.go"), Body: "b\n"})
	if e.Ref != "api/t.md" {
		t.Fatalf("ref %s", e.Ref)
	}
	if len(e.Messages) != 1 || !strings.Contains(e.Messages[0], "not anchored") || !strings.Contains(e.Messages[0], "api:nope.go") {
		t.Fatalf("messages %q", e.Messages)
	}
	v, _ := ParseFrontmatter(e.After).Get("anchors")
	if len(v.List) != 1 || v.List[0] != "a.go#L1 at="+head+" obj="+r.git("rev-parse", "HEAD:a.go") {
		t.Fatalf("anchors %q\n%s", v.List, e.After)
	}
}

func TestPrepareAddRefusesUnknownProjectAndType(t *testing.T) {
	s, _ := writeStore(t)
	for _, c := range []Change{
		{Verb: VerbAdd, Title: "t", Project: "nope", Body: "b\n"},
		{Verb: VerbAdd, Title: "t", Type: "weird", Body: "b\n"},
		{Verb: VerbAdd, Title: "  ", Body: "b\n"},
	} {
		if _, err := s.Prepare(context.Background(), c); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

func TestPrepareEditManagedMustKeepID(t *testing.T) {
	s, h := writeStore(t)
	ref := addManaged(t, s, h, "Edit me")
	before := readNote(t, s, ref)
	id := *ParseNote(ref, []byte(before), FileMeta{}, nil).ID
	for name, edited := range map[string]string{
		"changed id":     strings.Replace(before, "id: "+id, "id: 01JDQ8Z7XK3V9N2M4P6R8T0W1Y", 1),
		"removed cairn":  strings.Replace(before, "cairn: 1\n", "", 1),
		"broken anchor":  strings.Replace(before, "title:", "anchors:\n  - a.go sym\ntitle:", 1),
		"opaque anchors": strings.Replace(before, "title:", "anchors: |\n  x\ntitle:", 1),
	} {
		if _, err := s.Prepare(context.Background(), Change{Verb: VerbEdit, Ref: ref, Edited: []byte(edited)}); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	later := fixedNow.Add(time.Hour)
	s.Now = func() time.Time { return later }
	edited := strings.Replace(before, "Body of", "New body of", 1)
	e := prep(t, s, Change{Verb: VerbEdit, Ref: id, Edited: []byte(edited)})
	want := strings.Replace(edited, "updated: 2026-12-04T10:00:00Z", "updated: 2026-12-04T11:00:00Z", 1)
	if e.Ref != ref || string(e.Before) != before || string(e.After) != want {
		t.Fatalf("edit %s\n%s", e.Ref, e.After)
	}
}

func TestPrepareEditForeignKeepsEditorBytes(t *testing.T) {
	s, _ := writeStore(t)
	put(t, s.Root.Resolved, "f.md", "---\nid: theirs\n---\nx\n")
	edited := "---\nid: theirs\r\n---\ny\n"
	e := prep(t, s, Change{Verb: VerbEdit, Ref: "f.md", Edited: []byte(edited)})
	if string(e.After) != edited {
		t.Fatalf("after %q", e.After)
	}
}

func TestPrepareArchiveForeignRefusedHintsAdopt(t *testing.T) {
	s, _ := writeStore(t)
	put(t, s.Root.Resolved, "f.md", "# Foreign\n")
	for _, v := range []string{VerbArchive, VerbUnarchive} {
		_, err := s.Prepare(context.Background(), Change{Verb: v, Ref: "f.md"})
		if !errors.Is(err, ErrForeign) || !strings.Contains(err.Error(), "run cairn knowledge adopt f.md first") {
			t.Fatalf("%s: %v", v, err)
		}
	}
}

func TestPrepareArchiveUnarchive(t *testing.T) {
	s, h := writeStore(t)
	ref := addManaged(t, s, h, "Old")
	before := readNote(t, s, ref)
	e := prep(t, s, Change{Verb: VerbArchive, Ref: ref})
	if !strings.Contains(string(e.After), "\narchived: 2026-12-04T10:00:00Z\n---\n") {
		t.Fatalf("archive:\n%s", e.After)
	}
	apply(t, s, h, e)
	e = prep(t, s, Change{Verb: VerbUnarchive, Ref: ref})
	if string(e.After) != before {
		t.Fatalf("unarchive:\n%s", e.After)
	}
}

func TestPrepareRmForeignAllowed(t *testing.T) {
	s, h := writeStore(t)
	put(t, s.Root.Resolved, "f.md", "# Foreign\n")
	e := prep(t, s, Change{Verb: VerbRm, Ref: "f.md"})
	if !e.BeforeExists || e.AfterExists || string(e.Before) != "# Foreign\n" {
		t.Fatalf("edit %+v", e)
	}
	apply(t, s, h, e)
	if _, err := os.Stat(filepath.Join(s.Root.Resolved, "f.md")); !os.IsNotExist(err) {
		t.Fatalf("not removed: %v", err)
	}
}

func TestPrepareAdoptRefusesExistingID(t *testing.T) {
	s, _ := writeStore(t)
	put(t, s.Root.Resolved, "id.md", "---\nid: 42\n---\nx\n")
	put(t, s.Root.Resolved, "anch.md", "---\nanchors:\n  - not an anchor\n---\nx\n")
	put(t, s.Root.Resolved, "mine.md", "---\ncairn: 1\n---\nx\n")
	for _, ref := range []string{"id.md", "anch.md", "mine.md"} {
		if _, err := s.Prepare(context.Background(), Change{Verb: VerbAdopt, Ref: ref}); err == nil {
			t.Fatalf("%s adopted", ref)
		}
	}
}

// Review Focus 1: a cairn write leaves every foreign frontmatter byte as it was.
func TestAdoptKeepsForeignFrontmatterBytes(t *testing.T) {
	s, h := writeStore(t)
	foreign := "\xEF\xBB\xBF---\r\n# my vault\r\naliases:\r\n  - Pool\r\nmeta:\r\n  nested: {a: 1}\r\ndesc: |\r\n  keep me\r\ntags: a\r\nanchors:\r\n  - x.go\r\n---\r\nbody\rline\r\n"
	put(t, s.Root.Resolved, "v/f.md", foreign)
	e := prep(t, s, Change{Verb: VerbAdopt, Ref: "v/f.md"})
	apply(t, s, h, e)
	got := readNote(t, s, "v/f.md")
	n := ParseNote("v/f.md", []byte(got), FileMeta{}, nil)
	if !n.Managed || n.ID == nil {
		t.Fatalf("not adopted:\n%q", got)
	}
	want := strings.Replace(foreign, "\r\n---\r\nbody", "\r\ncairn: 1\r\nid: "+*n.ID+"\r\n---\r\nbody", 1)
	if got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	// A later archive also touches only its own line.
	e = prep(t, s, Change{Verb: VerbArchive, Ref: "v/f.md"})
	apply(t, s, h, e)
	if got2 := readNote(t, s, "v/f.md"); got2 != strings.Replace(want, "\r\n---\r\nbody", "\r\narchived: 2026-12-04T10:00:00Z\r\n---\r\nbody", 1) {
		t.Fatalf("archive changed foreign bytes:\n%q", got2)
	}
}

func TestPrepareRecordAndConfirmNotImplemented(t *testing.T) {
	s, _ := writeStore(t)
	for _, v := range []string{VerbRecord, VerbConfirm, "bogus"} {
		if _, err := s.Prepare(context.Background(), Change{Verb: v, Ref: "x"}); err == nil {
			t.Fatalf("%s accepted", v)
		}
	}
}

// Review Focus 2: an outside writer between Prepare and Apply wins; nothing
// is written and no history event is recorded.
func TestApplyRefusesChangedSinceRead(t *testing.T) {
	s, h := writeStore(t)
	ref := addManaged(t, s, h, "Racy")
	n0 := len(events(t, h))
	for _, v := range []string{VerbArchive, VerbRm} {
		e := prep(t, s, Change{Verb: v, Ref: ref})
		outside := "written by Obsidian " + v + "\n"
		put(t, s.Root.Resolved, ref, outside)
		_, err := s.Apply(context.Background(), e, h)
		if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "changed since read; run again") {
			t.Fatalf("%s: %v", v, err)
		}
		if got := readNote(t, s, ref); got != outside {
			t.Fatalf("%s overwrote: %q", v, got)
		}
	}
	// A file deleted after an edit was prepared is a change too.
	e := prep(t, s, Change{Verb: VerbEdit, Ref: ref, Edited: []byte("new\n")})
	if err := os.Remove(filepath.Join(s.Root.Resolved, ref)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(context.Background(), e, h); !errors.Is(err, ErrChanged) {
		t.Fatalf("deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Root.Resolved, ref)); !os.IsNotExist(err) {
		t.Fatal("recreated")
	}
	if n := len(events(t, h)); n != n0 {
		t.Fatalf("history events %d, want %d", n, n0)
	}
}

func TestApplyExclusiveCreateNeverOverwrites(t *testing.T) {
	s, h := writeStore(t)
	e := prep(t, s, Change{Verb: VerbAdd, Title: "New", Body: "b\n"})
	put(t, s.Root.Resolved, e.Ref, "someone else\n")
	if _, err := s.Apply(context.Background(), e, h); err == nil {
		t.Fatal("overwrote")
	}
	if got := readNote(t, s, e.Ref); got != "someone else\n" {
		t.Fatalf("got %q", got)
	}
	if len(events(t, h)) != 0 {
		t.Fatal("event recorded")
	}
}

func TestApplyRefusesSymlinkTarget(t *testing.T) {
	s, h := writeStore(t)
	ref := addManaged(t, s, h, "Link")
	e := prep(t, s, Change{Verb: VerbArchive, Ref: ref})
	outside := filepath.Join(t.TempDir(), "o.md")
	if err := os.WriteFile(outside, e.Before, 0o644); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(s.Root.Resolved, ref)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(context.Background(), e, h); err == nil {
		t.Fatal("wrote through a symlink")
	}
	if b, _ := os.ReadFile(outside); string(b) != string(e.Before) {
		t.Fatal("symlink target changed")
	}
}

// TestHelperHoldLock is not a test: run as a child process with
// CAIRN_TEST_HOLD_LOCK set, it holds that flock until stdin closes.
func TestHelperHoldLock(t *testing.T) {
	p := os.Getenv("CAIRN_TEST_HOLD_LOCK")
	if p == "" {
		t.Skip("helper process only")
	}
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	_, _ = os.Stdout.WriteString("locked\n")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func TestApplyBusyAfterWait(t *testing.T) {
	s, h := writeStore(t)
	if err := os.MkdirAll(filepath.Dir(s.LockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldLock$")
	cmd.Env = append(os.Environ(), "CAIRN_TEST_HOLD_LOCK="+s.LockPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); _ = cmd.Wait() }()
	if l, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || l != "locked\n" {
		t.Fatalf("helper: %q %v", l, err)
	}
	s.LockWait = 200 * time.Millisecond
	e := prep(t, s, Change{Verb: VerbAdd, Title: "Busy", Body: "b\n"})
	start := time.Now()
	_, err = s.Apply(context.Background(), e, h)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("err %v", err)
	}
	if d := time.Since(start); d < 200*time.Millisecond || d > 5*time.Second {
		t.Fatalf("waited %v", d)
	}
	if _, err := os.Stat(filepath.Join(s.Root.Resolved, e.Ref)); !os.IsNotExist(err) {
		t.Fatal("written while busy")
	}
	// Released: the same edit goes through.
	_ = stdin.Close()
	_ = cmd.Wait()
	apply(t, s, h, e)
}

func TestApplyTooLarge(t *testing.T) {
	s, h := writeStore(t)
	big := strings.Repeat("x", MaxWrite+1)
	e := prep(t, s, Change{Verb: VerbAdd, Title: "Big", Body: big})
	if _, err := s.Apply(context.Background(), e, h); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Root.Resolved, e.Ref)); !os.IsNotExist(err) {
		t.Fatal("written")
	}
}

func TestApplyOneHistoryEventAndUndo(t *testing.T) {
	s, h := writeStore(t)
	e := prep(t, s, Change{Verb: VerbAdd, Title: "Undo me", Body: "one\n"})
	ev := apply(t, s, h, e)
	abs := filepath.Join(s.Root.Path, e.Ref)
	if ev.Kind != "knowledge.add" || len(ev.Files) != 1 || ev.Files[0].Path != abs || ev.Files[0].BeforeExists || !ev.Files[0].AfterExists {
		t.Fatalf("event %+v", ev)
	}
	if st, err := os.Stat(abs); err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v %v", st, err)
	}
	before := readNote(t, s, e.Ref)
	edited := strings.Replace(before, "one\n", "two\n", 1)
	ev = apply(t, s, h, prep(t, s, Change{Verb: VerbEdit, Ref: e.Ref, Edited: []byte(edited)}))
	if ev.Kind != "knowledge.edit" || len(events(t, h)) != 2 {
		t.Fatalf("event %+v", ev)
	}
	if _, err := h.Undo(ev.ID); err != nil {
		t.Fatal(err)
	}
	if got := readNote(t, s, e.Ref); got != before {
		t.Fatalf("undo edit: %q", got)
	}
	ev = apply(t, s, h, prep(t, s, Change{Verb: VerbRm, Ref: e.Ref}))
	if ev.Kind != "knowledge.rm" {
		t.Fatalf("kind %s", ev.Kind)
	}
	if _, err := h.Undo(ev.ID); err != nil {
		t.Fatal(err)
	}
	if got := readNote(t, s, e.Ref); got != before {
		t.Fatalf("undo rm: %q", got)
	}
}

func TestApplyNoChangeWritesNothing(t *testing.T) {
	s, h := writeStore(t)
	put(t, s.Root.Resolved, "f.md", "x\n")
	e := prep(t, s, Change{Verb: VerbEdit, Ref: "f.md", Edited: []byte("x\n")})
	ev, err := s.Apply(context.Background(), e, h)
	if err != nil || ev.ID != "" || len(events(t, h)) != 0 {
		t.Fatalf("%+v %v", ev, err)
	}
}
