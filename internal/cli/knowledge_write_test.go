package cli

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func kbRead(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fakeEditor replaces runEditor with fn(path).
func fakeEditor(t *testing.T, fn func(path string) error) {
	t.Helper()
	runEditor = func(argv []string) error { return fn(argv[len(argv)-1]) }
}

func TestAddFromTextFileCreatesManaged(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	kb := filepath.Join(dir, "data/cairn/knowledge")
	out := mustRun(t, "pool max 20 because of pgbouncer\n", "knowledge", "add", "Pool size", "--type", "decision",
		"--project", "api", "--tag", "db", "--anchor", "api:README", "--text-file", "-")
	if !strings.Contains(out, "saved: api/pool-size.md") {
		t.Fatalf("%s", out)
	}
	got := kbRead(t, kb, "api/pool-size.md")
	for _, want := range []string{"cairn: 1\n", "title: Pool size", "type: decision", "project: api", "db", "README", " at=", " obj=", "pool max 20"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	idLine := ""
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(l, "id: ") {
			idLine = strings.TrimPrefix(l, "id: ")
		}
	}
	if len(idLine) != 26 {
		t.Fatalf("id %q", idLine)
	}
}

func TestAddEditorEmptyAborts(t *testing.T) {
	_, root := kbEnv(t)
	for _, content := range []string{"", "   \n", "# Nothing\n\n"} {
		fakeEditor(t, func(p string) error { return os.WriteFile(p, []byte(content), 0o600) })
		out, err := runHost(t, "", "knowledge", "add", "Nothing")
		if err == nil || !strings.Contains(err.Error(), "empty note: nothing saved") {
			t.Fatalf("%q: %v\n%s", content, err, out)
		}
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Fatalf("written: %v", ents)
	}
}

func TestAddEditorSaves(t *testing.T) {
	_, root := kbEnv(t)
	var seen string
	fakeEditor(t, func(p string) error {
		b, _ := os.ReadFile(p)
		seen = string(b)
		return os.WriteFile(p, append(b, []byte("real content\n")...), 0o600)
	})
	out := mustRun(t, "", "knowledge", "add", "From editor")
	if !strings.HasPrefix(seen, "# From editor") || !strings.Contains(out, "saved: notes/from-editor.md") {
		t.Fatalf("%q\n%s", seen, out)
	}
	if got := kbRead(t, root, "notes/from-editor.md"); !strings.Contains(got, "real content") {
		t.Fatal(got)
	}
}

func TestAddProjectFromCwd(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	wt := newWorktreeTask(t, dir)
	t.Chdir(wt)
	mustRun(t, "x/y.go and a/b.go\n", "knowledge", "add", "From worktree", "--text-file", "-")
	got := kbRead(t, filepath.Join(dir, "data/cairn/knowledge"), "api/from-worktree.md")
	if !strings.Contains(got, "project: api") {
		t.Fatal(got)
	}
}

func TestAddRecordTypeGateEnforced(t *testing.T) {
	_, root := kbEnv(t)
	out, err := runHost(t, "robust seamless leverage text\n", "knowledge", "add", "Rec", "--type", "record", "--text-file", "-")
	if err == nil || !strings.Contains(out, "fail") {
		t.Fatalf("%v\n%s", err, out)
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Fatalf("written: %v", ents)
	}
}

func TestAddGateAdviceNotEnforced(t *testing.T) {
	_, root := kbEnv(t)
	long := strings.Repeat("word ", 200)
	out := mustRun(t, long+"\n", "knowledge", "add", "Long runbook", "--type", "runbook", "--text-file", "-")
	if !strings.Contains(out, "fail") || !strings.Contains(out, "Length 200") || !strings.Contains(out, "saved: notes/long-runbook.md") {
		t.Fatalf("%s", out)
	}
	kbRead(t, root, "notes/long-runbook.md")
}

func TestAddPathTraversalRefused(t *testing.T) {
	dir, root := kbEnv(t)
	for _, p := range []string{"../x.md", "/abs.md", "a/../../x.md"} {
		if out, err := runHost(t, "body\n", "knowledge", "add", "T", "--path", p, "--text-file", "-"); err == nil {
			t.Errorf("%q accepted\n%s", p, out)
		}
	}
	if exists(filepath.Join(dir, "x.md")) || exists(filepath.Join(filepath.Dir(root), "x.md")) {
		t.Fatal("escaped")
	}
}

func TestAddEscapesTitleInOutput(t *testing.T) {
	kbEnv(t)
	out, err := runHost(t, "body\n", "knowledge", "add", "evil \x1b]52;c;AAAA\x07 title", "--type", "bogus", "--text-file", "-")
	if err == nil {
		t.Fatal("bogus type accepted")
	}
	if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(err.Error(), 0x1b) || strings.ContainsRune(err.Error(), 0x07) {
		t.Fatalf("escape: %q %q", out, err)
	}
}

func TestEditInterruptedLeavesNoteAndPrintsCopy(t *testing.T) {
	dir, root := kbEnv(t)
	orig := "---\ncairn: 1\nid: 01JDQ8ABCDEFGHJKMNPQRSTVWX\ntitle: Managed\n---\nbody\n"
	kbPut(t, root, "m.md", orig)
	fakeEditor(t, func(p string) error {
		_ = os.WriteFile(p, []byte("half written"), 0o600)
		return errors.New("signal: interrupt")
	})
	out, err := runHost(t, "", "knowledge", "edit", "m")
	if err == nil || kbRead(t, root, "m.md") != orig {
		t.Fatalf("%v\n%s", err, kbRead(t, root, "m.md"))
	}
	msg := err.Error()
	i := strings.Index(msg, "your edit is kept at ")
	if i < 0 {
		t.Fatalf("no copy hint: %s\n%s", msg, out)
	}
	p := strings.TrimSpace(msg[i+len("your edit is kept at "):])
	if !strings.HasPrefix(p, filepath.Join(dir, "state/cairn/knowledge/edit")) {
		t.Fatalf("copy path %s", p)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "half written" {
		t.Fatalf("copy: %v %q", err, b)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestEditSavesManagedAndRefusesBrokenIdentity(t *testing.T) {
	_, root := kbEnv(t)
	orig := "---\ncairn: 1\nid: 01JDQ8ABCDEFGHJKMNPQRSTVWX\ntitle: Managed\n---\nbody\n"
	kbPut(t, root, "m.md", orig)
	fakeEditor(t, func(p string) error {
		b, _ := os.ReadFile(p)
		return os.WriteFile(p, []byte(strings.Replace(string(b), "body", "new body", 1)), 0o600)
	})
	out := mustRun(t, "", "knowledge", "edit", "01JDQ8ABCDEFGHJKMNPQRSTVWX")
	got := kbRead(t, root, "m.md")
	if !strings.Contains(out, "saved: m.md") || !strings.Contains(got, "new body") || !strings.Contains(got, "updated: ") {
		t.Fatalf("%s\n%s", out, got)
	}
	cur := got
	fakeEditor(t, func(p string) error {
		return os.WriteFile(p, []byte("---\ntitle: gone\n---\nx\n"), 0o600)
	})
	_, err := runHost(t, "", "knowledge", "edit", "m")
	if err == nil || !strings.Contains(err.Error(), "your edit is kept at") || kbRead(t, root, "m.md") != cur {
		t.Fatalf("%v", err)
	}
}

func TestEditNoChangeSaysSo(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "m.md", "plain\n")
	fakeEditor(t, func(string) error { return nil })
	out := mustRun(t, "", "knowledge", "edit", "m")
	if !strings.Contains(out, "nothing to change") || strings.Contains(out, "saved") {
		t.Fatalf("%s", out)
	}
}

func TestEditForeignKeepsEditorBytes(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "f.md", "# Foreign\nold\n")
	fakeEditor(t, func(p string) error { return os.WriteFile(p, []byte("totally different\n"), 0o600) })
	mustRun(t, "", "knowledge", "edit", "f")
	if got := kbRead(t, root, "f.md"); got != "totally different\n" {
		t.Fatalf("%q", got)
	}
}

func TestEditRefusesWhenChangedMeanwhile(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "f.md", "old\n")
	fakeEditor(t, func(p string) error {
		kbPut(t, root, "f.md", "someone else\n")
		return os.WriteFile(p, []byte("mine\n"), 0o600)
	})
	_, err := runHost(t, "", "knowledge", "edit", "f")
	if err == nil || !strings.Contains(err.Error(), "changed") || !strings.Contains(err.Error(), "your edit is kept at") {
		t.Fatalf("%v", err)
	}
	if kbRead(t, root, "f.md") != "someone else\n" {
		t.Fatal("overwritten")
	}
}

func TestEditWithScriptEditor(t *testing.T) {
	real := runEditor
	_, root := kbEnv(t)
	runEditor = real
	kbPut(t, root, "f.md", "old\n")
	script := filepath.Join(t.TempDir(), "ed.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf 'by script\\n' > \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", script)
	mustRun(t, "", "knowledge", "edit", "f")
	if kbRead(t, root, "f.md") != "by script\n" {
		t.Fatal(kbRead(t, root, "f.md"))
	}
}

const managedNote = "---\ncairn: 1\nid: 01JDQ8ABCDEFGHJKMNPQRSTVWX\ntitle: Managed\ntype: decision\n---\nbody\n"

func TestArchiveHidesFromLs(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "m.md", managedNote)
	if out := mustRun(t, "", "knowledge", "archive", "m"); !strings.Contains(out, "saved: m.md") {
		t.Fatal(out)
	}
	if out := mustRun(t, "", "knowledge", "ls"); strings.Contains(out, "m.md") {
		t.Fatalf("still listed: %s", out)
	}
	if out := mustRun(t, "", "knowledge", "ls", "--archived"); !strings.Contains(out, "m.md") {
		t.Fatalf("not in --archived: %s", out)
	}
	mustRun(t, "", "knowledge", "unarchive", "m")
	if out := mustRun(t, "", "knowledge", "ls"); !strings.Contains(out, "m.md") {
		t.Fatalf("not back: %s", out)
	}
	out := mustRun(t, "", "knowledge", "unarchive", "m")
	if !strings.Contains(out, "nothing to change") || strings.Contains(out, "saved") {
		t.Fatalf("noop: %s", out)
	}
}

func TestArchiveForeignRefusedWithHint(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "f.md", "plain\n")
	_, err := runHost(t, "", "knowledge", "archive", "f")
	if err == nil || !strings.Contains(err.Error(), "adopt") {
		t.Fatalf("%v", err)
	}
}

func TestRmNeedsYesOnPipe(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "m.md", managedNote)
	_, err := runHost(t, "y\n", "knowledge", "rm", "m")
	if err == nil || !strings.Contains(err.Error(), "--yes") || !exists(filepath.Join(root, "m.md")) {
		t.Fatalf("%v", err)
	}
}

func TestRmPromptNoKeeps(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "m.md", managedNote)
	interactive = func(io.Reader) bool { return true }
	out := mustRun(t, "n\n", "knowledge", "rm", "m")
	if !exists(filepath.Join(root, "m.md")) || !strings.Contains(out, "nothing removed") {
		t.Fatalf("%s", out)
	}
	mustRun(t, "y\n", "knowledge", "rm", "m")
	if exists(filepath.Join(root, "m.md")) {
		t.Fatal("not removed")
	}
}

func TestRmUndoRestores(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "f.md", "# Foreign\r\nbytes \xff here\n")
	want := kbRead(t, root, "f.md")
	out := mustRun(t, "", "knowledge", "rm", "f", "--yes")
	if !strings.Contains(out, "removed: f.md (cairn undo restores it)") || exists(filepath.Join(root, "f.md")) {
		t.Fatalf("%s", out)
	}
	mustRun(t, "", "undo")
	if got := kbRead(t, root, "f.md"); got != want {
		t.Fatalf("%q", got)
	}
}

func TestAdoptAddsKeysKeepsForeign(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "f.md", "---\naliases: [x]\ncssclass: wide\n---\n# Body\n")
	if _, err := runHost(t, "", "knowledge", "adopt", "f"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("no confirmation: %v", err)
	}
	out := mustRun(t, "", "knowledge", "adopt", "f", "--yes")
	got := kbRead(t, root, "f.md")
	for _, want := range []string{"cairn: 1", "id: ", "aliases: [x]", "cssclass: wide", "# Body"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q\n%s", want, got)
		}
	}
	if !strings.Contains(out, "saved: f.md") {
		t.Fatal(out)
	}
	if _, err := runHost(t, "", "knowledge", "adopt", "f", "--yes"); err == nil {
		t.Fatal("adopted twice")
	}
}

func TestWriteVerbsJSON(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "m.md", managedNote)
	out := mustRun(t, "", "knowledge", "archive", "m", "--json")
	if !strings.Contains(out, `"changed": true`) && !strings.Contains(out, `"changed":true`) {
		t.Fatalf("%s", out)
	}
}

type readHook struct {
	r  io.Reader
	fn func()
}

func (h *readHook) Read(p []byte) (int, error) {
	if h.fn != nil {
		h.fn()
		h.fn = nil
	}
	return h.r.Read(p)
}

func runIn(t *testing.T, in io.Reader, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := NewRootCmd()
	var o, e strings.Builder
	cmd.SetOut(&o)
	cmd.SetErr(&e)
	cmd.SetIn(in)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return o.String(), e.String(), err
}

func TestEditEmptyFileRefused(t *testing.T) {
	_, root := kbEnv(t)
	managed := "---\ncairn: 1\nid: 01JDQ8ABCDEFGHJKMNPQRSTVWX\ntitle: M\n---\nbody\n"
	kbPut(t, root, "m.md", managed)
	kbPut(t, root, "f.md", "foreign\n")
	for ref, orig := range map[string]string{"m": managed, "f": "foreign\n"} {
		fakeEditor(t, func(p string) error { return os.WriteFile(p, []byte(" \n\n"), 0o600) })
		_, err := runHost(t, "", "knowledge", "edit", ref)
		if err == nil || !strings.Contains(err.Error(), "your edit is kept at") {
			t.Fatalf("%s: %v", ref, err)
		}
		if got := kbRead(t, root, ref+".md"); got != orig {
			t.Fatalf("%s changed: %q", ref, got)
		}
	}
}

func TestRmAndAdoptBoundToReadContent(t *testing.T) {
	_, root := kbEnv(t)
	interactive = func(io.Reader) bool { return true }
	for _, verb := range []string{"rm", "adopt"} {
		kbPut(t, root, "f.md", "original\n")
		in := &readHook{r: strings.NewReader("y\n"), fn: func() { kbPut(t, root, "f.md", "replaced meanwhile\n") }}
		_, _, err := runIn(t, in, "knowledge", verb, "f")
		if err == nil || !strings.Contains(err.Error(), "changed") {
			t.Fatalf("%s: %v", verb, err)
		}
		if got := kbRead(t, root, "f.md"); got != "replaced meanwhile\n" {
			t.Fatalf("%s touched the replaced note: %q", verb, got)
		}
	}
}

func TestAddBadFlagsRefusedBeforeEditor(t *testing.T) {
	kbEnv(t)
	fakeEditor(t, func(string) error { t.Fatal("editor opened"); return nil })
	for _, args := range [][]string{{"--type", "bogus"}, {"--path", "../x.md"}, {"--project", "nope"}} {
		if _, err := runHost(t, "", append([]string{"knowledge", "add", "T"}, args...)...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

func TestAddAdviceOnlyAfterSuccessfulWrite(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "taken.md", "x\n")
	long := strings.Repeat("word ", 200)
	out, err := runHost(t, long, "knowledge", "add", "T", "--path", "taken.md", "--text-file", "-")
	if err == nil || strings.Contains(out, "fail") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestUndoRestoresAddEditArchiveAdopt(t *testing.T) {
	_, root := kbEnv(t)
	// add then undo removes it
	mustRun(t, "body one\n", "knowledge", "add", "Undo me", "--text-file", "-")
	mustRun(t, "", "undo")
	if exists(filepath.Join(root, "notes/undo-me.md")) {
		t.Fatal("add not undone")
	}
	kbPut(t, root, "m.md", "---\ncairn: 1\nid: 01JDQ8ABCDEFGHJKMNPQRSTVWX\ntitle: M\n---\r\nbody\r\n")
	kbPut(t, root, "f.md", "---\naliases: [x]\n---\n# F\n")
	orig := kbRead(t, root, "m.md")
	fakeEditor(t, func(p string) error {
		b, _ := os.ReadFile(p)
		return os.WriteFile(p, []byte(strings.Replace(string(b), "body", "BODY", 1)), 0o600)
	})
	mustRun(t, "", "knowledge", "edit", "m")
	got := kbRead(t, root, "m.md")
	if !strings.Contains(got, "BODY\r\n") || !strings.Contains(got, "updated: ") {
		t.Fatalf("%q", got)
	}
	mustRun(t, "", "undo")
	if kbRead(t, root, "m.md") != orig {
		t.Fatal("edit not undone")
	}
	mustRun(t, "", "knowledge", "archive", "m")
	mustRun(t, "", "undo")
	if kbRead(t, root, "m.md") != orig {
		t.Fatal("archive not undone")
	}
	forig := kbRead(t, root, "f.md")
	mustRun(t, "", "knowledge", "adopt", "f", "--yes", "--project", "")
	mustRun(t, "", "undo")
	if kbRead(t, root, "f.md") != forig {
		t.Fatal("adopt not undone")
	}
}

func TestEditCRLFForeignByteIdentical(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "f.md", "line one\r\nline two \xff\r\nline three\r\n")
	fakeEditor(t, func(p string) error {
		b, _ := os.ReadFile(p)
		return os.WriteFile(p, []byte(strings.Replace(string(b), "one", "ONE", 1)), 0o600)
	})
	mustRun(t, "", "knowledge", "edit", "f")
	if got := kbRead(t, root, "f.md"); got != "line ONE\r\nline two \xff\r\nline three\r\n" {
		t.Fatalf("%q", got)
	}
}

func TestEditDirTightenedAndUntouchedCopyDropped(t *testing.T) {
	dir, root := kbEnv(t)
	ed := filepath.Join(dir, "state/cairn/knowledge/edit")
	if err := os.MkdirAll(ed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ed, 0o755); err != nil {
		t.Fatal(err)
	}
	kbPut(t, root, "f.md", "plain\n")
	fakeEditor(t, func(string) error { return errors.New("exit status 1") })
	_, err := runHost(t, "", "knowledge", "edit", "f")
	if err == nil || strings.Contains(err.Error(), "kept at") {
		t.Fatalf("%v", err)
	}
	if ents, _ := os.ReadDir(ed); len(ents) != 0 {
		t.Fatalf("copy left: %v", ents)
	}
	if st, _ := os.Stat(ed); st.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestJSONPromptGoesToStderr(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "m.md", managedNote)
	interactive = func(io.Reader) bool { return true }
	stdout, stderr, err := runIn(t, strings.NewReader("y\n"), "knowledge", "rm", "m", "--json")
	if err != nil || strings.Contains(stdout, "[y/N]") || !strings.Contains(stderr, "[y/N]") || !strings.HasPrefix(strings.TrimSpace(stdout), "{") {
		t.Fatalf("%v\nout %q\nerr %q", err, stdout, stderr)
	}
}

func TestHistoryShowSanitisesNoteBytes(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "evil.md", "# Evil\n\x1b]0;PWNED\x07 red \x1b[31mtext\x1b[0m\n")
	mustRun(t, "", "knowledge", "rm", "evil", "--yes")
	ls := mustRun(t, "", "history")
	id := strings.Fields(ls)[0]
	for _, args := range [][]string{{"history", "show", id}, {"history"}} {
		out := mustRun(t, "", args...)
		if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x07) {
			t.Fatalf("%v printed a raw control character: %q", args, out)
		}
	}
	if out := mustRun(t, "", "history", "show", id); !strings.Contains(out, "red") {
		t.Fatalf("show lost the text: %q", out)
	}
}

func TestKnowledgeShowPath(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	mustRun(t, "body\n", "knowledge", "add", "Pool size", "--project", "api", "--text-file", "-")
	out := mustRun(t, "", "knowledge", "show", "api/pool-size", "--path")
	if want := filepath.Join(dir, "data/cairn/knowledge/api/pool-size.md") + "\n"; out != want {
		t.Fatalf("path %q, want %q", out, want)
	}
	if _, err := runHost(t, "", "knowledge", "show", "api/pool-size", "--path", "--json"); err == nil {
		t.Fatal("--path with --json accepted")
	}
}
