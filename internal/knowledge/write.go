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
	"unicode"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// MaxWrite bounds a note cairn writes: history keeps full snapshots.
const MaxWrite = 256 << 10

var (
	// ErrTooLarge means a note cairn would write, or one it would change or
	// remove, exceeds MaxWrite: history keeps full snapshots of at most that.
	ErrTooLarge = fmt.Errorf("note larger than %d KiB; cairn writes, removes and keeps history only for notes up to that size", MaxWrite>>10)
	// ErrUnchanged means the edit would leave the note as it is; nothing
	// was written and no history event recorded.
	ErrUnchanged = errors.New("nothing changed")
	// ErrInvalid is a change cairn refuses as given (title, type, project,
	// conversation id, verb).
	ErrInvalid = errors.New("invalid change")
	// ErrExists means an explicit --path is taken.
	ErrExists = errors.New("already exists")
	// ErrNotIndexed means a path the walk never indexes (dot directories,
	// node_modules, knowledge.ignore): the note would be invisible.
	ErrNotIndexed = errors.New("path is not indexed (dot directory, node_modules or knowledge.ignore)")
	// ErrManagedEdit means an edit of a managed note dropped "cairn: 1",
	// changed its id or left anchors cairn cannot read.
	ErrManagedEdit = errors.New("a managed note must keep cairn: 1, its id and readable anchors")
	// ErrNotAdoptable means a note cannot be adopted (already managed, an id
	// of its own, anchors cairn cannot read as its own).
	ErrNotAdoptable = errors.New("cannot adopt")
	// ErrRootMissing means a configured knowledge root does not exist (an
	// unmounted or moved vault); cairn never creates it.
	ErrRootMissing = errors.New("knowledge root is missing")
	// ErrNotImplemented is returned for verbs a later task implements.
	ErrNotImplemented = errors.New("not implemented")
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

// beforeWrite is a test seam called after the compare-and-swap, right
// before the write.
var beforeWrite func()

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
	case VerbConfirm:
		return s.prepareConfirm(ctx, c)
	case VerbRecord:
		return Edit{}, fmt.Errorf("%w: task records are prepared with PrepareRecord", ErrInvalid)
	}
	return Edit{}, fmt.Errorf("%w: unknown knowledge verb %q", ErrInvalid, ui.SafeLine(c.Verb))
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
			return nil, fmt.Errorf("%w: unknown note type %q (decision, runbook, how-to, record, incident, note)", ErrInvalid, ui.SafeLine(typ))
		}
		kv = append(kv, KV{"type", Value{Scalar: typ}})
	}
	if c.Project != "" {
		if _, ok := s.project(c.Project); !ok {
			return nil, fmt.Errorf("%w: unknown project %q", ErrInvalid, ui.SafeLine(c.Project))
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
				return nil, fmt.Errorf("%w: invalid conversation id %q", ErrInvalid, ui.SafeLine(id))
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
		return Edit{}, fmt.Errorf("%w: a note needs a title", ErrInvalid)
	}
	given, err := s.keys(c, TypeNote)
	if err != nil {
		return Edit{}, err
	}
	id := conv.NewID(s.now(), nil)
	var rel string
	if c.Path != "" {
		if rel, err = NormRef(c.Path); err != nil {
			return Edit{}, err
		}
		if !s.indexed(rel) {
			return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrNotIndexed)
		}
		taken, err := s.exists(rel)
		if err != nil {
			return Edit{}, err
		}
		if taken {
			return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrExists)
		}
	} else {
		dir := c.Project
		if dir == "" {
			dir = "notes"
		}
		slug := noteSlug(title)
		if slug == "" {
			slug = strings.ToLower(id)
		}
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
		if !s.indexed(rel) {
			return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrNotIndexed)
		}
	}
	anchors, msgs, err := s.baseline(ctx, c.Anchors, c.Project)
	if err != nil {
		return Edit{}, err
	}
	now := s.stamp()
	kv := append([]KV{{"cairn", Value{Scalar: "1"}}, {"id", Value{Scalar: id}}}, given...)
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

// read resolves ref and reads the note confined to the root. While the
// index refresh is busy a path ref missing from the last manifest is read
// directly (the note may be newer than the manifest).
func (s Store) read(ctx context.Context, ref string) (string, []byte, error) {
	e, busy, err := s.resolveBusy(ctx, ref)
	if errors.Is(err, ErrNotFound) && busy {
		if norm, nerr := NormRef(ref); nerr == nil && s.indexed(norm) {
			e, err = Entry{Ref: norm}, nil
		}
	}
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
	if len(before) > MaxWrite {
		return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrTooLarge)
	}
	fm := ParseFrontmatter(before)
	e := Edit{Verb: c.Verb, Ref: rel, Summary: c.Verb + " " + rel, Before: before, BeforeExists: true, After: before, AfterExists: true}
	foreign := func() error {
		return fmt.Errorf("%s: %w; run cairn note adopt %s first", ui.SafeLine(rel), ErrForeign, ui.SafeLine(c.Ref))
	}
	switch c.Verb {
	case VerbEdit:
		if c.Edited == nil {
			return Edit{}, fmt.Errorf("%w: edit without new content", ErrInvalid)
		}
		if !isManaged(fm) {
			e.After = c.Edited
			return e, nil
		}
		nf := ParseFrontmatter(c.Edited)
		if !isManaged(nf) {
			return Edit{}, fmt.Errorf("%s: %w (\"cairn: 1\" was removed)", ui.SafeLine(rel), ErrManagedEdit)
		}
		if old, nu := scalar(fm, "id"), scalar(nf, "id"); old != nu {
			return Edit{}, fmt.Errorf("%s: %w (id %s changed)", ui.SafeLine(rel), ErrManagedEdit, ui.SafeLine(old))
		}
		if _, err := ownAnchors(nf); err != nil {
			return Edit{}, fmt.Errorf("%s: %w (anchors: %v)", ui.SafeLine(rel), ErrManagedEdit, err)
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
		return nil, nil, fmt.Errorf("%s: %w: already managed by cairn", ui.SafeLine(rel), ErrNotAdoptable)
	}
	if hasKey(fm, "id") {
		return nil, nil, fmt.Errorf("%s: %w: it has an id key of its own", ui.SafeLine(rel), ErrNotAdoptable)
	}
	have, err := ownAnchors(fm)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w: it has an anchors key cairn cannot read as its own (%v)", ui.SafeLine(rel), ErrNotAdoptable, err)
	}
	typeDefault := ""
	if n := ParseNote(rel, before, FileMeta{}, nil); n.Managed && n.Type == TypeRecord {
		// A legacy M2 record reads as a record only while it has no cairn
		// key; adopting it must keep it one.
		typeDefault = TypeRecord
	}
	given, err := s.keys(c, typeDefault)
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
// the note's absolute path. An edit that changes nothing (checked after the
// compare-and-swap) writes nothing and returns ErrUnchanged.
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
	if e.AfterExists && len(e.After) > MaxWrite || e.BeforeExists && len(e.Before) > MaxWrite {
		return history.Event{}, fmt.Errorf("%s: %w", ui.SafeLine(e.Ref), ErrTooLarge)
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
	if e.BeforeExists && e.AfterExists && bytes.Equal(e.Before, e.After) {
		return history.Event{}, fmt.Errorf("%s: %w", ui.SafeLine(e.Ref), ErrUnchanged)
	}
	if beforeWrite != nil {
		beforeWrite()
	}
	base := s.Root.Resolved
	switch {
	case !e.AfterExists:
		err = s.FS.RemoveBeneath(base, e.Ref)
	case !e.BeforeExists:
		if err = s.ensureRoot(); err != nil {
			return history.Event{}, err
		}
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

// indexed reports whether the walk would index rel: no dot directory or
// node_modules on the way, nothing matched by knowledge.ignore, within the
// depth limit.
func (s Store) indexed(rel string) bool {
	parts := strings.Split(rel, "/")
	if lim := s.Limits.MaxDepth; lim > 0 && len(parts) > lim {
		return false
	}
	for i, p := range parts[:len(parts)-1] {
		if strings.HasPrefix(p, ".") || p == "node_modules" || Match(s.Ignore, strings.Join(parts[:i+1], "/"), true) {
			return false
		}
	}
	return !Match(s.Ignore, rel, false)
}

// maxNoteSlug bounds the file name made of a title, in runes.
const maxNoteSlug = 60

// noteSlug is a readable file name of a title: lower case, Unicode letters
// and digits kept (with their combining marks, so Devanagari, Thai and NFD
// titles stay whole), every other run one "-", no "-" at either end; "" when
// nothing is left (the caller then uses the id).
func noteSlug(title string) string {
	var b strings.Builder
	n, dash := 0, false
	for _, r := range strings.ToLower(title) {
		if n >= maxNoteSlug {
			break
		}
		if unicode.Is(unicode.M, r) && b.Len() > 0 && !dash {
			b.WriteRune(r) // combining mark: part of the letter before it
			n++
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
				n++
			}
			dash = false
			b.WriteRune(r)
			n++
			continue
		}
		dash = true
	}
	return strings.TrimRight(b.String(), "-")
}

// ensureRoot makes sure the root exists before the first note is created.
// Only the default root is created (0700, a fresh install); a configured or
// legacy root that is missing is an unmounted or moved vault and is refused,
// so a note never lands under a bare mountpoint.
func (s Store) ensureRoot() error {
	if st, err := os.Stat(s.Root.Path); err == nil && st.IsDir() {
		return nil
	}
	if !s.Root.Default {
		return fmt.Errorf("%w: %s does not exist; is the vault mounted?", ErrRootMissing, ui.SafeLine(s.Root.Path))
	}
	return os.MkdirAll(s.Root.Path, 0o700)
}

// prepareConfirm re-bases anchors of a managed note to the current HEAD:
// the named ones, else every stale one. A moved anchor takes the path git
// finds now, a deleted one is removed, an unknown one gets its first
// baseline; a pending one is refused when named and left alone otherwise.
func (s Store) prepareConfirm(ctx context.Context, c Change) (Edit, error) {
	rel, before, err := s.read(ctx, c.Ref)
	if err != nil {
		return Edit{}, err
	}
	if len(before) > MaxWrite {
		return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrTooLarge)
	}
	fm := ParseFrontmatter(before)
	if !isManaged(fm) {
		return Edit{}, fmt.Errorf("%s: %w; run cairn note adopt %s first", ui.SafeLine(rel), ErrForeign, ui.SafeLine(c.Ref))
	}
	e := Edit{Verb: VerbConfirm, Ref: rel, Summary: "confirm " + rel, Before: before, BeforeExists: true, After: before, AfterExists: true}
	ids := make([]string, len(s.Projects))
	for i, p := range s.Projects {
		ids[i] = p.ID
	}
	sum := ParseNote(rel, before, FileMeta{}, ids).Summary
	parsedAll := sum.Parsed // Evaluate hands its results back without them
	if sum.ArchivedAt != nil {
		return Edit{}, fmt.Errorf("%s: %w: the note is archived; unarchive it first", ui.SafeLine(rel), ErrInvalid)
	}
	if len(sum.Anchors) == 0 {
		return e, nil
	}
	ev, err := s.Evaluate(ctx, []Summary{sum})
	if err != nil {
		return Edit{}, err
	}
	sum = ev[0]
	lines := list(fm, "anchors")
	if len(lines) != len(sum.Anchors) {
		return Edit{}, fmt.Errorf("%s: %w", ui.SafeLine(rel), ErrManagedEdit)
	}
	// parsed[i] is the anchor of line i (zero for an unreadable line).
	parsed := make([]*Anchor, len(lines))
	j := 0
	for i, st := range sum.Anchors {
		if !st.unreadable && j < len(parsedAll) {
			parsed[i] = &parsedAll[j]
			j++
		}
	}
	chosen := map[int]bool{}
	if len(c.Targets) == 0 {
		for i, st := range sum.Anchors {
			switch {
			case parsed[i] == nil || !IsStale(st.State):
			case st.State == StateUnknown && strings.HasPrefix(st.Why, "git:"):
				// A transient git failure: re-basing would mark content
				// fresh that nobody saw. Only a named anchor is re-based.
				e.Messages = append(e.Messages, "not re-based: "+st.Target+": "+st.Why+" (name it with --anchor to re-base anyway)")
			default:
				chosen[i] = true
			}
		}
		for i, st := range sum.Anchors {
			if st.State == StatePending && parsed[i] != nil {
				e.Messages = append(e.Messages, "pending, not confirmed: "+st.Target+": baseline branch is not merged yet")
			}
		}
	} else {
		for _, t := range c.Targets {
			want, err := ParseAnchor(t)
			if err != nil {
				return Edit{}, fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			hit := false
			for i, a := range parsed {
				if a == nil || want.Path != a.Path || (want.Project != "" && want.Project != anchorProject(*a, sum.Project)) ||
					(want.Start != 0 && (want.Start != a.Start || want.End != a.End)) {
					continue
				}
				hit = true
				chosen[i] = true
			}
			if !hit {
				return Edit{}, fmt.Errorf("%w: no anchor %q in %s", ErrInvalid, t, ui.SafeLine(rel))
			}
		}
		for i := range chosen {
			if sum.Anchors[i].State == StatePending {
				return Edit{}, fmt.Errorf("%s: anchor %s is pending: its baseline is on a branch that is not merged into HEAD; merge it, then confirm", ui.SafeLine(rel), ui.SafeLine(sum.Anchors[i].Target))
			}
		}
	}
	if len(chosen) == 0 {
		return e, nil
	}
	out := make([]string, 0, len(lines))
	changed := false
	for i, line := range lines {
		if !chosen[i] {
			out = append(out, line)
			continue
		}
		a := *parsed[i]
		st := sum.Anchors[i]
		oldObj, oldTarget, moved := a.Object, "", false
		switch st.State {
		case StateDeleted:
			e.Messages = append(e.Messages, "removed anchor "+a.Target()+": "+st.Why)
			changed = true
			continue
		case StateMoved:
			np, err := s.movedPath(ctx, a, sum.Project)
			if err != nil {
				e.Messages = append(e.Messages, "not re-based: "+a.Target()+": "+err.Error())
				out = append(out, line)
				continue
			}
			e.Messages = append(e.Messages, "moved anchor "+a.Target()+" to "+np)
			oldTarget = a.String()
			moved = true
			a.Path = np
		}
		if why := s.projectProblem(a, sum.Project); why != "" {
			e.Messages = append(e.Messages, "not re-based: "+a.Target()+": "+why)
			out = append(out, line)
			continue
		}
		done, missing, err := s.Baseline(ctx, []Anchor{a}, sum.Project, "")
		if err != nil {
			return Edit{}, err
		}
		if len(missing) > 0 {
			e.Messages = append(e.Messages, "not re-based: "+missing[0])
			out = append(out, line)
			continue
		}
		out = append(out, done[0].String())
		changed = true
		e.Messages = append(e.Messages, "re-based: "+done[0].Target())
		if moved && oldObj != "" && done[0].Object != oldObj {
			e.Messages = append(e.Messages, "warning: moved and edited: "+strings.SplitN(oldTarget, " ", 2)[0]+": check #L range / sym")
		}
	}
	if !changed {
		return e, nil
	}
	now := s.stamp()
	e.After, err = SetKeys(before, []KV{
		{"anchors", Value{List: out, IsList: true}},
		{"confirmed", Value{Scalar: now}},
		{"updated", Value{Scalar: now}},
	}, nil)
	if err != nil {
		return Edit{}, err
	}
	return e, nil
}
