package knowledge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/task"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/ui"
)

// MaxWrite bounds a note cairn writes: history keeps full snapshots.
const MaxWrite = 256 << 10

var (
	// ErrTooLarge means a note cairn would write exceeds MaxWrite.
	ErrTooLarge = fmt.Errorf("note larger than %d KiB; cairn does not write it", MaxWrite>>10)
	// ErrChanged means the file changed between Prepare and Apply (an editor,
	// Obsidian or Syncthing wrote it); nothing was written.
	ErrChanged = errors.New("changed since read; run again")
	// ErrForeign means the verb needs a managed note (cairn: 1).
	ErrForeign = errors.New("not managed by cairn")
)

// Verbs of Change; the history kind of a write is "knowledge.<verb>".
const (
	VerbAdd       = "add"
	VerbEdit      = "edit"
	VerbArchive   = "archive"
	VerbUnarchive = "unarchive"
	VerbRm        = "rm"
	VerbAdopt     = "adopt"
	VerbRecord    = "record"
	VerbConfirm   = "confirm"
)

func knownVerb(v string) bool {
	switch v {
	case VerbAdd, VerbEdit, VerbArchive, VerbUnarchive, VerbRm, VerbAdopt, VerbRecord, VerbConfirm:
		return true
	}
	return false
}

func knownType(t string) bool {
	switch t {
	case TypeDecision, TypeRunbook, TypeHowTo, TypeRecord, TypeIncident, TypeNote:
		return true
	}
	return false
}

// Change is what a command asks for. Ref names an existing note (id or
// path); add uses Title, Type, Project, Task, Path, Body, Tags,
// Conversations and Anchors; adopt uses the same keys except Path and Body;
// edit uses Edited (the editor's bytes); Targets is for confirm.
type Change struct {
	Verb, Ref                              string
	Title, Type, Project, Task, Path, Body string
	Tags, Conversations                    []string
	Anchors                                []Anchor
	Targets                                []string
	Edited                                 []byte
}

// Edit is a prepared write of one note: Ref is its path relative to the
// root, Before/After its bytes (Before is what Apply compares against).
// Messages are notes for the user (anchors not anchored, ...); they hold
// raw target text, so callers print them through ui.SafeLine.
type Edit struct {
	Verb, Ref, Summary        string
	Before, After             []byte
	BeforeExists, AfterExists bool
	Messages                  []string
}

func (s Store) maxRead() int64 {
	if s.Limits.MaxNoteBytes > 0 {
		return s.Limits.MaxNoteBytes
	}
	return DefaultLimits.MaxNoteBytes
}

func (s Store) stamp() string { return s.now().UTC().Truncate(time.Second).Format(time.RFC3339) }

func isManaged(fm Frontmatter) bool {
	v, ok := fm.Get("cairn")
	return ok && !v.IsList && v.Scalar == "1"
}

func hasKey(fm Frontmatter, name string) bool {
	for _, k := range fm.Keys {
		if k.Name == name {
			return true
		}
	}
	return false
}

// ownAnchors returns the anchors key's items when cairn can read every one
// of them as an anchor (no key: none).
func ownAnchors(fm Frontmatter) ([]string, error) {
	if !hasKey(fm, "anchors") {
		return nil, nil
	}
	if _, ok := fm.Get("anchors"); !ok {
		return nil, errors.New("the anchors key is not a list cairn can read")
	}
	items := list(fm, "anchors")
	for _, it := range items {
		if _, err := ParseAnchor(it); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// Prepare computes the write a change makes, reading what it needs; nothing
// is written. Apply commits it.
func (s Store) Prepare(ctx context.Context, c Change) (Edit, error) {
	switch c.Verb {
	case VerbAdd:
		return s.prepareAdd(ctx, c)
	case VerbEdit, VerbArchive, VerbUnarchive, VerbRm, VerbAdopt:
		return s.prepareExisting(ctx, c)
	case VerbRecord, VerbConfirm:
		return Edit{}, fmt.Errorf("knowledge %s: not implemented", c.Verb)
	}
	return Edit{}, fmt.Errorf("unknown knowledge verb %q", ui.SafeLine(c.Verb))
}

// exists reports whether rel is taken below the root (a symlink counts).
func (s Store) exists(rel string) (bool, error) {
	f, err := s.FS.OpenBeneath(s.Root.Resolved, rel, os.O_RDONLY|unix.O_NONBLOCK, 0)
	switch {
	case err == nil:
		_ = f.Close()
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case errors.Is(err, fsx.ErrSymlink):
		return true, nil
	}
	return false, err
}

// keys are the given keys of a change, validated, in note order.
func (s Store) keys(c Change, typeDefault string) ([]KV, error) {
	var kv []KV
	if t := strings.TrimSpace(c.Title); t != "" {
		kv = append(kv, KV{"title", Value{Scalar: t}})
	}
	typ := c.Type
	if typ == "" {
		typ = typeDefault
	}
	if typ != "" {
		if !knownType(typ) {
			return nil, fmt.Errorf("unknown note type %q (decision, runbook, how-to, record, incident, note)", ui.SafeLine(typ))
		}
		kv = append(kv, KV{"type", Value{Scalar: typ}})
	}
	if c.Project != "" {
		if _, ok := s.project(c.Project); !ok {
			return nil, fmt.Errorf("unknown project %q", ui.SafeLine(c.Project))
		}
		kv = append(kv, KV{"project", Value{Scalar: c.Project}})
	}
	var tags []string
	for _, t := range c.Tags {
		if t = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(t), "#")); t != "" {
			tags = append(tags, t)
		}
	}
	if len(tags) > 0 {
		kv = append(kv, KV{"tags", Value{List: tags, IsList: true}})
	}
	if c.Task != "" {
		kv = append(kv, KV{"task", Value{Scalar: c.Task}})
	}
	if len(c.Conversations) > 0 {
		for _, id := range c.Conversations {
			if !conv.ValidID(id) {
				return nil, fmt.Errorf("invalid conversation id %q", ui.SafeLine(id))
			}
		}
		kv = append(kv, KV{"conversations", Value{List: c.Conversations, IsList: true}})
	}
	return kv, nil
}

// baseline stamps new anchors; targets that cannot be anchored are named in
// the messages and left out.
func (s Store) baseline(ctx context.Context, as []Anchor, project string) ([]string, []string, error) {
	if len(as) == 0 {
		return nil, nil, nil
	}
	done, missing, err := s.Baseline(ctx, as, project, "")
	if err != nil {
		return nil, nil, err
	}
	out := make([]string, len(done))
	for i, a := range done {
		out[i] = a.String()
	}
	msgs := make([]string, len(missing))
	for i, m := range missing {
		msgs[i] = "not anchored: " + m
	}
	return out, msgs, nil
}

func (s Store) prepareAdd(ctx context.Context, c Change) (Edit, error) {
	title := strings.TrimSpace(c.Title)
	if title == "" {
		return Edit{}, errors.New("a note needs a title")
	}
	given, err := s.keys(c, TypeNote)
	if err != nil {
		return Edit{}, err
	}
	var rel string
	if c.Path != "" {
		if rel, err = NormRef(c.Path); err != nil {
			return Edit{}, err
		}
		taken, err := s.exists(rel)
		if err != nil {
			return Edit{}, err
		}
		if taken {
			return Edit{}, fmt.Errorf("%s already exists", ui.SafeLine(rel))
		}
	} else {
		dir := c.Project
		if dir == "" {
			dir = "notes"
		}
		slug := task.Slug(title)
		for n := 1; ; n++ {
			if n > 1000 {
				return Edit{}, fmt.Errorf("no free name for %s/%s.md", dir, slug)
			}
			rel = dir + "/" + slug + ".md"
			if n > 1 {
				rel = fmt.Sprintf("%s/%s-%d.md", dir, slug, n)
			}
			taken, err := s.exists(rel)
			if err != nil {
				return Edit{}, err
			}
			if !taken {
				break
			}
		}
	}
	anchors, msgs, err := s.baseline(ctx, c.Anchors, c.Project)
	if err != nil {
		return Edit{}, err
	}
	now := s.stamp()
	kv := append([]KV{{"cairn", Value{Scalar: "1"}}, {"id", Value{Scalar: conv.NewID(s.now(), nil)}}}, given...)
	if len(anchors) > 0 {
		kv = append(kv, KV{"anchors", Value{List: anchors, IsList: true}})
	}
	kv = append(kv, KV{"created", Value{Scalar: now}}, KV{"updated", Value{Scalar: now}})
	after, err := SetKeys([]byte(c.Body), kv, nil)
	if err != nil {
		return Edit{}, err
	}
	return Edit{Verb: VerbAdd, Ref: rel, Summary: "add " + rel, After: after, AfterExists: true, Messages: msgs}, nil
}

// read resolves ref and reads the note confined to the root.
func (s Store) read(ctx context.Context, ref string) (string, []byte, error) {
	e, err := s.resolve(ctx, ref)
	if err != nil {
		return "", nil, err
	}
	data, _, err := s.FS.ReadFileBeneath(s.Root.Resolved, e.Ref, s.maxRead())
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, fmt.Errorf("%w: %s", ErrNotFound, ui.SafeLine(ref))
	}
	return e.Ref, data, err
}

func (s Store) prepareExisting(ctx context.Context, c Change) (Edit, error) {
	rel, before, err := s.read(ctx, c.Ref)
	if err != nil {
		return Edit{}, err
	}
	fm := ParseFrontmatter(before)
	e := Edit{Verb: c.Verb, Ref: rel, Summary: c.Verb + " " + rel, Before: before, BeforeExists: true, After: before, AfterExists: true}
	foreign := func() error {
		return fmt.Errorf("%s: %w; run cairn knowledge adopt %s first", ui.SafeLine(rel), ErrForeign, ui.SafeLine(c.Ref))
	}
	switch c.Verb {
	case VerbEdit:
		if c.Edited == nil {
			return Edit{}, errors.New("edit: no new content")
		}
		if !isManaged(fm) {
			e.After = c.Edited
			return e, nil
		}
		nf := ParseFrontmatter(c.Edited)
		if !isManaged(nf) {
			return Edit{}, fmt.Errorf("%s is managed by cairn: the edit must keep \"cairn: 1\"", ui.SafeLine(rel))
		}
		if old, nu := scalar(fm, "id"), scalar(nf, "id"); old != nu {
			return Edit{}, fmt.Errorf("%s: the edit must keep id %s", ui.SafeLine(rel), ui.SafeLine(old))
		}
		if _, err := ownAnchors(nf); err != nil {
			return Edit{}, fmt.Errorf("%s: anchors: %w", ui.SafeLine(rel), err)
		}
		e.After, err = SetKeys(c.Edited, []KV{{"updated", Value{Scalar: s.stamp()}}}, nil)
	case VerbArchive:
		if !isManaged(fm) {
			return Edit{}, foreign()
		}
		e.After, err = SetKeys(before, []KV{{"archived", Value{Scalar: s.stamp()}}}, nil)
	case VerbUnarchive:
		if !isManaged(fm) {
			return Edit{}, foreign()
		}
		e.After, err = SetKeys(before, nil, []string{"archived"})
	case VerbRm:
		e.After, e.AfterExists = nil, false
	case VerbAdopt:
		e.After, e.Messages, err = s.adopt(ctx, c, rel, before, fm)
	}
	if err != nil {
		return Edit{}, err
	}
	return e, nil
}

func (s Store) adopt(ctx context.Context, c Change, rel string, before []byte, fm Frontmatter) ([]byte, []string, error) {
	if isManaged(fm) {
		return nil, nil, fmt.Errorf("%s is already managed by cairn", ui.SafeLine(rel))
	}
	if hasKey(fm, "id") {
		return nil, nil, fmt.Errorf("%s has an id key of its own; cairn does not adopt it", ui.SafeLine(rel))
	}
	have, err := ownAnchors(fm)
	if err != nil {
		return nil, nil, fmt.Errorf("%s has an anchors key cairn cannot read as its own (%v); cairn does not adopt it", ui.SafeLine(rel), err)
	}
	given, err := s.keys(c, "")
	if err != nil {
		return nil, nil, err
	}
	project := c.Project
	if project == "" {
		project = scalar(fm, "project")
	}
	anchors, msgs, err := s.baseline(ctx, c.Anchors, project)
	if err != nil {
		return nil, nil, err
	}
	kv := append([]KV{{"cairn", Value{Scalar: "1"}}, {"id", Value{Scalar: conv.NewID(s.now(), nil)}}}, given...)
	if len(anchors) > 0 {
		kv = append(kv, KV{"anchors", Value{List: append(have, anchors...), IsList: true}})
	}
	after, err := SetKeys(before, kv, nil)
	return after, msgs, err
}

// current reads the target as it is now; a file grown past the read limit
// is reported as different from anything Prepare saw.
func (s Store) current(rel string) (data []byte, exists, tooBig bool, err error) {
	data, _, err = s.FS.ReadFileBeneath(s.Root.Resolved, rel, max(s.maxRead(), MaxWrite))
	switch {
	case err == nil:
		return data, true, false, nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, false, nil
	case errors.Is(err, fsx.ErrTooLarge):
		return nil, true, true, nil
	}
	return nil, false, false, err
}

// Apply commits a prepared edit: under the write lock (bounded wait, then
// ErrBusy) it re-reads the target and refuses with ErrChanged unless it is
// still what Prepare read (compare-and-swap); then it writes confined to the
// root (new file: exclusive create 0644; existing: atomic replace keeping
// its mode; removal) and records one history event "knowledge.<verb>" with
// the note's absolute path. An edit that changes nothing writes nothing and
// returns a zero event.
func (s Store) Apply(ctx context.Context, e Edit, h history.Store) (history.Event, error) {
	if !knownVerb(e.Verb) {
		return history.Event{}, fmt.Errorf("unknown knowledge verb %q", ui.SafeLine(e.Verb))
	}
	if err := fsx.CleanRel(e.Ref); err != nil {
		return history.Event{}, err
	}
	if !strings.HasSuffix(e.Ref, ".md") {
		return history.Event{}, fmt.Errorf("%s is not a note (.md)", ui.SafeLine(e.Ref))
	}
	if !e.BeforeExists && !e.AfterExists {
		return history.Event{}, errors.New("knowledge: empty edit")
	}
	if e.AfterExists && len(e.After) > MaxWrite {
		return history.Event{}, fmt.Errorf("%s: %w", ui.SafeLine(e.Ref), ErrTooLarge)
	}
	if e.BeforeExists && e.AfterExists && bytes.Equal(e.Before, e.After) {
		return history.Event{}, nil
	}
	release, err := s.lock(ctx)
	if err != nil {
		return history.Event{}, err
	}
	defer release()
	cur, exists, tooBig, err := s.current(e.Ref)
	if err != nil {
		return history.Event{}, err
	}
	if tooBig || exists != e.BeforeExists || exists && !bytes.Equal(cur, e.Before) {
		return history.Event{}, fmt.Errorf("%s: %w", ui.SafeLine(e.Ref), ErrChanged)
	}
	base := s.Root.Resolved
	switch {
	case !e.AfterExists:
		err = s.FS.RemoveBeneath(base, e.Ref)
	case !e.BeforeExists:
		err = s.FS.CreateExclusiveBeneath(base, e.Ref, e.After, 0o644)
		if errors.Is(err, fs.ErrExist) {
			err = ErrChanged
		}
	default:
		err = s.FS.WriteAtomicBeneath(base, e.Ref, e.After, 0o644)
	}
	if err != nil {
		return history.Event{}, fmt.Errorf("write %s: %w", ui.SafeLine(e.Ref), err)
	}
	ev, err := h.Append("knowledge."+e.Verb, e.Summary, []history.FileChange{{
		Path:   filepath.Join(s.Root.Path, filepath.FromSlash(e.Ref)),
		Before: e.Before, After: e.After, BeforeExists: e.BeforeExists, AfterExists: e.AfterExists,
	}})
	if err != nil {
		return history.Event{}, fmt.Errorf("note written but not recorded in history: %w", err)
	}
	return ev, nil
}
