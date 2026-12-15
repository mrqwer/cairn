package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/trash"
)

// purgeEnv is agentsTestEnv with one conversation whose transcript (a
// file under the temp HOME's tool dir) it returns.
func purgeEnv(t *testing.T) (dir, tool string, c conv.Conversation, transcript string, content []byte) {
	t.Helper()
	dir, _, tool = agentsTestEnv(t)
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "keep me")
	c = onlyConv(t, dir)
	transcript = filepath.Join(dir, ".fake/projects/p", c.NativeID+".jsonl")
	content = []byte(`{"type":"user","text":"irreplaceable"}` + "\n")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := testStore(dir).Update(c.ID, func(r *conv.Conversation) error { r.TranscriptRef = transcript; return nil }); err != nil {
		t.Fatal(err)
	}
	return dir, tool, onlyConv(t, dir), transcript, content
}

func setInteractive(t *testing.T, on bool) {
	t.Helper()
	old := interactive
	t.Cleanup(func() { interactive = old })
	interactive = func(io.Reader) bool { return on }
}

func trashItems(t *testing.T, dir string) []trash.Item {
	t.Helper()
	its, err := trash.List(filepath.Join(dir, "state/cairn/trash"))
	if err != nil {
		t.Fatal(err)
	}
	return its
}

func sameFile(t *testing.T, path string, want []byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != string(want) {
		t.Fatalf("transcript %s: %q %v", path, b, err)
	}
}

// Acceptance #8: agent rm without --purge leaves the transcript byte
// identical (its mtime too); --purge then cairn undo restores it.
func TestRmLeavesTranscriptByteIdentical(t *testing.T) {
	dir, _, c, transcript, content := purgeEnv(t)
	before, _ := os.Stat(transcript)
	out := mustRun(t, "", "agent", "rm", c.ID)
	if !strings.Contains(out, "transcript is untouched") {
		t.Fatalf("out:\n%s", out)
	}
	sameFile(t, transcript, content)
	if after, _ := os.Stat(transcript); !after.ModTime().Equal(before.ModTime()) || after.Mode() != before.Mode() {
		t.Fatal("transcript touched")
	}
	if len(trashItems(t, dir)) != 0 {
		t.Fatal("rm without --purge used the trash")
	}
	// The tombstone: hidden, but its native id stays known to imports.
	if ids, _ := testStore(dir).NativeIDs("fake"); !ids[c.NativeID] {
		t.Fatal("tombstone lost: an import would bring it back")
	}
}

func TestPurgeThenUndoRestoresTranscript(t *testing.T) {
	dir, _, c, transcript, content := purgeEnv(t)
	setInteractive(t, false)
	if out, err := runHost(t, "", "agent", "rm", c.ID, "--purge"); err == nil {
		t.Fatalf("purge without confirmation:\n%s", out)
	}
	sameFile(t, transcript, content)
	onlyConv(t, dir)

	out := mustRun(t, "", "agent", "rm", c.ID, "--purge", "--yes")
	if !strings.Contains(out, "trash") || !strings.Contains(out, "cairn undo") {
		t.Fatalf("out:\n%s", out)
	}
	if _, err := os.Stat(transcript); !os.IsNotExist(err) {
		t.Fatalf("transcript still in place: %v", err)
	}
	its := trashItems(t, dir)
	if len(its) != 1 || its[0].Path != transcript || its[0].Conv != c.ID || its[0].Event == "" {
		t.Fatalf("trash %+v", its)
	}
	if ls := mustRun(t, "", "system", "trash", "ls"); !strings.Contains(ls, its[0].ID) || !strings.Contains(ls, transcript) {
		t.Fatalf("trash ls:\n%s", ls)
	}
	if l, _ := testStore(dir).List(conv.Filter{Archived: true}); len(l) != 0 {
		t.Fatalf("still listed: %+v", l)
	}
	if _, err := runHost(t, "", "history", "restore", its[0].Event); err == nil {
		t.Fatal("a purge was done again from history")
	}

	mustRun(t, "", "undo")
	sameFile(t, transcript, content)
	if back := onlyConv(t, dir); back.ID != c.ID || back.Name != "keep me" {
		t.Fatalf("after undo %+v", back)
	}
	if !strings.Contains(projectText(t, dir), c.ID) {
		t.Fatal("binding not restored by undo")
	}
	if len(trashItems(t, dir)) != 0 {
		t.Fatal("entry left in the trash")
	}
}

func TestPurgeTypedConfirm(t *testing.T) {
	dir, _, c, transcript, content := purgeEnv(t)
	setInteractive(t, true)
	out := mustRun(t, "nope\n", "agent", "rm", c.ID, "--purge")
	if !strings.Contains(out, "Type "+confirmWord(c)) || !strings.Contains(out, "nothing removed") {
		t.Fatalf("out:\n%s", out)
	}
	sameFile(t, transcript, content)
	onlyConv(t, dir)
	// The old spelling is --purge now: to the trash, never unlinked.
	mustRun(t, strings.ToUpper(confirmWord(c))+"\n", "agent", "rm", c.ID, "--transcript")
	if its := trashItems(t, dir); len(its) != 1 {
		t.Fatalf("trash %+v", its)
	}
	b, err := os.ReadFile(filepath.Join(dir, "state/cairn/trash", trashItems(t, dir)[0].ID, filepath.Base(transcript)))
	if err != nil || string(b) != string(content) {
		t.Fatalf("trashed copy %q %v", b, err)
	}
}

func TestPurgeNeedsATranscript(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	mustRun(t, "", "agent", "new", "fake", "--project", "demo")
	c := onlyConv(t, dir)
	if out, err := runHost(t, "", "agent", "rm", c.ID, "--purge", "--yes"); err == nil || !strings.Contains(out+err.Error(), "nothing removed") {
		t.Fatalf("err=%v out=%s", err, out)
	}
	onlyConv(t, dir)
}

func TestRmNativeNeedsPurgeAndTypedConfirm(t *testing.T) {
	dir, tool, c, transcript, _ := purgeEnv(t)
	if _, err := runHost(t, "", "agent", "rm", c.ID, "--native", "--yes"); err == nil {
		t.Fatal("--native without --purge accepted")
	}
	setInteractive(t, false)
	out, err := runHost(t, "", "agent", "rm", c.ID, "--purge", "--native", "--yes")
	if err == nil || !strings.Contains(out, "not undoable") {
		t.Fatalf("native delete without a typed confirmation: err=%v\n%s", err, out)
	}
	if strings.Contains(toolLog(t, tool), "delete") {
		t.Fatal("delete command ran")
	}
	onlyConv(t, dir)
	setInteractive(t, true)
	out = mustRun(t, confirmWord(c)+"\n", "agent", "rm", c.ID, "--purge", "--native", "--yes")
	if !strings.Contains(toolLog(t, tool), "delete\n  "+c.NativeID) || !strings.Contains(out, "not undoable") {
		t.Fatalf("delete not run:\n%s\n%s", toolLog(t, tool), out)
	}
	if _, err := os.Stat(transcript); !os.IsNotExist(err) || len(trashItems(t, dir)) != 1 {
		t.Fatal("transcript not in the trash before the native delete")
	}
}

func TestTrashRestoreThenUndoBringsRecord(t *testing.T) {
	dir, _, c, transcript, content := purgeEnv(t)
	mustRun(t, "", "agent", "rm", c.ID, "--purge", "--yes")
	it := trashItems(t, dir)[0]
	out := mustRun(t, "", "system", "trash", "restore", it.ID)
	if !strings.Contains(out, "cairn undo "+it.Event) {
		t.Fatalf("out:\n%s", out)
	}
	sameFile(t, transcript, content)
	// A file the owner wrote there since is never overwritten.
	mustRun(t, "", "undo") // undoes the restore: back to the trash
	if _, err := os.Stat(transcript); !os.IsNotExist(err) || len(trashItems(t, dir)) != 1 {
		t.Fatal("undo of trash restore did not move it back")
	}
	if err := os.WriteFile(transcript, []byte("new work"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runHost(t, "", "system", "trash", "restore", it.ID); err == nil {
		t.Fatal("restored over another file")
	}
	sameFile(t, transcript, []byte("new work"))
	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "system", "trash", "restore", it.ID)
	mustRun(t, "", "undo", it.Event)
	sameFile(t, transcript, content)
	if back := onlyConv(t, dir); back.ID != c.ID {
		t.Fatalf("record not back: %+v", back)
	}
}

func TestTrashEmptyAsksAndCannotBeUndone(t *testing.T) {
	dir, _, c, _, _ := purgeEnv(t)
	mustRun(t, "", "agent", "rm", c.ID, "--purge", "--yes")
	setInteractive(t, false)
	if out, err := runHost(t, "", "system", "trash", "empty"); err == nil || !strings.Contains(out, "not undoable") {
		t.Fatalf("emptied without confirmation: %v\n%s", err, out)
	}
	if len(trashItems(t, dir)) != 1 {
		t.Fatal("trash emptied without confirmation")
	}
	setInteractive(t, true)
	mustRun(t, "n\n", "system", "trash", "empty")
	if len(trashItems(t, dir)) != 1 {
		t.Fatal("emptied after no")
	}
	mustRun(t, "", "system", "trash", "empty", "--yes")
	if len(trashItems(t, dir)) != 0 {
		t.Fatal("not emptied")
	}
	if out, err := runHost(t, "", "undo"); err == nil || !strings.Contains(out+err.Error(), "cannot be undone") {
		t.Fatalf("undo of empty: %v\n%s", err, out)
	}
	if out := mustRun(t, "", "system", "trash", "ls"); !strings.Contains(out, "empty") {
		t.Fatalf("ls:\n%s", out)
	}
}

func TestRmExpectRev(t *testing.T) {
	dir, _, c, transcript, content := purgeEnv(t)
	mustRun(t, "", "agent", "name", c.ID, "renamed")
	_, err := runHost(t, "", "agent", "rm", c.ID, "--purge", "--yes", "--expect-rev", conv.Rev(c))
	if ce, ok := err.(*ChangedError); !ok || ce.ExitCode() != 3 {
		t.Fatalf("want exit 3, got %v", err)
	}
	sameFile(t, transcript, content)
	if len(trashItems(t, dir)) != 0 {
		t.Fatal("trashed despite the conflict")
	}
	mustRun(t, "", "agent", "rm", c.ID, "--expect-rev", conv.Rev(onlyConv(t, dir)))
}

func TestDoctorShowsTrashOnlyWhenUsed(t *testing.T) {
	_, _, c, _, _ := purgeEnv(t)
	if len(trashChecks()) != 0 {
		t.Fatal("an empty trash adds a doctor check")
	}
	mustRun(t, "", "agent", "rm", c.ID, "--purge", "--yes")
	cs := trashChecks()
	if len(cs) != 1 {
		t.Fatalf("checks %v", cs)
	}
	if r := cs[0].Run(context.Background()); !strings.Contains(r.Evidence, "1 transcript") || !strings.Contains(r.Fix, "trash empty") {
		t.Fatalf("result %+v", r)
	}
}
