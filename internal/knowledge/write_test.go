package knowledge

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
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
	if _, err := s.Prepare(context.Background(), Change{Verb: VerbAdd, Title: "x", Path: "notes/pool-size", Body: "b\n"}); !errors.Is(err, ErrExists) {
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
		if _, err := s.Prepare(context.Background(), c); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v", c, err)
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
		if _, err := s.Prepare(context.Background(), Change{Verb: VerbEdit, Ref: ref, Edited: []byte(edited)}); !errors.Is(err, ErrManagedEdit) {
			t.Fatalf("%s: %v", name, err)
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
		if !errors.Is(err, ErrForeign) || !strings.Contains(err.Error(), "run cairn note adopt f.md first") {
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
		if _, err := s.Prepare(context.Background(), Change{Verb: VerbAdopt, Ref: ref}); !errors.Is(err, ErrNotAdoptable) {
			t.Fatalf("%s: %v", ref, err)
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

func TestPrepareRecordVerbRefused(t *testing.T) {
	s, _ := writeStore(t)
	// Records are prepared by PrepareRecord (it needs the task), never by Prepare.
	if _, err := s.Prepare(context.Background(), Change{Verb: VerbRecord, Ref: "x"}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "PrepareRecord") {
		t.Fatalf("record: %v", err)
	}
	if _, err := s.Prepare(context.Background(), Change{Verb: "bogus", Ref: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bogus: %v", err)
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
	if _, err := s.Apply(context.Background(), e, h); !errors.Is(err, ErrChanged) {
		t.Fatalf("err %v", err)
	}
	if got := readNote(t, s, e.Ref); got != "someone else\n" {
		t.Fatalf("got %q", got)
	}
	// The file appears after the compare-and-swap, right before the create:
	// the exclusive create refuses and the outside bytes stay.
	e = prep(t, s, Change{Verb: VerbAdd, Title: "Later", Body: "b\n"})
	beforeWrite = func() { put(t, s.Root.Resolved, e.Ref, "raced in\n") }
	defer func() { beforeWrite = nil }()
	if _, err := s.Apply(context.Background(), e, h); !errors.Is(err, ErrChanged) {
		t.Fatalf("race: %v", err)
	}
	if got := readNote(t, s, e.Ref); got != "raced in\n" {
		t.Fatalf("race overwrote: %q", got)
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
	if _, err := s.Apply(context.Background(), e, h); !errors.Is(err, fsx.ErrSymlink) {
		t.Fatalf("err %v", err)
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

// holdLockChild holds the flock at path in a child process until release.
func holdLockChild(t *testing.T, path string) (release func()) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldLock$")
	cmd.Env = append(os.Environ(), "CAIRN_TEST_HOLD_LOCK="+path)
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
	release = func() { _ = stdin.Close(); _ = cmd.Wait() }
	t.Cleanup(release)
	if l, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || l != "locked\n" {
		t.Fatalf("helper: %q %v", l, err)
	}
	return release
}

func TestApplyBusyAfterWait(t *testing.T) {
	s, h := writeStore(t)
	release := holdLockChild(t, s.LockPath)
	s.LockWait = 200 * time.Millisecond
	e := prep(t, s, Change{Verb: VerbAdd, Title: "Busy", Body: "b\n"})
	start := time.Now()
	_, err := s.Apply(context.Background(), e, h)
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
	release()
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

func TestApplyNoChangeIsErrUnchanged(t *testing.T) {
	s, h := writeStore(t)
	put(t, s.Root.Resolved, "f.md", "x\n")
	e := prep(t, s, Change{Verb: VerbEdit, Ref: "f.md", Edited: []byte("x\n")})
	if _, err := s.Apply(context.Background(), e, h); !errors.Is(err, ErrUnchanged) {
		t.Fatalf("err %v", err)
	}
	// The compare-and-swap comes first: a file changed since Prepare is
	// ErrChanged, not "nothing to do".
	put(t, s.Root.Resolved, "f.md", "outside\n")
	if _, err := s.Apply(context.Background(), e, h); !errors.Is(err, ErrChanged) {
		t.Fatalf("err %v", err)
	}
	if len(events(t, h)) != 0 {
		t.Fatal("event recorded")
	}
}

func TestWriterLockBusyForUndo(t *testing.T) {
	d := testDirs(t)
	release := holdLockChild(t, LockPath(d))
	if _, err := WriterLock(d, 100*time.Millisecond)(); !errors.Is(err, ErrBusy) {
		t.Fatalf("err %v", err)
	}
	release()
	rel, err := WriterLock(d, 100*time.Millisecond)()
	if err != nil {
		t.Fatal(err)
	}
	rel()
}

func TestAdoptLegacyRecordKeepsType(t *testing.T) {
	s, h := writeStore(t)
	put(t, s.Root.Resolved, "api/fix.md", "---\ntask: 01JDQ7A1B2C3D4E5F6G7H8J9K0\nanchors:\n  - x.go\n---\nRecord.\n")
	if n := ParseNote("api/fix.md", []byte(readNote(t, s, "api/fix.md")), FileMeta{}, nil); n.Type != TypeRecord {
		t.Fatalf("legacy type %s", n.Type)
	}
	apply(t, s, h, prep(t, s, Change{Verb: VerbAdopt, Ref: "api/fix.md"}))
	got := readNote(t, s, "api/fix.md")
	n := ParseNote("api/fix.md", []byte(got), FileMeta{}, nil)
	if !n.Managed || n.Type != TypeRecord || !strings.Contains(got, "\ntype: record\n") {
		t.Fatalf("adopted legacy record:\n%s", got)
	}
}

// The first add on a fresh install creates the default root (0700).
func TestApplyAddCreatesMissingRoot(t *testing.T) {
	d := testDirs(t)
	s, err := NewStore(d, config.Knowledge{StaleLines: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.Root.Path); !os.IsNotExist(err) {
		t.Fatalf("root exists: %v", err)
	}
	h := history.Store{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(d.State, "history.jsonl")}
	e := prep(t, s, Change{Verb: VerbAdd, Title: "First", Body: "b\n"})
	apply(t, s, h, e)
	st, err := os.Stat(s.Root.Path)
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("root %v %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(s.Root.Path, e.Ref)); err != nil {
		t.Fatal(err)
	}
}

// Undo of rm after the root is gone (unmounted vault) is refused and does
// not recreate the root.
func TestUndoRmAfterRootRemovedRefused(t *testing.T) {
	s, h := writeStore(t)
	ref := addManaged(t, s, h, "Gone")
	ev := apply(t, s, h, prep(t, s, Change{Verb: VerbRm, Ref: ref}))
	if err := os.RemoveAll(s.Root.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Undo(ev.ID); !errors.Is(err, history.ErrRootMissing) {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(s.Root.Path); !os.IsNotExist(err) {
		t.Fatal("root recreated")
	}
}

func TestUndoAddArchiveAdopt(t *testing.T) {
	s, h := writeStore(t)
	e := prep(t, s, Change{Verb: VerbAdd, Title: "U", Body: "b\n"})
	ev := apply(t, s, h, e)
	if _, err := h.Undo(ev.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Root.Resolved, e.Ref)); !os.IsNotExist(err) {
		t.Fatal("undo of add left the note")
	}
	ref := addManaged(t, s, h, "A")
	before := readNote(t, s, ref)
	ev = apply(t, s, h, prep(t, s, Change{Verb: VerbArchive, Ref: ref}))
	if _, err := h.Undo(ev.ID); err != nil {
		t.Fatal(err)
	}
	if readNote(t, s, ref) != before {
		t.Fatal("undo of archive")
	}
	foreign := "---\naliases: [x]\n---\nbody\n"
	put(t, s.Root.Resolved, "f.md", foreign)
	ev = apply(t, s, h, prep(t, s, Change{Verb: VerbAdopt, Ref: "f.md"}))
	if _, err := h.Undo(ev.ID); err != nil {
		t.Fatal(err)
	}
	if readNote(t, s, "f.md") != foreign {
		t.Fatal("undo of adopt")
	}
}

// The history keeps full snapshots of at most MaxWrite: a larger note is
// refused up front for every verb, rm included.
func TestPrepareRefusesNoteOverMaxWrite(t *testing.T) {
	s, h := writeStore(t)
	put(t, s.Root.Resolved, "big.md", strings.Repeat("x", MaxWrite+1))
	for _, v := range []string{VerbRm, VerbAdopt} {
		if _, err := s.Prepare(context.Background(), Change{Verb: v, Ref: "big.md"}); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("%s: %v", v, err)
		}
	}
	e := Edit{Verb: VerbRm, Ref: "big.md", Before: []byte(strings.Repeat("x", MaxWrite+1)), BeforeExists: true}
	if _, err := s.Apply(context.Background(), e, h); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("apply: %v", err)
	}
}

// A note created while the index refresh is busy is still found by path.
func TestPrepareFindsNewNoteWhileRefreshBusy(t *testing.T) {
	s, _ := writeStore(t)
	refresh(t, s)
	put(t, s.Root.Resolved, "new.md", "fresh\n")
	release, err := s.tryLock()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	e, err := s.Prepare(context.Background(), Change{Verb: VerbRm, Ref: "new"})
	if err != nil || e.Ref != "new.md" {
		t.Fatalf("%+v %v", e, err)
	}
}

func TestPrepareAddPathMustBeIndexed(t *testing.T) {
	s, _ := writeStore(t)
	s.Ignore = []string{"drafts/"}
	for _, p := range []string{".obsidian/x.md", "a/.git/x.md", ".trash/x.md", "node_modules/x.md", "drafts/x.md"} {
		if _, err := s.Prepare(context.Background(), Change{Verb: VerbAdd, Title: "x", Path: p, Body: "b\n"}); !errors.Is(err, ErrNotIndexed) {
			t.Fatalf("%s: %v", p, err)
		}
	}
}

func TestPrepareAddUnicodeSlug(t *testing.T) {
	s, _ := writeStore(t)
	e := prep(t, s, Change{Verb: VerbAdd, Title: "Пул соединений: 20!", Body: "b\n"})
	if e.Ref != "notes/пул-соединений-20.md" {
		t.Fatalf("ref %s", e.Ref)
	}
	e = prep(t, s, Change{Verb: VerbAdd, Title: "!!!", Body: "b\n"})
	id := scalar(ParseFrontmatter(e.After), "id")
	if e.Ref != "notes/"+strings.ToLower(id)+".md" {
		t.Fatalf("ref %s id %s", e.Ref, id)
	}
}

// A configured root that is missing (unmounted vault) is never created:
// add refuses and writes nothing, not even the missing parents.
func TestApplyAddRefusesMissingConfiguredRoot(t *testing.T) {
	d := testDirs(t)
	base := t.TempDir()
	vault := filepath.Join(base, "media", "usb", "Vault")
	s, err := NewStore(d, config.Knowledge{Root: vault, StaleLines: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := history.Store{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(d.State, "history.jsonl")}
	e := prep(t, s, Change{Verb: VerbAdd, Title: "First", Body: "b\n"})
	_, err = s.Apply(context.Background(), e, h)
	if !errors.Is(err, ErrRootMissing) || !strings.Contains(err.Error(), vault+" does not exist; is the vault mounted?") {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "media")); !os.IsNotExist(err) {
		t.Fatalf("parents created: %v", err)
	}
	if len(events(t, h)) != 0 {
		t.Fatal("event recorded")
	}
}

func TestPrepareAddAutoPathMustBeIndexed(t *testing.T) {
	s, _ := writeStore(t)
	s.Ignore = []string{"notes/"}
	if _, err := s.Prepare(context.Background(), Change{Verb: VerbAdd, Title: "x", Body: "b\n"}); !errors.Is(err, ErrNotIndexed) {
		t.Fatalf("err %v", err)
	}
}

func TestNoteSlugKeepsCombiningMarks(t *testing.T) {
	for in, want := range map[string]string{
		"हिन्दी नोट":     "हिन्दी-नोट",
		"ภาษาไทย":        "ภาษาไทย",
		"Cafe\u0301 Bar": "cafe\u0301-bar",
	} {
		if got := noteSlug(in); got != want {
			t.Fatalf("%q: got %q want %q", in, got, want)
		}
	}
}

// confirmEnv is a git project "p", a store and history for the confirm tests.
type confirmEnv struct {
	t *testing.T
	r *testRepo
	s Store
	h history.Store
}

func newConfirmEnv(t *testing.T) *confirmEnv {
	t.Helper()
	r := newTestRepo(t)
	s, h := writeStore(t, Project{ID: "p", Root: r.Dir})
	return &confirmEnv{t: t, r: r, s: s, h: h}
}

// add writes a managed note of project p anchored (baselined at HEAD) on targets.
func (e *confirmEnv) add(title string, targets ...string) string {
	e.t.Helper()
	ed := prep(e.t, e.s, Change{Verb: VerbAdd, Title: title, Project: "p", Body: "b\n", Anchors: anchors(e.t, targets...)})
	apply(e.t, e.s, e.h, ed)
	return ed.Ref
}

func (e *confirmEnv) states(ref string) []AnchorState {
	e.t.Helper()
	n, err := e.s.Get(context.Background(), ref)
	if err != nil {
		e.t.Fatal(err)
	}
	return n.Anchors
}

func (e *confirmEnv) confirm(ref string, targets ...string) Edit {
	e.t.Helper()
	ed := prep(e.t, e.s, Change{Verb: VerbConfirm, Ref: ref, Targets: targets})
	apply(e.t, e.s, e.h, ed)
	return ed
}

func TestConfirmRebasesAndClears(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", numbered(1, 40))
	e.r.commit("one")
	ref := e.add("A", "p:a.go")
	e.r.write("a.go", numbered(1, 20)+numbered(100, 130))
	e.r.commit("change")
	if st := e.states(ref); st[0].State != StateChanged {
		t.Fatalf("before: %+v", st)
	}
	ed := e.confirm(ref)
	if ed.Verb != VerbConfirm {
		t.Fatalf("verb %s", ed.Verb)
	}
	st := e.states(ref)
	if st[0].State != StateFresh || st[0].Commit != e.r.git("rev-parse", "HEAD") {
		t.Fatalf("after: %+v", st)
	}
	got := readNote(t, e.s, ref)
	if !strings.Contains(got, "confirmed: 2026-12-04T10:00:00Z") || !strings.Contains(got, "updated: 2026-12-04T10:00:00Z") {
		t.Fatalf("keys:\n%s", got)
	}
	if evs := events(t, e.h); evs[0].Kind != "knowledge.confirm" {
		t.Fatalf("kind %+v", evs[0])
	}
}

func TestConfirmOnlyNamedAnchorsDefaultOnlyStale(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", numbered(1, 40))
	e.r.write("b.go", numbered(1, 40))
	e.r.write("c.go", numbered(1, 40))
	e.r.commit("one")
	ref := e.add("A", "p:a.go", "p:b.go", "p:c.go")
	e.r.write("a.go", numbered(50, 90))
	e.r.write("b.go", numbered(50, 90))
	e.r.commit("change")
	e.confirm(ref, "p:a.go")
	st := e.states(ref)
	if st[0].State != StateFresh || st[1].State != StateChanged || st[2].State != StateFresh {
		t.Fatalf("%+v", st)
	}
	e.confirm(ref) // default: all stale
	if st := e.states(ref); st[1].State != StateFresh {
		t.Fatalf("%+v", st)
	}
	if _, err := e.s.Prepare(context.Background(), Change{Verb: VerbConfirm, Ref: ref, Targets: []string{"p:nope.go"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown target: %v", err)
	}
}

func TestConfirmNothingStaleIsUnchanged(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", "x\n")
	e.r.commit("one")
	ref := e.add("A", "p:a.go")
	ed := prep(t, e.s, Change{Verb: VerbConfirm, Ref: ref})
	if _, err := e.s.Apply(context.Background(), ed, e.h); !errors.Is(err, ErrUnchanged) {
		t.Fatalf("got %v", err)
	}
}

func TestConfirmMovedTakesNewPath(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("old/pool.go", numbered(1, 30))
	e.r.write("dir/x.go", numbered(1, 30))
	e.r.commit("one")
	ref := e.add("A", "p:old/pool.go#L2-5 sym=line", "p:dir")
	if err := os.MkdirAll(filepath.Join(e.r.Dir, "new"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.r.mv("old/pool.go", "new/pool.go")
	e.r.commit("move")
	if st := e.states(ref); st[0].State != StateMoved {
		t.Fatalf("%+v", st)
	}
	ed := e.confirm(ref)
	got := readNote(t, e.s, ref)
	if !strings.Contains(got, "p:new/pool.go#L2-5 sym=line at=") || strings.Contains(got, "old/pool.go") {
		t.Fatalf("not rewritten:\n%s", got)
	}
	st := e.states(ref)
	if st[0].State != StateFresh || st[0].Target != "p:new/pool.go" {
		t.Fatalf("%+v", st)
	}
	found := false
	for _, m := range ed.Messages {
		found = found || strings.Contains(m, "new/pool.go")
	}
	if !found {
		t.Fatalf("messages %v", ed.Messages)
	}
}

func TestConfirmDeletedRemovedAndListed(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", numbered(1, 30))
	e.r.write("gone.go", numbered(1, 30))
	e.r.commit("one")
	ref := e.add("A", "p:a.go", "p:gone.go")
	e.r.rm("gone.go")
	e.r.commit("rm")
	ed := e.confirm(ref)
	got := readNote(t, e.s, ref)
	if strings.Contains(got, "gone.go") || !strings.Contains(got, "p:a.go") {
		t.Fatalf("\n%s", got)
	}
	if len(ed.Messages) == 0 || !strings.Contains(strings.Join(ed.Messages, "\n"), "gone.go") {
		t.Fatalf("messages %v", ed.Messages)
	}
	// Removing the last anchor leaves a readable note.
	ref2 := e.add("B", "p:a.go")
	e.r.rm("a.go")
	e.r.commit("rm a")
	e.confirm(ref2)
	if st := e.states(ref2); len(st) != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestConfirmBaselinesUnknownAnchor(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", numbered(1, 30))
	e.r.commit("one")
	// A legacy anchor without a baseline.
	ed := prep(t, e.s, Change{Verb: VerbAdd, Title: "L", Project: "p", Body: "b\n"})
	ed.After = []byte(strings.Replace(string(ed.After), "created:", "anchors:\n  - a.go\ncreated:", 1))
	apply(t, e.s, e.h, ed)
	if st := e.states(ed.Ref); st[0].State != StateUnknown {
		t.Fatalf("%+v", st)
	}
	e.confirm(ed.Ref)
	if st := e.states(ed.Ref); st[0].State != StateFresh || st[0].Commit == "" {
		t.Fatalf("%+v", st)
	}
}

func TestConfirmRefusesPending(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", numbered(1, 30))
	e.r.commit("one")
	e.r.git("checkout", "-q", "-b", "feat")
	e.r.write("a.go", numbered(50, 90))
	e.r.commit("feature")
	ref := e.add("A", "p:a.go") // baselined on the unmerged branch tip
	e.r.git("checkout", "-q", "main")
	if st := e.states(ref); st[0].State != StatePending {
		t.Fatalf("%+v", st)
	}
	_, err := e.s.Prepare(context.Background(), Change{Verb: VerbConfirm, Ref: ref, Targets: []string{"p:a.go"}})
	if err == nil || !strings.Contains(err.Error(), "pending") || !strings.Contains(err.Error(), "merge") {
		t.Fatalf("got %v", err)
	}
	// By default pending is not stale, so nothing is touched.
	ed := prep(t, e.s, Change{Verb: VerbConfirm, Ref: ref})
	if !bytes.Equal(ed.Before, ed.After) {
		t.Fatal("default confirm touched a pending anchor")
	}
}

func TestConfirmForeignRefused(t *testing.T) {
	s, _ := writeStore(t)
	put(t, s.Root.Path, "f.md", "# foreign\n")
	_, err := s.Prepare(context.Background(), Change{Verb: VerbConfirm, Ref: "f"})
	if !errors.Is(err, ErrForeign) || !strings.Contains(err.Error(), "adopt") {
		t.Fatalf("got %v", err)
	}
}

func TestConfirmUndo(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", numbered(1, 40))
	e.r.write("m.go", numbered(1, 40))
	e.r.commit("one")
	ref := e.add("A", "p:a.go", "p:m.go")
	orig := readNote(t, e.s, ref)
	e.r.write("a.go", numbered(50, 90))
	e.r.mv("m.go", "n.go")
	e.r.commit("change")
	ed := e.confirm(ref)
	if readNote(t, e.s, ref) == orig {
		t.Fatal("confirm changed nothing")
	}
	evs := events(t, e.h)
	if _, err := e.h.Undo(evs[0].ID); err != nil {
		t.Fatalf("undo: %v (%s)", err, ed.Ref)
	}
	if readNote(t, e.s, ref) != orig {
		t.Fatal("undo did not restore the anchors byte-identical")
	}
}

func TestConfirmNothingRebasedStampsNothing(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", numbered(1, 30))
	e.r.commit("one")
	// An anchor of an unknown project cannot be re-based: no stamp, ErrUnchanged.
	ed := prep(t, e.s, Change{Verb: VerbAdd, Title: "X", Project: "p", Body: "b\n"})
	ed.After = []byte(strings.Replace(string(ed.After), "created:", "anchors:\n  - ghost:a.go at="+strings.Repeat("a", 40)+" obj="+strings.Repeat("b", 40)+"\ncreated:", 1))
	apply(t, e.s, e.h, ed)
	got := prep(t, e.s, Change{Verb: VerbConfirm, Ref: ed.Ref, Targets: []string{"ghost:a.go"}})
	if !bytes.Equal(got.Before, got.After) {
		t.Fatalf("stamped although nothing was re-based:\n%s", got.After)
	}
	if len(got.Messages) == 0 || !strings.Contains(strings.Join(got.Messages, "\n"), "not re-based") {
		t.Fatalf("messages %v", got.Messages)
	}
	if _, err := e.s.Apply(context.Background(), got, e.h); !errors.Is(err, ErrUnchanged) {
		t.Fatalf("got %v", err)
	}
}

func TestConfirmProjectFromFolder(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", numbered(1, 40))
	e.r.commit("one")
	ref := e.add("A", "p:a.go")
	// Drop the project key: the project comes from the folder p/.
	data := readNote(t, e.s, ref)
	data = strings.Replace(data, "project: p\n", "", 1)
	data = strings.Replace(data, "p:a.go", "a.go", 1)
	if err := os.WriteFile(filepath.Join(e.s.Root.Resolved, ref), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	e.r.write("a.go", numbered(50, 90))
	e.r.commit("change")
	if st := e.states(ref); st[0].State != StateChanged {
		t.Fatalf("%+v", st)
	}
	e.confirm(ref)
	if st := e.states(ref); st[0].State != StateFresh {
		t.Fatalf("%+v", st)
	}
}

func TestConfirmSkipsTransientGitUnknownByDefault(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("a.go", numbered(1, 30))
	e.r.commit("one")
	ref := e.add("A", "p:a.go")
	e.r.write("a.go", numbered(50, 90))
	e.r.commit("change")
	e.s.Git.hook = func(args []string) error {
		if args[0] == "cat-file" {
			return errors.New("boom")
		}
		return nil
	}
	ed := prep(t, e.s, Change{Verb: VerbConfirm, Ref: ref})
	if !bytes.Equal(ed.Before, ed.After) || !strings.Contains(strings.Join(ed.Messages, "\n"), "git") {
		t.Fatalf("%v %s", ed.Messages, ed.After)
	}
}

func TestConfirmMovedAndEditedWarns(t *testing.T) {
	e := newConfirmEnv(t)
	e.r.write("old.go", numbered(1, 30))
	e.r.commit("one")
	ref := e.add("A", "p:old.go#L2-5")
	e.r.mv("old.go", "new.go")
	e.r.write("new.go", numbered(1, 28)+"extra\nextra2\n")
	e.r.commit("move and edit")
	ed := e.confirm(ref)
	if !strings.Contains(strings.Join(ed.Messages, "\n"), "moved and edited: p:old.go#L2-5") {
		t.Fatalf("messages %v", ed.Messages)
	}
}
