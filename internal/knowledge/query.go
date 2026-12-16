package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// ErrNotFound means no note matches the reference.
var ErrNotFound = errors.New("note not found")

const (
	defaultLimit = 20
	maxLimit     = 200
	snippetSpan  = 80
)

// Filter narrows a search. Anchor keeps the notes with an anchor on the path
// or on a directory containing it (the path is repo-relative, project:path
// or absolute); Stale keeps the notes with a stale anchor, which makes the
// search evaluate them first. Within, when not nil, keeps only the notes
// whose project is one of its entries ("" = notes without a project); it is
// the scope of an MCP server. Line, with Anchor, drops anchors with a line
// range that does not contain it (file and directory anchors always count).
type Filter struct {
	Project      string
	Within       []string
	Tags         []string
	Type         string
	Anchor, Task string
	Line         int
	Stale        bool
	Archived     bool
	Limit        int
}

// Query is words plus a filter.
type Query struct {
	Words  string
	Filter Filter
}

func (f Filter) limit() int {
	switch {
	case f.Limit <= 0:
		return defaultLimit
	case f.Limit > maxLimit:
		return maxLimit
	}
	return f.Limit
}

// anchorMatcher is the Anchor filter resolved to what anchors are compared
// with: per project the project-relative paths it can mean, and absolute
// paths for anchors outside any project.
type anchorMatcher struct {
	rel  map[string][]string
	abs  []string
	line int
}

func isAbsAnchor(p string) bool { return strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~/") }

// anchorMatcher resolves the filter (nil: none set). Accepted forms: a
// project-relative path, project:path, a path relative to the repo when the
// project root is a subdirectory of it, and an absolute path (inside a
// project it is mapped to that project's relative path; outside, it matches
// absolute anchors). A path that cannot map is an error naming it, never an
// empty or unfiltered result.
func (s Store) anchorMatcher(ctx context.Context, f Filter) (*anchorMatcher, error) {
	if f.Anchor == "" {
		return nil, nil
	}
	bad := func(why string) error {
		return fmt.Errorf("%w: anchor filter %q: %s", ErrInvalid, ui.SafeLine(f.Anchor), why)
	}
	want, err := ParseAnchor(f.Anchor)
	if err != nil {
		return nil, bad(err.Error())
	}
	m := &anchorMatcher{rel: map[string][]string{}, line: f.Line}
	wp := path.Clean(want.Path)
	if isAbsAnchor(wp) {
		m.abs = append(m.abs, wp)
		if strings.HasPrefix(wp, "/") {
			real := realJoin(wp)
			for _, p := range s.Projects {
				root := realJoin(p.Root)
				for _, r := range []string{root, filepath.Clean(p.Root)} {
					for _, abs := range []string{wp, real} {
						if rel, err := filepath.Rel(r, abs); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") {
							m.rel[p.ID] = append(m.rel[p.ID], filepath.ToSlash(rel))
						}
					}
				}
			}
		}
		return m, nil
	}
	var projects []Project
	if want.Project != "" {
		p, ok := s.project(want.Project)
		if !ok {
			return nil, bad("unknown project " + ui.SafeLine(want.Project))
		}
		projects = []Project{p}
	} else {
		projects = s.Projects
	}
	if len(projects) == 0 {
		return nil, bad("no project to resolve it in")
	}
	tc := newTops(false)
	for _, p := range projects {
		m.rel[p.ID] = append(m.rel[p.ID], wp)
		// Repo-relative form: the project root is a subdirectory of its repo.
		root := realJoin(p.Root)
		tl, err := s.toplevel(ctx, root, tc)
		if err != nil || tl == "" {
			continue
		}
		pre, err := filepath.Rel(tl, root)
		if err != nil || pre == "." || pre == ".." || strings.HasPrefix(pre, "../") {
			continue
		}
		pre = filepath.ToSlash(pre)
		if rest, ok := strings.CutPrefix(wp, pre+"/"); ok {
			m.rel[p.ID] = append(m.rel[p.ID], rest)
		}
	}
	return m, nil
}

func pathsMeet(a, b string) bool {
	return a == b || strings.HasPrefix(b, a+"/") || strings.HasPrefix(a, b+"/")
}

// keeps reports whether a note has an anchor on one of the filter's paths,
// on a directory containing it, or beneath it.
func (m *anchorMatcher) keeps(s Summary) bool {
	if m == nil {
		return true
	}
	for _, st := range s.Anchors {
		a, err := ParseAnchor(st.Target)
		if err != nil {
			continue
		}
		if m.line > 0 && len(st.Lines) == 2 && (m.line < st.Lines[0] || m.line > st.Lines[1]) {
			continue
		}
		ap := path.Clean(a.Path)
		cands := m.abs
		if !isAbsAnchor(ap) {
			cands = m.rel[anchorProject(a, s.Project)]
		}
		for _, c := range cands {
			if pathsMeet(ap, c) {
				return true
			}
		}
	}
	return false
}

// anchorProject is the project an anchor belongs to: its own prefix or the
// note's.
func anchorProject(a Anchor, noteProject string) string {
	if a.Project != "" {
		return a.Project
	}
	return noteProject
}

func (f Filter) keeps(s Summary) bool {
	if s.ArchivedAt != nil && !f.Archived {
		return false
	}
	if f.Project != "" && s.Project != f.Project {
		return false
	}
	if f.Within != nil && !slices.Contains(f.Within, s.Project) {
		return false
	}
	if f.Type != "" && s.Type != f.Type {
		return false
	}
	if f.Task != "" && s.Task != f.Task {
		return false
	}
	for _, want := range f.Tags {
		want = strings.TrimLeft(want, "#")
		ok := false
		for _, have := range s.Tags {
			if strings.EqualFold(have, want) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// indexFold is the byte offset in text of the first case-insensitive match
// of the lowercase term, and the byte length of the match in text. Lowering
// is rune by rune, so offsets are mapped back through rune counts.
func indexFold(text, term string) (at, n int, ok bool) {
	lower := strings.ToLower(text)
	i := strings.Index(lower, term)
	if i < 0 {
		return 0, 0, false
	}
	if len(lower) == len(text) {
		return i, len(term), true
	}
	runes := utf8.RuneCountInString(lower[:i])
	mlen := utf8.RuneCountInString(term)
	at = 0
	for r := 0; r < runes && at < len(text); r++ {
		_, sz := utf8.DecodeRuneInString(text[at:])
		at += sz
	}
	end := at
	for r := 0; r < mlen && end < len(text); r++ {
		_, sz := utf8.DecodeRuneInString(text[end:])
		end += sz
	}
	return at, end - at, true
}

func terms(words string) []string { return strings.Fields(strings.ToLower(words)) }

func matchesAll(lowerText string, ts []string) bool {
	for _, t := range ts {
		if !strings.Contains(lowerText, t) {
			return false
		}
	}
	return true
}

// Snippet is about 80 bytes either side of the first match of any term,
// cut on rune boundaries, redacted again and made safe for a terminal. Text
// without a match yields its start.
func Snippet(text string, ts []string) string {
	at, n := 0, 0
	for _, t := range ts {
		t = strings.ToLower(t)
		if t == "" {
			continue
		}
		if a, l, ok := indexFold(text, t); ok && (n == 0 || a < at) {
			at, n = a, l
		}
	}
	start, end := at-snippetSpan, at+n+snippetSpan
	if start < 0 {
		start = 0
	}
	if end > len(text) {
		end = len(text)
	}
	for start < end && !utf8.RuneStart(text[start]) {
		start++
	}
	for end > start && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return ui.SafeLine(index.Redact(text[start:end]))
}

// Search refreshes the index and returns the hits with the refresh report
// (Busy says the results come from the last complete manifest).
func (s Store) Search(ctx context.Context, q Query) ([]Hit, Report, error) {
	rep, ents, err := s.refreshEntries(ctx)
	if err != nil {
		return nil, rep, err
	}
	want, err := s.anchorMatcher(ctx, q.Filter)
	if err != nil {
		return nil, rep, err
	}
	ts := terms(q.Words)
	type scored struct {
		hit   Hit
		title bool
	}
	var found []scored
	for _, e := range ents {
		if err := ctx.Err(); err != nil {
			return nil, rep, err
		}
		if !q.Filter.keeps(e.Summary) || !want.keeps(e.Summary) {
			continue
		}
		h := Hit{Summary: e.Summary}
		title := false
		if len(ts) > 0 {
			text, err := s.Text(e)
			if err != nil {
				continue // cache entry lost: the next refresh rebuilds it
			}
			if !matchesAll(strings.ToLower(text), ts) {
				continue
			}
			lt := strings.ToLower(e.Summary.Title)
			for _, t := range ts {
				if strings.Contains(lt, t) {
					title = true
					break
				}
			}
			h.Snippet = Snippet(text, ts)
		}
		h.Ref = e.Ref
		found = append(found, scored{h, title})
	}
	if q.Filter.Stale {
		// Evaluated before the limit: a stale note is never cut by fresh ones.
		sums := make([]Summary, len(found))
		for i, f := range found {
			sums[i] = f.hit.Summary
		}
		if sums, err = s.Evaluate(ctx, sums); err != nil {
			return nil, rep, err
		}
		kept := found[:0]
		for i, f := range found {
			if sums[i].Stale {
				f.hit.Summary = sums[i]
				kept = append(kept, f)
			}
		}
		found = kept
	}
	sort.SliceStable(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if a.title != b.title {
			return a.title
		}
		if !a.hit.Updated.Equal(b.hit.Updated) {
			return a.hit.Updated.After(b.hit.Updated)
		}
		return a.hit.Ref < b.hit.Ref
	})
	n := q.Filter.limit()
	if len(found) > n {
		found = found[:n]
	}
	hits := make([]Hit, len(found))
	for i, f := range found {
		hits[i] = f.hit
	}
	if !q.Filter.Stale {
		sums := make([]Summary, len(hits))
		for i, h := range hits {
			sums[i] = h.Summary
		}
		if sums, err = s.Evaluate(ctx, sums); err != nil {
			return nil, rep, err
		}
		for i := range hits {
			hits[i].Summary = sums[i]
		}
	}
	return hits, rep, nil
}

// Status is every non-archived note (archived ones with Filter.Archived)
// that passes the filter, evaluated, notes with a stale anchor first, then
// newest Updated. The limit does not apply: the caller counts.
func (s Store) Status(ctx context.Context, f Filter) ([]Summary, error) {
	out, _, err := s.StatusReport(ctx, f)
	return out, err
}

// StatusReport is Status with the refresh report (skipped notes, Busy).
func (s Store) StatusReport(ctx context.Context, f Filter) ([]Summary, Report, error) {
	rep, ents, err := s.refreshEntries(ctx)
	if err != nil {
		return nil, rep, err
	}
	want, err := s.anchorMatcher(ctx, f)
	if err != nil {
		return nil, rep, err
	}
	var sums []Summary
	for _, e := range ents {
		if f.keeps(e.Summary) && want.keeps(e.Summary) {
			sums = append(sums, e.Summary)
		}
	}
	if sums, err = s.Evaluate(ctx, sums); err != nil {
		return nil, rep, err
	}
	if f.Stale {
		kept := sums[:0]
		for _, m := range sums {
			if m.Stale {
				kept = append(kept, m)
			}
		}
		sums = kept
	}
	sort.SliceStable(sums, func(i, j int) bool {
		a, b := sums[i], sums[j]
		if a.Stale != b.Stale {
			return a.Stale
		}
		if !a.Updated.Equal(b.Updated) {
			return a.Updated.After(b.Updated)
		}
		return a.Ref < b.Ref
	})
	return sums, rep, nil
}

// Find is the notes matching every word and the filter: title matches
// first, then newest Updated.
func (s Store) Find(ctx context.Context, q Query) ([]Hit, error) {
	h, _, err := s.Search(ctx, q)
	return h, err
}

// List is Find without words.
func (s Store) List(ctx context.Context, f Filter) ([]Summary, error) {
	hits, err := s.Find(ctx, Query{Filter: f})
	if err != nil {
		return nil, err
	}
	out := make([]Summary, len(hits))
	for i, h := range hits {
		out[i] = h.Summary
	}
	return out, nil
}

// resolve maps a reference to the indexed entry. The reference is validated
// before any I/O. An exact path (with or without .md) wins; only a string
// that can be a note id is tried as one, and several matches are an error.
func (s Store) resolve(ctx context.Context, ref string) (Entry, error) {
	e, _, err := s.resolveBusy(ctx, ref)
	return e, err
}

// resolveBusy is resolve that also says whether the refresh was busy (the
// answer then comes from the last manifest and may miss a new note).
func (s Store) resolveBusy(ctx context.Context, ref string) (Entry, bool, error) {
	norm, perr := NormRef(ref)
	isID := ValidNoteID(ref)
	if perr != nil && !isID {
		return Entry{}, false, fmt.Errorf("invalid note reference %q: %v", ui.SafeLine(ref), perr)
	}
	rep, err := s.Refresh(ctx)
	if err != nil {
		return Entry{}, false, err
	}
	e, err := s.lookup(ref, norm, perr, isID)
	return e, rep.Busy, err
}

func (s Store) lookup(ref, norm string, perr error, isID bool) (Entry, error) {
	return lookupIn(s.Entries(), ref, norm, perr, isID)
}

func lookupIn(ents []Entry, ref, norm string, perr error, isID bool) (Entry, error) {
	if perr == nil {
		for _, e := range ents {
			if e.Ref == norm {
				return e, nil
			}
		}
	}
	if isID {
		var hits []Entry
		for _, e := range ents {
			if e.Summary.ID != nil && *e.Summary.ID == ref {
				hits = append(hits, e)
			}
		}
		switch len(hits) {
		case 1:
			return hits[0], nil
		case 0:
		default:
			refs := make([]string, len(hits))
			for i, h := range hits {
				refs[i] = ui.SafeLine(h.Ref)
			}
			return Entry{}, fmt.Errorf("id %q is ambiguous, use a path: %s", ui.SafeLine(ref), strings.Join(refs, ", "))
		}
	}
	return Entry{}, fmt.Errorf("%w: %s", ErrNotFound, ui.SafeLine(ref))
}

// Raw is the note file exactly as written (read confined to the root, for
// show) and the note with its body redacted.
func (s Store) Raw(ctx context.Context, ref string) ([]byte, Note, error) {
	e, err := s.resolve(ctx, ref)
	if err != nil {
		return nil, Note{}, err
	}
	data, info, err := s.FS.ReadFileBeneath(s.Root.Resolved, e.Ref, s.Limits.MaxNoteBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, Note{}, fmt.Errorf("%w: %s", ErrNotFound, ui.SafeLine(ref))
		}
		return nil, Note{}, err
	}
	parsed := ParseNote(e.Ref, data, FileMeta{Size: info.Size(), Mtime: info.ModTime()}, s.projectIDs())
	sums, err := s.Evaluate(ctx, []Summary{e.Summary})
	if err != nil {
		return nil, Note{}, err
	}
	n := Note{Summary: sums[0], Body: index.Redact(parsed.Body)}
	return data, n, nil
}

// Get is the note with its body redacted.
func (s Store) Get(ctx context.Context, ref string) (Note, error) {
	_, n, err := s.Raw(ctx, ref)
	return n, err
}

// GetFiltered is Get for a note that passes f (project, Within, archived;
// other fields are ignored): both the indexed entry and the file as read now
// must pass, so a note changed since the index cannot slip through. A note
// that does not pass is ErrNotFound, indistinguishable from a missing one.
func (s Store) GetFiltered(ctx context.Context, ref string, f Filter) (Note, error) {
	notFound := fmt.Errorf("%w: %s", ErrNotFound, ui.SafeLine(ref))
	scope := Filter{Project: f.Project, Within: f.Within, Archived: f.Archived}
	norm, perr := NormRef(ref)
	isID := ValidNoteID(ref)
	if perr != nil && !isID {
		return Note{}, fmt.Errorf("invalid note reference %q: %v", ui.SafeLine(ref), perr)
	}
	if _, err := s.Refresh(ctx); err != nil {
		return Note{}, err
	}
	// Only entries that pass the filter are candidates, so an ambiguous id
	// never names a note outside it.
	var kept []Entry
	for _, e := range s.Entries() {
		if scope.keeps(e.Summary) {
			kept = append(kept, e)
		}
	}
	e, err := lookupIn(kept, ref, norm, perr, isID)
	if err != nil {
		return Note{}, err
	}
	data, info, err := s.FS.ReadFileBeneath(s.Root.Resolved, e.Ref, s.Limits.MaxNoteBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Note{}, notFound
		}
		return Note{}, err
	}
	parsed := ParseNote(e.Ref, data, FileMeta{Size: info.Size(), Mtime: info.ModTime()}, s.projectIDs())
	if !scope.keeps(parsed.Summary) {
		return Note{}, notFound
	}
	sums, err := s.Evaluate(ctx, []Summary{e.Summary})
	if err != nil {
		return Note{}, err
	}
	return Note{Summary: sums[0], Body: index.Redact(parsed.Body)}, nil
}

func (s Store) projectIDs() []string {
	ids := make([]string, len(s.Projects))
	for i, p := range s.Projects {
		ids[i] = p.ID
	}
	return ids
}

// RedactedSkips is skips as the manifest keeps them (redacted and capped),
// for JSON output.
func RedactedSkips(in []Skip) []Skip { return storedSkips(in) }

// Reindex drops the cache and builds it again.
func (s Store) Reindex(ctx context.Context) (Report, error) {
	release, err := s.tryLock()
	if err != nil {
		return Report{}, err
	}
	err = os.RemoveAll(s.CacheDir)
	release()
	if err != nil {
		return Report{}, err
	}
	return s.Refresh(ctx)
}
