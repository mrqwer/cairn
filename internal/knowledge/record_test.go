package knowledge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
)

const recTaskID = "01JABCDEFGHJKMNPQRSTVWXYZ0"

const goodRecordText = "Goal: stop 502s.\nChanged: internal/db/pool.go, docs/gone.md.\nVerify: go test ./internal/db\nLinks: branch task/fix-login\n"

// recordRepo is a repo with internal/db/pool.go committed on main; the
// returned commit is that one (the "finish commit").
func recordRepo(t *testing.T) (*testRepo, string) {
	t.Helper()
	r := newTestRepo(t)
	r.write("internal/db/pool.go", "package db\n")
	return r, r.commit("pool")
}

func recTask(repo string) task.Task {
	return task.Task{ID: recTaskID, Title: "Fix login", Slug: "fix-login", Project: "demo",
		Status: task.StatusDone, Isolation: task.IsolationHere, CreatedAt: fixedNow,
		Repos: []task.Repo{{Repo: repo, Branch: "task/fix-login", Base: "main"}}}
}

func prepRecord(t *testing.T, s Store, tk task.Task, convs []string, text, commit string, extra ...string) Edit {
	t.Helper()
	e, err := PrepareRecord(context.Background(), s, tk, convs, text, commit, extra...)
	if err != nil {
		t.Fatalf("prepare record: %v", err)
	}
	return e
}

func TestPrepareRecordManagedFrontmatter(t *testing.T) {
	r, finish := recordRepo(t)
	// HEAD moves on after the finish: the anchor is still taken at the
	// finish commit.
	r.write("internal/db/pool.go", "package db // later\n")
	r.commit("later")
	s, h := writeStore(t, Project{ID: "demo", Root: r.Dir})
	e := prepRecord(t, s, recTask(r.Dir), []string{"01JCONVERSATION00000000000"}, goodRecordText, finish)
	if e.Verb != VerbRecord || e.Ref != "demo/fix-login.md" || e.BeforeExists || !e.AfterExists {
		t.Fatalf("edit %+v", e)
	}
	if len(e.Messages) != 1 || !strings.Contains(e.Messages[0], "docs/gone.md") || !strings.Contains(e.Messages[0], "not present at") {
		t.Fatalf("messages %q", e.Messages)
	}
	apply(t, s, h, e)
	got := readNote(t, s, "demo/fix-login.md")
	fm := ParseFrontmatter([]byte(got))
	for k, want := range map[string]string{"cairn": "1", "title": "Fix login", "type": "record", "project": "demo",
		"task": recTaskID, "created": "2026-12-04T10:00:00Z", "updated": "2026-12-04T10:00:00Z"} {
		if v := scalar(fm, k); v != want {
			t.Errorf("%s = %q, want %q\n%s", k, v, want, got)
		}
	}
	if !ValidNoteID(scalar(fm, "id")) {
		t.Errorf("id %q", scalar(fm, "id"))
	}
	if c := list(fm, "conversations"); len(c) != 1 || c[0] != "01JCONVERSATION00000000000" {
		t.Errorf("conversations %q", c)
	}
	if hasKey(fm, "branch") {
		t.Error("legacy branch key written")
	}
	as := list(fm, "anchors") // internal/db/pool.go and internal/db (from "go test ./internal/db")
	if len(as) != 2 {
		t.Fatalf("anchors %q", as)
	}
	a, err := ParseAnchor(as[0])
	if err != nil || a.Path != "internal/db/pool.go" || a.Commit != finish || a.Object != r.git("rev-parse", finish+":internal/db/pool.go") {
		t.Fatalf("anchor %+v %v", a, err)
	}
	if !strings.HasSuffix(got, "---\n"+goodRecordText) {
		t.Fatalf("body:\n%s", got)
	}
	n := ParseNote("demo/fix-login.md", []byte(got), FileMeta{}, []string{"demo"})
	if !n.Managed || n.Type != TypeRecord || n.Task != recTaskID {
		t.Fatalf("note %+v", n.Summary)
	}
	evs := events(t, h)
	if len(evs) != 1 || evs[0].Kind != "knowledge.record" {
		t.Fatalf("events %+v", evs)
	}
}

// A body that starts with its own "---" block stays body.
func TestPrepareRecordBodyLooksLikeFrontmatter(t *testing.T) {
	r, finish := recordRepo(t)
	s, h := writeStore(t, Project{ID: "demo", Root: r.Dir})
	text := "---\ntask: 01JZZZZZZZZZZZZZZZZZZZZZZZ\n---\n" + goodRecordText
	apply(t, s, h, prepRecord(t, s, recTask(r.Dir), nil, text, finish))
	got := readNote(t, s, "demo/fix-login.md")
	if scalar(ParseFrontmatter([]byte(got)), "task") != recTaskID || !strings.HasSuffix(got, "\n---\n"+text) {
		t.Fatalf("%s", got)
	}
}

func TestPrepareRecordRedoKeepsID(t *testing.T) {
	r, finish := recordRepo(t)
	s, h := writeStore(t, Project{ID: "demo", Root: r.Dir})
	tk := recTask(r.Dir)
	apply(t, s, h, prepRecord(t, s, tk, nil, goodRecordText, finish))
	first := readNote(t, s, "demo/fix-login.md")
	// A key the user added in Obsidian survives the redo.
	withTag := strings.Replace(first, "cairn: 1\n", "cairn: 1\nmine: kept\n", 1)
	put(t, s.Root.Resolved, "demo/fix-login.md", withTag)
	s.Now = func() time.Time { return fixedNow.Add(time.Hour) }
	e := prepRecord(t, s, tk, nil, goodRecordText+"Decision: keep the pool at 20.\n", finish)
	if !e.BeforeExists || string(e.Before) != withTag {
		t.Fatalf("before %q", e.Before)
	}
	apply(t, s, h, e)
	second := readNote(t, s, "demo/fix-login.md")
	f1, f2 := ParseFrontmatter([]byte(first)), ParseFrontmatter([]byte(second))
	if scalar(f1, "id") == "" || scalar(f1, "id") != scalar(f2, "id") {
		t.Fatalf("id changed:\n%s\n%s", first, second)
	}
	if scalar(f2, "created") != "2026-12-04T10:00:00Z" || scalar(f2, "updated") != "2026-12-04T11:00:00Z" || scalar(f2, "mine") != "kept" {
		t.Fatalf("keys:\n%s", second)
	}
	if !strings.Contains(second, "keep the pool at 20") || strings.Count(second, "Goal:") != 1 {
		t.Fatalf("body:\n%s", second)
	}
	// The same text again changes nothing (not even updated).
	s.Now = func() time.Time { return fixedNow.Add(2 * time.Hour) }
	e = prepRecord(t, s, tk, nil, goodRecordText+"Decision: keep the pool at 20.\n", finish)
	if _, err := s.Apply(context.Background(), e, h); !errors.Is(err, ErrUnchanged) {
		t.Fatalf("redo of the same text: %v", err)
	}
}

func TestPrepareRecordReplacesLegacySameTask(t *testing.T) {
	r, finish := recordRepo(t)
	s, h := writeStore(t, Project{ID: "demo", Root: r.Dir})
	legacy := "---\ntask: " + recTaskID + "\nproject: demo\nbranch: task/fix-login\nanchors:\n  - internal/db/pool.go\ncreated: 2026-11-23T10:00:00Z\n---\nold text\n"
	put(t, s.Root.Resolved, "demo/fix-login.md", legacy)
	e := prepRecord(t, s, recTask(r.Dir), nil, goodRecordText, finish)
	ev := apply(t, s, h, e)
	got := readNote(t, s, "demo/fix-login.md")
	fm := ParseFrontmatter([]byte(got))
	if scalar(fm, "cairn") != "1" || !ValidNoteID(scalar(fm, "id")) || scalar(fm, "type") != "record" || hasKey(fm, "branch") {
		t.Fatalf("not managed:\n%s", got)
	}
	if scalar(fm, "created") != "2026-11-23T10:00:00Z" || strings.Contains(got, "old text") {
		t.Fatalf("created/body:\n%s", got)
	}
	a, err := ParseAnchor(list(fm, "anchors")[0])
	if err != nil || a.Commit != finish {
		t.Fatalf("anchor %+v %v", a, err)
	}
	// Undo brings the legacy record back byte for byte.
	if _, err := h.Undo(ev.ID); err != nil {
		t.Fatal(err)
	}
	if readNote(t, s, "demo/fix-login.md") != legacy {
		t.Fatal("undo did not restore the legacy record")
	}
}

// A legacy root (<State>/records) is written in place.
func TestPrepareRecordInLegacyRoot(t *testing.T) {
	r, finish := recordRepo(t)
	d := testDirs(t)
	old := filepath.Join(d.State, "records")
	put(t, old, "demo/other.md", "---\ntask: 01JZZZZZZZZZZZZZZZZZZZZZZZ\nanchors: []\n---\nx\n")
	s, err := NewStore(d, config.Knowledge{StaleLines: 10}, []Project{{ID: "demo", Root: r.Dir}})
	if err != nil || !s.Root.Legacy {
		t.Fatalf("%+v %v", s.Root, err)
	}
	s.Now = func() time.Time { return fixedNow }
	h := history.Store{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(d.State, "history.jsonl"),
		AllowedRoots: []string{old}, Confined: []string{old}}
	apply(t, s, h, prepRecord(t, s, recTask(r.Dir), nil, goodRecordText, finish))
	if _, err := os.Stat(filepath.Join(old, "demo/fix-login.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d.Data, "knowledge")); err == nil {
		t.Fatal("the new default root was created")
	}
}

func TestPrepareRecordRefusesOtherNote(t *testing.T) {
	r, finish := recordRepo(t)
	s, _ := writeStore(t, Project{ID: "demo", Root: r.Dir})
	for _, body := range []string{
		"my own note\n",
		"---\ncairn: 1\nid: 01JNOTEID00000000000000000\ntask: 01JZZZZZZZZZZZZZZZZZZZZZZZ\n---\nother task\n",
		"---\ntask: 01JZZZZZZZZZZZZZZZZZZZZZZZ\nanchors: []\n---\nlegacy of another task\n",
	} {
		put(t, s.Root.Resolved, "demo/fix-login.md", body)
		_, err := PrepareRecord(context.Background(), s, recTask(r.Dir), nil, goodRecordText, finish)
		if err == nil || !strings.Contains(err.Error(), "not overwritten") {
			t.Fatalf("%q: %v", body, err)
		}
		if readNote(t, s, "demo/fix-login.md") != body {
			t.Fatal("changed")
		}
	}
}

func TestPrepareRecordGateFails(t *testing.T) {
	r, finish := recordRepo(t)
	s, _ := writeStore(t, Project{ID: "demo", Root: r.Dir})
	long := strings.TrimSpace(strings.Repeat("word ", 130)) + " internal/db/pool.go go test"
	for _, text := range []string{"Goal: TODO", "robust fix internal/db/pool.go go test", long, goodRecordText + "A holistic view.\n"} {
		_, err := PrepareRecord(context.Background(), s, recTask(r.Dir), nil, text, finish, "Holistic")
		if !errors.Is(err, ErrGate) {
			t.Fatalf("%q: %v", text, err)
		}
	}
	if entries, _ := os.ReadDir(s.Root.Resolved); len(entries) != 0 {
		t.Fatalf("written: %v", entries)
	}
}

// Moved from task/record_test.go: a task's id, slug or project can never
// lead the record out of the root.
func TestPrepareRecordNoTraversal(t *testing.T) {
	r, finish := recordRepo(t)
	s, _ := writeStore(t, Project{ID: "demo", Root: r.Dir})
	for _, mut := range []func(*task.Task){
		func(t *task.Task) { t.Slug = "../../evil" },
		func(t *task.Task) { t.Slug = ".." },
		func(t *task.Task) { t.Project = "../x" },
		func(t *task.Task) { t.Project = "a/b" },
		func(t *task.Task) { t.ID = "../x" },
	} {
		tk := recTask(r.Dir)
		mut(&tk)
		if e, err := PrepareRecord(context.Background(), s, tk, nil, goodRecordText, finish); err == nil {
			t.Errorf("%+v prepared at %s", tk, e.Ref)
		}
	}
	if entries, _ := os.ReadDir(s.Root.Resolved); len(entries) != 0 {
		t.Fatalf("written: %v", entries)
	}
}

func TestRecordBaselineFallbacks(t *testing.T) {
	gone := strings.Repeat("ab", 20)
	for _, c := range []struct {
		name, finish string
		deleteBranch bool
		want         string // "finish", "tip" or "base"
		wantSource   string
	}{
		{"finish commit", "finish", false, "base", "finish commit"},
		{"branch tip", "", false, "tip", "branch tip"},
		{"base HEAD", "", true, "base", "base HEAD"},
		{"finish commit gone, branch kept", gone, false, "tip", "branch tip"},
		{"finish commit gone, branch deleted", gone, true, "base", "base HEAD"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// A repo of its own per case: no case depends on another.
			r, base := recordRepo(t)
			g := task.Git{R: execx.OSRunner{}, Dir: r.Dir}
			r.git("branch", "task/fix-login")
			r.git("switch", "-q", "task/fix-login")
			r.write("b.go", "package b\n")
			tip := r.commit("on the branch")
			r.git("switch", "-q", "main")
			if c.deleteBranch {
				r.git("branch", "-q", "-D", "task/fix-login")
			}
			tk := recTask(r.Dir)
			tk.FinishCommit = c.finish
			if c.finish == "finish" {
				tk.FinishCommit = base
			}
			want := map[string]string{"base": base, "tip": tip}[c.want]
			commit, source := RecordBaseline(g, tk)
			if commit != want || source != c.wantSource {
				t.Fatalf("got %s (%s), want %s (%s)", commit, source, want, c.wantSource)
			}
		})
	}
}

// A baseline that cannot be taken never refuses the record: the anchors are
// written without a baseline (state unknown) and named in the messages.
func TestPrepareRecordKeepsUnbaselinedAnchors(t *testing.T) {
	empty := newTestRepo(t) // no commits
	empty.write("internal/db/pool.go", "package db\n")
	s, h := writeStore(t, Project{ID: "demo", Root: empty.Dir})
	e, err := PrepareRecord(context.Background(), s, recTask(empty.Dir), nil, goodRecordText, "")
	if err != nil {
		t.Fatalf("record refused: %v", err)
	}
	if !strings.Contains(strings.Join(e.Messages, "\n"), "unbaselined: internal/db/pool.go") {
		t.Fatalf("messages %q", e.Messages)
	}
	apply(t, s, h, e)
	n := ParseNote(e.Ref, []byte(readNote(t, s, e.Ref)), FileMeta{}, []string{"demo"})
	if len(n.Anchors) == 0 {
		t.Fatalf("anchors dropped:\n%s", readNote(t, s, e.Ref))
	}
	for _, a := range n.Anchors {
		if a.State != "unknown" || a.Commit != "" {
			t.Fatalf("anchor %+v", a)
		}
	}
}

// A task in a repo that is not the project's primary repo (task --repo):
// the record is written, its anchors bare (unknown), with a message; a task
// on the primary repo is baselined as usual.
func TestPrepareRecordTaskOnSecondRepoIsUnbaselined(t *testing.T) {
	primary, pfinish := recordRepo(t)
	other := &testRepo{t: t, Dir: t.TempDir()}
	other.git("init", "-q", "-b", "main")
	other.write("internal/db/pool.go", "package db // other\n")
	finish := other.commit("other")
	s, h := writeStore(t, Project{ID: "demo", Root: primary.Dir})
	e, err := PrepareRecord(context.Background(), s, recTask(other.Dir), nil, goodRecordText, finish)
	if err != nil {
		t.Fatalf("record refused: %v", err)
	}
	if !strings.Contains(strings.Join(e.Messages, "\n"), "unbaselined: internal/db/pool.go: task repo is not the project's primary repo") {
		t.Fatalf("messages %q", e.Messages)
	}
	apply(t, s, h, e)
	got := readNote(t, s, e.Ref)
	if !strings.Contains(got, "anchors:\n  - internal/db/pool.go\n") || strings.Contains(got, "at=") {
		t.Fatalf("anchors not bare:\n%s", got)
	}
	// The same task on the primary repo: baselined at its finish commit.
	s2, h2 := writeStore(t, Project{ID: "demo", Root: primary.Dir})
	e2 := prepRecord(t, s2, recTask(primary.Dir), nil, goodRecordText, pfinish)
	apply(t, s2, h2, e2)
	a, err := ParseAnchor(list(ParseFrontmatter([]byte(readNote(t, s2, e2.Ref))), "anchors")[0])
	if err != nil || a.Commit != pfinish || a.Object == "" {
		t.Fatalf("anchor %+v %v", a, err)
	}
}

// An unregistered project keeps its anchors, as bare paths (unknown).
func TestPrepareRecordUnregisteredProjectKeepsAnchors(t *testing.T) {
	r, finish := recordRepo(t)
	s, h := writeStore(t) // no projects
	e := prepRecord(t, s, recTask(r.Dir), nil, goodRecordText, finish)
	apply(t, s, h, e)
	got := readNote(t, s, e.Ref)
	if !strings.Contains(got, "anchors:\n  - internal/db/pool.go\n") {
		t.Fatalf("anchors not kept bare:\n%s", got)
	}
	if !strings.Contains(strings.Join(e.Messages, "\n"), "not registered") {
		t.Fatalf("messages %q", e.Messages)
	}
}

// A hand-written note of the same task that is not its record is never
// overwritten by a redo.
func TestPrepareRecordRefusesSameTaskNonRecord(t *testing.T) {
	r, finish := recordRepo(t)
	s, _ := writeStore(t, Project{ID: "demo", Root: r.Dir})
	for _, body := range []string{
		"---\ncairn: 1\nid: 01JNOTEID00000000000000000\ntype: decision\ntask: " + recTaskID + "\n---\nmy decision\n",
		"---\ncairn: 1\nid: 01JNOTEID00000000000000000\ntask: " + recTaskID + "\n---\nno type\n",
		"---\ntask: " + recTaskID + "\n---\nforeign, not a legacy record (no anchors)\n",
	} {
		put(t, s.Root.Resolved, "demo/fix-login.md", body)
		_, err := PrepareRecord(context.Background(), s, recTask(r.Dir), nil, goodRecordText, finish)
		if err == nil || !strings.Contains(err.Error(), "not overwritten") {
			t.Fatalf("%q: %v", body, err)
		}
		if readNote(t, s, "demo/fix-login.md") != body {
			t.Fatal("changed")
		}
	}
}
