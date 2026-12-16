package confighub_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/history"
)

// Another file of the event changed by hand is a conflict for that target
// only; the rest is undone and the ownership of the undone targets is put
// back as it was before the event.
func TestUndoAfterUnrelatedChangeSucceedsPerEntry(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, r.ruleFile(), "mine now\n")
	_, err = r.hs.Undo(res.Event.ID)
	var pe *history.PartialError
	if !errors.As(err, &pe) || len(pe.Conflicts) != 1 || !strings.Contains(pe.Conflicts[0], r.ruleFile()) {
		t.Fatalf("err %v", err)
	}
	if exists(r.claudeMD()) || exists(r.skillDir()) {
		t.Fatal("undoable targets not undone")
	}
	if readS(t, r.ruleFile()) != "mine now\n" {
		t.Fatal("hand edit lost")
	}
	inv := r.inv()
	if _, ok := inv.GetKey(r.claudeMD(), ""); ok {
		t.Fatal("undone block still owned")
	}
	if _, ok := inv.GetKey(r.skillDir(), ""); ok {
		t.Fatal("undone dir still owned")
	}
	if _, ok := inv.GetKey(r.ruleFile(), ""); !ok {
		t.Fatal("conflicting target's record dropped")
	}
	evs := r.events()
	if evs[0].Kind != history.KindUndo {
		t.Fatalf("undo event %+v", evs[0])
	}
	var ops []confighub.Op
	if err := json.Unmarshal(evs[0].Ops, &ops); err != nil || len(ops) != 2 {
		t.Fatalf("undo ops %s: %v", evs[0].Ops, err)
	}
}

// Hard requirement: the undo hook and restore trust the event only as far
// as it names a path a currently enabled target produces.
func TestUndoRefusesPathNoTargetProduces(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	evil := r.fh.path(".claude/evil.sh")
	writeFile(t, evil, "after\n")
	fc := history.FileChange{Path: evil, Before: []byte("rm -rf\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}
	ops, _ := json.Marshal([]confighub.Op{{Item: "user:rule.x@claude", Tool: "claude", Path: evil, Ownership: "file",
		BeforeHash: confighub.ContentHash(fc.Before), AfterHash: confighub.ContentHash(fc.After), BeforeExists: true, AfterExists: true}})
	ev, err := r.hs.AppendOps("config.apply", "x", []history.FileChange{fc}, ops)
	if err != nil {
		t.Fatal(err)
	}
	for name, op := range map[string]func(string) (history.Event, error){"undo": r.hs.Undo, "restore": r.hs.Restore} {
		if _, err := op(ev.ID); err == nil || !strings.Contains(err.Error(), "no enabled target") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if readS(t, evil) != "after\n" {
		t.Fatal("written")
	}
	// The hook itself refuses too, even without the store's guard.
	hook := confighub.UndoHook(r.e, loadDescs(t, r.e))
	if _, err := hook(ev, func(string) ([]byte, bool, error) { return []byte("after\n"), true, nil }); err == nil {
		t.Fatal("hook accepted a path no target produces")
	}
	// A path in a .git directory below a project root is refused.
	if err := confighub.CheckUndoPath(r.e, loadDescs(t, r.e), filepath.Join(r.fh.Home, ".claude", ".git", "config")); err == nil {
		t.Fatal(".git path accepted")
	}
}

// A tool base removed after the apply: undo refuses and never recreates it.
func TestUndoRefusesMissingBase(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	base := r.fh.path(".gemini/config")
	if err := os.RemoveAll(base); err != nil {
		t.Fatal(err)
	}
	if _, err := r.hs.Undo(res.Event.ID); err == nil {
		t.Fatal("undo with a missing base succeeded")
	}
	if exists(base) {
		t.Fatal("base recreated")
	}
	if !exists(r.claudeMD()) {
		t.Fatal("partially undone despite the refusal")
	}
}

// An event recorded without ops (before the hook existed) is undone whole
// file, still only for paths a target produces.
func TestUndoEventWithoutOpsWholeFile(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	cur := readS(t, r.claudeMD())
	ev, err := r.hs.Append("config.apply", "old", []history.FileChange{{Path: r.claudeMD(), Before: []byte("old\n"), After: []byte(cur), BeforeExists: true, AfterExists: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.hs.Undo(ev.ID); err != nil || readS(t, r.claudeMD()) != "old\n" {
		t.Fatalf("%v %q", err, readS(t, r.claudeMD()))
	}
}
