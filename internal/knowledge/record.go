package knowledge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// ErrGate means a task record fails a check of the quality gate; nothing
// is written.
var ErrGate = errors.New("the record does not pass the quality gate")

// Sources of a record's baseline commit, as RecordBaseline reports them.
const (
	BaselineFinish = "finish commit"
	BaselineBranch = "branch tip"
	BaselineBase   = "base HEAD"
	BaselineHEAD   = "HEAD"
)

// RecordBaseline is the commit a task's record anchors are taken at: the
// task's finish_commit, else the tip of its branch while that exists, else
// the HEAD of its base branch (tasks finished before finish_commit). A
// commit that no longer resolves is skipped. When nothing resolves it
// returns "" (the repo's HEAD) with source BaselineHEAD.
func RecordBaseline(g task.Git, t task.Task) (commit, source string) {
	if len(t.Repos) == 0 {
		return "", BaselineHEAD
	}
	r := t.Repos[0]
	g.Dir = r.Repo
	if t.FinishCommit != "" {
		if c, err := g.ResolveCommit(t.FinishCommit); err == nil {
			return c, BaselineFinish
		}
	}
	if ok, err := g.BranchExists(r.Branch); err == nil && ok {
		if c, err := g.ResolveCommit("refs/heads/" + r.Branch); err == nil {
			return c, BaselineBranch
		}
	}
	if r.Base != "" {
		ref := r.Base
		if ok, err := g.BranchExists(r.Base); err == nil && ok {
			ref = "refs/heads/" + r.Base
		}
		if c, err := g.ResolveCommit(ref); err == nil {
			return c, BaselineBase
		}
	}
	return "", BaselineHEAD
}

// PrepareRecord computes the record note of the finished task t: text must
// pass the quality gate (task.Gate with the extra banned phrases), else
// ErrGate. The note is <project>/<slug>.md; a file there is replaced only
// when it is a record of the same task (managed or legacy M2), else the
// record is refused and the file left alone. The note is managed: cairn: 1,
// id (kept on a redo), title, type record, project, task, conversations,
// and the anchors task.Anchors finds in text, baselined at commit ("" is
// HEAD). Anchors that cannot be taken there are named in Messages. Keys the
// user added to an earlier record, and its created time, are kept; a redo
// with the same text changes nothing. Nothing is written: Apply commits it.
func PrepareRecord(ctx context.Context, s Store, t task.Task, convIDs []string, text, commit string, extra ...string) (Edit, error) {
	if err := t.Validate(); err != nil {
		return Edit{}, fmt.Errorf("task is not valid: %w", err)
	}
	var bad []string
	for _, c := range task.Gate(text, extra...) {
		if !c.OK {
			bad = append(bad, c.Text)
		}
	}
	if len(bad) > 0 {
		return Edit{}, fmt.Errorf("%w: %s", ErrGate, strings.Join(bad, "; "))
	}
	for _, id := range convIDs {
		if !conv.ValidID(id) {
			return Edit{}, fmt.Errorf("%w: invalid conversation id %q", ErrInvalid, ui.SafeLine(id))
		}
	}
	rel := t.Project + "/" + t.Slug + ".md"
	if err := fsx.CleanRel(rel); err != nil {
		return Edit{}, err
	}
	if !s.indexed(rel) {
		return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrNotIndexed)
	}
	before, _, err := s.FS.ReadFileBeneath(s.Root.Resolved, rel, max(s.maxRead(), MaxWrite))
	exists := err == nil
	switch {
	case exists, errors.Is(err, fs.ErrNotExist):
	case errors.Is(err, fsx.ErrTooLarge):
		return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrTooLarge)
	default:
		return Edit{}, err
	}
	if len(before) > MaxWrite {
		return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrTooLarge)
	}
	fm := ParseFrontmatter(before)
	if exists && !isRecordOf(rel, before, fm, t.ID) {
		return Edit{}, fmt.Errorf("%s exists and is not the record of task %s (only a type: record note of the task, or an M2 record, is replaced); not overwritten",
			ui.SafeLine(filepath.Join(s.Root.Path, filepath.FromSlash(rel))), t.ID)
	}

	anchors, msgs := s.recordAnchors(ctx, t, text, commit)
	managed := exists && isManaged(fm)
	id := scalar(fm, "id")
	if !managed || !ValidNoteID(id) {
		id = conv.NewID(s.now(), nil)
	}
	stamp := s.stamp()
	created := scalar(fm, "created")
	if _, ok := parseTime(created); !ok {
		created = stamp
	}
	set := []KV{
		{"cairn", Value{Scalar: "1"}}, {"id", Value{Scalar: id}},
		{"title", Value{Scalar: t.Title}}, {"type", Value{Scalar: TypeRecord}},
		{"project", Value{Scalar: t.Project}}, {"task", Value{Scalar: t.ID}},
	}
	var del []string
	if len(convIDs) > 0 {
		set = append(set, KV{"conversations", Value{List: convIDs, IsList: true}})
	} else {
		del = append(del, "conversations")
	}
	if len(anchors) > 0 {
		set = append(set, KV{"anchors", Value{List: anchors, IsList: true}})
	} else {
		del = append(del, "anchors")
	}
	if exists && !managed {
		del = append(del, "branch") // a legacy M2 key the managed note does not use
	}
	set = append(set, KV{"created", Value{Scalar: created}})

	// The body is the text alone, below a frontmatter of cairn's (a fresh
	// empty block for a new note, so a body starting with "---" stays body).
	head := []byte("---\n---\n")
	if exists {
		head = before[:fm.BodyOffset]
	}
	data := append(append([]byte{}, head...), strings.TrimRight(text, " \t\r\n")+"\n"...)
	build := func(updated string) ([]byte, error) {
		return SetKeys(data, append(append([]KV{}, set...), KV{"updated", Value{Scalar: updated}}), del)
	}
	e := Edit{Verb: VerbRecord, Ref: rel, Summary: "record task " + t.Slug,
		Before: before, BeforeExists: exists, AfterExists: true, Messages: msgs}
	if old := scalar(fm, "updated"); managed && old != "" {
		if same, err := build(old); err == nil && bytes.Equal(same, before) {
			e.After = before
			return e, nil
		}
	}
	if e.After, err = build(stamp); err != nil {
		return Edit{}, err
	}
	if len(e.After) > MaxWrite {
		return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrTooLarge)
	}
	return e, nil
}

// recordAnchors are the anchors of a record text, baselined at commit in
// the project's primary repo, with a message for each reference not anchored (absent
// at commit: left out) or unbaselined (unregistered project, git failure:
// kept without a baseline, so it reads as unknown).
func (s Store) recordAnchors(ctx context.Context, t task.Task, text, commit string) ([]string, []string) {
	var as []Anchor
	var msgs []string
	for _, ref := range task.Anchors(text, t.Repos[0].Branch) {
		a, err := ParseAnchor(ref)
		if err != nil {
			msgs = append(msgs, "not anchored: "+ref+": "+err.Error())
			continue
		}
		as = append(as, a)
	}
	if len(as) == 0 {
		return nil, msgs
	}
	bare := func(why string) []string {
		out := make([]string, len(as))
		for i, a := range as {
			out[i] = a.String()
			msgs = append(msgs, "unbaselined: "+a.Target()+": "+why)
		}
		return out
	}
	p, ok := s.project(t.Project)
	if !ok {
		out := bare("project " + t.Project + " is not registered")
		return out, msgs
	}
	// Anchors live in the project's primary repo (spec v1). A task in
	// another repo gets its anchors without a baseline: stamping them there
	// would be evaluated against the primary repo and show a false change.
	primary, perr := s.toplevel(ctx, realJoin(p.Root), nil)
	own, oerr := s.toplevel(ctx, realJoin(t.Repos[0].Repo), nil)
	if perr == nil && oerr == nil && primary != "" && own != "" && primary != own {
		out := bare("task repo is not the project's primary repo")
		return out, msgs
	}
	done, missing, err := s.Baseline(ctx, as, t.Project, commit)
	if err != nil {
		// Never a reason to lose the record: the anchors are kept without
		// a baseline (state unknown; cairn knowledge confirm fixes it).
		out := bare(oneLine(err.Error()))
		return out, msgs
	}
	out := make([]string, len(done))
	for i, a := range done {
		out[i] = a.String()
	}
	for _, m := range missing {
		msgs = append(msgs, "not anchored: "+m)
	}
	return out, msgs
}

// isRecordOf reports whether a note is the record of task id: a managed
// note of that task with type record, or a legacy M2 record of it. Any
// other note (a decision of the task, a hand-written note) is not.
func isRecordOf(rel string, data []byte, fm Frontmatter, id string) bool {
	if scalar(fm, "task") != id {
		return false
	}
	if isManaged(fm) {
		return scalar(fm, "type") == TypeRecord
	}
	n := ParseNote(rel, data, FileMeta{}, nil)
	return n.Managed && n.Type == TypeRecord
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
