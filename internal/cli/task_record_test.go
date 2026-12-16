package cli

import (
	"context"
	"time"

	"github.com/mrqwer/cairn/v3/internal/xdg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/task"
)

const goodRecord = "Goal: fix the login redirect.\nChanged: internal/auth/login.go.\nVerify: go test ./internal/auth\nLinks: branch task/fix-login\n"

// mergedTask makes the task fix-login with one commit of internal/auth/login.go
// and finishes it with --merge; it returns the output of the finish.
func mergedTask(t *testing.T, dir string) string {
	t.Helper()
	wt := newWorktreeTask(t, dir)
	writeFile(t, filepath.Join(wt, "internal/auth/login.go"), "package auth\n")
	git(t, wt, "add", ".")
	git(t, wt, "commit", "-q", "-m", "fix login")
	return mustRun(t, "", "task", "finish", "fix-login", "--merge", "--yes")
}

func draftPath(t *testing.T, dir string) string {
	t.Helper()
	return filepath.Join(dir, "state/cairn/agents/drafts", loadTaskFiles(t)[0].ID+".md")
}

func recordPath(dir string) string {
	return filepath.Join(dir, "data/cairn/knowledge/api/fix-login.md")
}

func TestFinishPrintsAndSavesDraftFromTheDiff(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	out := mergedTask(t, dir)
	for _, want := range []string{"Goal: TODO", "Changed: internal/auth/login.go", "Decision: TODO", "Links: branch task/fix-login, commit ", "cairn task record fix-login"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	st, err := os.Stat(draftPath(t, dir))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("draft: %v %v", st, err)
	}
	if exists(recordPath(dir)) {
		t.Fatal("a record was written without the gate")
	}
}

func TestFinishSucceedsWhenDraftCannotBeSaved(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	if err := os.MkdirAll(filepath.Join(dir, "state/cairn/agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "state/cairn/agents/drafts"), "in the way")
	out := mergedTask(t, dir)
	if taskStatus(t) != task.StatusDone || !strings.Contains(out, "draft") {
		t.Fatalf("%s\n%s", taskStatus(t), out)
	}
}

func TestRecordRefusesUnfinishedAndAbandoned(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	newWorktreeTask(t, dir)
	if out, err := runHost(t, "", "task", "record", "fix-login", "--text-file", "-"); err == nil || !strings.Contains(err.Error(), "finish") {
		t.Fatalf("open: %v\n%s", err, out)
	}
	mustRun(t, "", "task", "finish", "fix-login", "--abandon", "--yes")
	if out, err := runHost(t, "", "task", "record", "fix-login", "--text-file", "-"); err == nil || !strings.Contains(err.Error(), "abandoned") {
		t.Fatalf("abandoned: %v\n%s", err, out)
	}
}

func TestRecordGateFailureWritesNothing(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	mergedTask(t, dir)
	out, err := runHost(t, "", "task", "record", "fix-login")
	if err == nil || !strings.Contains(out, "fail") || !strings.Contains(out, "TODO") {
		t.Fatalf("err %v\n%s", err, out)
	}
	if exists(recordPath(dir)) || exists(filepath.Dir(recordPath(dir))) {
		t.Fatal("written")
	}
	out, err = runHost(t, "robust "+goodRecord, "task", "record", "fix-login", "--text-file", "-")
	if err == nil || !strings.Contains(out, "robust") || exists(recordPath(dir)) {
		t.Fatalf("err %v\n%s", err, out)
	}
}

func TestRecordTextFileWritesAndUndoes(t *testing.T) {
	dir, repo, _ := taskTestEnv(t)
	mergedTask(t, dir)
	tk := loadTaskFiles(t)[0]
	f := filepath.Join(dir, "rec.txt")
	writeFile(t, f, goodRecord)
	out := mustRun(t, "", "task", "record", "fix-login", "--text-file", f)
	if !strings.Contains(out, "pass") || !strings.Contains(out, recordPath(dir)) {
		t.Fatalf("%s", out)
	}
	b, err := os.ReadFile(recordPath(dir))
	if err != nil || !strings.HasPrefix(string(b), "---\ncairn: 1\nid: ") || !strings.HasSuffix(string(b), "\n---\n"+goodRecord) {
		t.Fatalf("%v\n%s", err, b)
	}
	finish := git(t, repo, "rev-parse", "main")
	obj := git(t, repo, "rev-parse", finish+":internal/auth/login.go")
	for _, want := range []string{"\ntitle: Fix login\n", "\ntype: record\n", "\nproject: api\n", "\ntask: " + tk.ID + "\n",
		"\nanchors:\n  - internal/auth/login.go at=" + finish + " obj=" + obj + "\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %q in\n%s", want, b)
		}
	}
	lastEventID(t, "knowledge.record")
	// Redo overwrites; undo brings the first one back.
	writeFile(t, f, goodRecord+"Decision: keep the cookie.\n")
	mustRun(t, "", "task", "record", "fix-login", "--text-file", f)
	if b2, _ := os.ReadFile(recordPath(dir)); !strings.Contains(string(b2), "keep the cookie") {
		t.Fatal("not redone")
	}
	mustRun(t, "", "undo")
	if b3, _ := os.ReadFile(recordPath(dir)); string(b3) != string(b) {
		t.Fatalf("undo:\n%s", b3)
	}
	mustRun(t, "", "undo")
	if exists(recordPath(dir)) {
		t.Fatal("undo of the first record left the file")
	}
}

func TestRecordPrintsBaselineSource(t *testing.T) {
	dir, repo, _ := taskTestEnv(t)
	mergedTask(t, dir)
	tk := loadTaskFiles(t)[0]
	finish := git(t, repo, "rev-parse", "main")
	if tk.FinishCommit != finish {
		t.Fatalf("finish_commit %q, want %q", tk.FinishCommit, finish)
	}
	out := mustRun(t, goodRecord, "task", "record", "fix-login", "--text-file", "-")
	if !strings.Contains(out, "baseline: "+finish[:7]+" (finish commit)") {
		t.Fatalf("%s", out)
	}
	// A task finished before finish_commit existed: its branch is gone, so
	// the base HEAD is used and said.
	tk.FinishCommit = ""
	data, err := tk.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, task.Path(testDirs(t), tk.ID), string(data))
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "later")
	out = mustRun(t, goodRecord+"Decision: keep it.\n", "task", "record", "fix-login", "--text-file", "-")
	if head := git(t, repo, "rev-parse", "main"); !strings.Contains(out, "baseline: "+head[:7]+" (base HEAD)") {
		t.Fatalf("%s", out)
	}
	// An anchor absent at the baseline is named, not written.
	out = mustRun(t, goodRecord+"Also docs/missing.md.\n", "task", "record", "fix-login", "--text-file", "-")
	if !strings.Contains(out, "not anchored: docs/missing.md") {
		t.Fatalf("%s", out)
	}
	if b, _ := os.ReadFile(recordPath(dir)); strings.Contains(string(b), "  - docs/missing.md") {
		t.Fatalf("absent anchor written:\n%s", b)
	}
}

// Records written before the knowledge module (history kind task.record,
// legacy front matter, the old default root) stay undoable, readable and
// are replaced in place by a redo.
func TestRecordLegacyRootAndOldEvents(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	mergedTask(t, dir)
	tk := loadTaskFiles(t)[0]
	d := testDirs(t)
	legacy := filepath.Join(dir, "state/cairn/records/api/fix-login.md")
	old := "---\ntask: " + tk.ID + "\nproject: api\nbranch: task/fix-login\nanchors:\n  - internal/auth/login.go\ncreated: 2026-11-23T10:00:00Z\n---\n" + goodRecord
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := commitEdits(d, "task.record", "record task fix-login", []fileEdit{{path: legacy, after: []byte(old), afterExists: true, perm: 0o644}}); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, "", "note", "ls", "--type", "record"); !strings.Contains(out, "fix-login") {
		t.Fatalf("legacy record not listed:\n%s", out)
	}
	mustRun(t, goodRecord+"Decision: keep the cookie.\n", "task", "record", "fix-login", "--text-file", "-")
	b, _ := os.ReadFile(legacy)
	// Surgical: the legacy keys keep their lines, cairn's are set or added.
	if !strings.Contains(string(b), "\ncairn: 1\n") || !strings.Contains(string(b), "\ntype: record\n") || strings.Contains(string(b), "branch:") ||
		!strings.Contains(string(b), "\ncreated: 2026-11-23T10:00:00Z\n") || exists(recordPath(dir)) {
		t.Fatalf("not replaced in the legacy root:\n%s", b)
	}
	mustRun(t, "", "undo") // knowledge.record
	if b, _ := os.ReadFile(legacy); string(b) != old {
		t.Fatalf("undo:\n%s", b)
	}
	mustRun(t, "", "undo") // the old task.record event
	if exists(legacy) {
		t.Fatal("undo of an old task.record event left the file")
	}
}

func TestRecordUsesKnowledgeRootAndBannedFromConfig(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	kb := filepath.Join(dir, "kb")
	if err := os.MkdirAll(kb, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "config/cairn/cairn.toml"), "[knowledge]\nroot = \""+kb+"\"\n[tasks]\ngate_banned = [\"Holistic\"]\n")
	mergedTask(t, dir)
	if out, err := runHost(t, goodRecord+"A holistic view.\n", "task", "record", "fix-login", "--text-file", "-"); err == nil || !strings.Contains(out, "holistic") {
		t.Fatalf("err %v\n%s", err, out)
	}
	mustRun(t, goodRecord, "task", "record", "fix-login", "--text-file", "-")
	if !exists(filepath.Join(kb, "api/fix-login.md")) || exists(recordPath(dir)) {
		t.Fatal("wrong place")
	}
}

func TestRecordEditKeepsDraftWhenEditorFails(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	mergedTask(t, dir)
	before, _ := os.ReadFile(draftPath(t, dir))
	runEditor = func(argv []string) error {
		if err := os.WriteFile(argv[len(argv)-1], []byte("half"), 0o600); err != nil {
			return err
		}
		return os.ErrInvalid
	}
	if out, err := runHost(t, "", "task", "record", "fix-login", "--edit"); err == nil {
		t.Fatalf("editor failure ignored:\n%s", out)
	}
	if after, _ := os.ReadFile(draftPath(t, dir)); string(after) != string(before) {
		t.Fatalf("draft changed: %q", after)
	}
	runEditor = func(argv []string) error {
		return os.WriteFile(argv[len(argv)-1], []byte(goodRecord), 0o600)
	}
	out := mustRun(t, "", "task", "record", "fix-login", "--edit")
	if !exists(recordPath(dir)) || !strings.Contains(out, "pass") {
		t.Fatalf("not written:\n%s", out)
	}
	if d, _ := os.ReadFile(draftPath(t, dir)); string(d) != goodRecord {
		t.Fatalf("draft not kept: %q", d)
	}
	st, _ := os.Stat(draftPath(t, dir))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestRecordWithoutDraftOrTextExplains(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	mergedTask(t, dir)
	if err := os.Remove(draftPath(t, dir)); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "task", "record", "fix-login"); err == nil || !strings.Contains(err.Error(), "--text-file") {
		t.Fatalf("err %v\n%s", err, out)
	}
}

func TestRecordCyrillicTitle(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	mustRun(t, "", "task", "new", "Починить вход", "--project", "api", "--tool", "fake", "--worktree")
	tk := loadTaskFiles(t)[0]
	if !strings.HasPrefix(tk.Slug, "task-") {
		t.Fatalf("slug %q", tk.Slug)
	}
	wt := filepath.Join(dir, "state/cairn/worktrees/api", tk.Slug)
	writeFile(t, filepath.Join(wt, "docs/заметка.md"), "x\n")
	git(t, wt, "add", ".")
	git(t, wt, "commit", "-q", "-m", "docs")
	out := mustRun(t, "", "task", "finish", tk.Slug, "--merge", "--yes")
	if !strings.Contains(out, "Changed: docs/заметка.md") {
		t.Fatalf("%s", out)
	}
	text := "Цель: починить вход.\nИзменено: docs/заметка.md.\nПроверка: go test ./...\n"
	mustRun(t, text, "task", "record", tk.Slug, "--text-file", "-")
	b, err := os.ReadFile(filepath.Join(dir, "data/cairn/knowledge/api", tk.Slug+".md"))
	if err != nil || !strings.Contains(string(b), "anchors:\n  - docs/заметка.md at=") {
		t.Fatalf("%v\n%s", err, b)
	}
	// Too long in Cyrillic words fails too.
	long := strings.Repeat("слово ", 125) + "docs/заметка.md go test"
	if _, err := runHost(t, long, "task", "record", tk.Slug, "--text-file", "-"); err == nil {
		t.Fatal("125 Cyrillic words passed")
	}
}

func TestRecordUndoWithConfiguredKnowledgeRoot(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	kb := filepath.Join(dir, "kb")
	writeFile(t, filepath.Join(dir, "config/cairn/cairn.toml"), "[knowledge]\nroot = \""+kb+"\"\n")
	mergedTask(t, dir)
	// A configured root that is missing (an unmounted vault) is never created.
	if out, err := runHost(t, goodRecord, "task", "record", "fix-login", "--text-file", "-"); err == nil || !strings.Contains(err.Error(), "mounted") || exists(kb) {
		t.Fatalf("missing root: %v\n%s", err, out)
	}
	if err := os.MkdirAll(kb, 0o755); err != nil {
		t.Fatal(err)
	}
	mustRun(t, goodRecord, "task", "record", "fix-login", "--text-file", "-")
	lastEventID(t, "knowledge.record")
	mustRun(t, "", "undo")
	if exists(filepath.Join(kb, "api/fix-login.md")) {
		t.Fatal("undo left the record")
	}
}

func TestRecordDoesNotOverwriteUsersNote(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	mergedTask(t, dir)
	for _, note := range []string{"my own note\n", "---\ncairn: 1\nid: 01JNOTEID00000000000000000\ntask: 01JZZZZZZZZZZZZZZZZZZZZZZZ\n---\nanother task's record\n"} {
		writeFile(t, recordPath(dir), note)
		if out, err := runHost(t, goodRecord, "task", "record", "fix-login", "--text-file", "-"); err == nil || !strings.Contains(err.Error(), "not overwritten") {
			t.Fatalf("err %v\n%s", err, out)
		}
		if b, _ := os.ReadFile(recordPath(dir)); string(b) != note {
			t.Fatalf("changed: %q", b)
		}
	}
}

func TestRecordEditDoesNotHoldTheTasksLock(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	mergedTask(t, dir)
	var lockErr error
	runEditor = func(argv []string) error {
		dirs, err := xdg.Resolve(os.Getenv)
		if err != nil {
			return err
		}
		unlock, err := lockTasks(context.Background(), dirs, 50*time.Millisecond)
		lockErr = err
		if err == nil {
			unlock()
		}
		return os.WriteFile(argv[len(argv)-1], []byte(goodRecord), 0o600)
	}
	mustRun(t, "", "task", "record", "fix-login", "--edit")
	if lockErr != nil {
		t.Fatalf("lock held during the editor: %v", lockErr)
	}
	if !exists(recordPath(dir)) {
		t.Fatal("not written")
	}
}

func TestKnowledgeRootRefusedWhenBroad(t *testing.T) {
	dir, _, _ := taskTestEnv(t)
	home := os.Getenv("HOME")
	for _, root := range []string{home, filepath.Dir(home), filepath.Join(dir, "state"), filepath.Join(dir, "state/cairn"), filepath.Join(home, ".ssh"), filepath.Join(home, ".ssh/x"), filepath.Join(dir, "config/cairn")} {
		writeFile(t, filepath.Join(dir, "config/cairn/cairn.toml"), "[knowledge]\nroot = \""+root+"\"\n")
		if out, err := runHost(t, "", "task", "record", "nope", "--text-file", "-"); err == nil || !strings.Contains(err.Error(), "knowledge.root") {
			t.Errorf("%s accepted: %v\n%s", root, err, out)
		}
	}
}
