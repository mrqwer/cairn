package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/ui"
)

// ErrNotFound means no note matches the reference.
var ErrNotFound = errors.New("note not found")

const (
	defaultLimit = 20
	maxLimit     = 200
	snippetSpan  = 80
)

// Filter narrows a search. Anchor and Stale are accepted but only honoured
// once staleness exists (Task 10).
type Filter struct {
	Project      string
	Tags         []string
	Type         string
	Anchor, Task string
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

func (f Filter) keeps(s Summary) bool {
	if s.ArchivedAt != nil && !f.Archived {
		return false
	}
	if f.Project != "" && s.Project != f.Project {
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
	rep, err := s.Refresh(ctx)
	if err != nil {
		return nil, rep, err
	}
	ts := terms(q.Words)
	type scored struct {
		hit   Hit
		title bool
	}
	var found []scored
	for _, e := range s.Entries() {
		if err := ctx.Err(); err != nil {
			return nil, rep, err
		}
		if !q.Filter.keeps(e.Summary) {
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
	return hits, rep, nil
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
	ents := s.Entries()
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
	ids := make([]string, len(s.Projects))
	for i, p := range s.Projects {
		ids[i] = p.ID
	}
	parsed := ParseNote(e.Ref, data, FileMeta{Size: info.Size(), Mtime: info.ModTime()}, ids)
	n := Note{Summary: e.Summary, Body: index.Redact(parsed.Body)}
	return data, n, nil
}

// Get is the note with its body redacted.
func (s Store) Get(ctx context.Context, ref string) (Note, error) {
	_, n, err := s.Raw(ctx, ref)
	return n, err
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
