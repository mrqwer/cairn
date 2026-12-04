package knowledge

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

func noteFM(title, extra, updated, body string) string {
	return "---\ntitle: " + title + "\n" + extra + "updated: " + updated + "\n---\n" + body + "\n"
}

func find(t *testing.T, s Store, words string, f Filter) []Hit {
	t.Helper()
	hits, err := s.Find(context.Background(), Query{Words: words, Filter: f})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

func refList(hits []Hit) string {
	var r []string
	for _, h := range hits {
		r = append(r, h.Ref)
	}
	return strings.Join(r, ",")
}

func TestFindAllTermsCaseInsensitive(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "pgxpool Max connections\n")
	put(t, root, "b.md", "pgxpool only\n")
	if got := refList(find(t, s, "PGXPOOL max", Filter{})); got != "a.md" {
		t.Fatalf("got %q", got)
	}
	if got := refList(find(t, s, "nomatch pgxpool", Filter{})); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestFindOrderTitleFirstThenUpdated(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "old-title.md", noteFM("pool sizing", "", "2026-01-01T00:00:00Z", "x"))
	put(t, root, "new-body.md", noteFM("other", "", "2026-06-01T00:00:00Z", "the pool is here"))
	put(t, root, "mid-body.md", noteFM("another", "", "2026-03-01T00:00:00Z", "pool again"))
	if got := refList(find(t, s, "pool", Filter{})); got != "old-title.md,new-body.md,mid-body.md" {
		t.Fatalf("got %q", got)
	}
}

func TestFindFilters(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "---\nproject: api\ntags: [db, perf]\ntype: weird-type\n---\nzzz\n")
	put(t, root, "b.md", "---\nproject: web\ntags: [db]\n---\nzzz\n")
	put(t, root, "c.md", "---\ncairn: 1\nid: ID1\ntask: T9\narchived: 2026-01-01T00:00:00Z\n---\nzzz\n")
	put(t, root, "d.md", "---\ncairn: 1\nid: ID2\ntask: T9\n---\nzzz\n")
	cases := []struct {
		f    Filter
		want string
	}{
		{Filter{Project: "api"}, "a.md"},
		{Filter{Tags: []string{"db"}}, "a.md,b.md"},
		{Filter{Tags: []string{"db", "perf"}}, "a.md"},
		{Filter{Type: "weird-type"}, "a.md"},
		{Filter{Task: "T9"}, "d.md"},
		{Filter{Task: "T9", Archived: true}, "c.md,d.md"},
		{Filter{}, "a.md,b.md,d.md"},
	}
	for _, c := range cases {
		got := find(t, s, "zzz", c.f)
		refs := strings.Split(refList(got), ",")
		m := map[string]bool{}
		for _, r := range refs {
			m[r] = true
		}
		want := strings.Split(c.want, ",")
		if len(m) != len(want) {
			t.Errorf("%+v: got %q want %q", c.f, refList(got), c.want)
			continue
		}
		for _, w := range want {
			if !m[w] {
				t.Errorf("%+v: got %q want %q", c.f, refList(got), c.want)
			}
		}
	}
}

func TestGetByIDPathAndWithoutExt(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "api/x.md", "---\ncairn: 1\nid: my_note-1\ntitle: X\n---\nbody Bearer abcdefghijklmnop12345\n")
	put(t, root, "plain.md", "# Plain\nhi\n")
	ctx := context.Background()
	for _, ref := range []string{"api/x.md", "api/x", "my_note-1"} {
		n, err := s.Get(ctx, ref)
		if err != nil || n.Ref != "api/x.md" {
			t.Fatalf("%s: %v %+v", ref, err, n.Ref)
		}
		if strings.Contains(n.Body, "abcdefghijklmnop") {
			t.Fatalf("body not redacted: %q", n.Body)
		}
	}
	if n, err := s.Get(ctx, "plain"); err != nil || n.Title != "Plain" {
		t.Fatalf("%v %+v", err, n.Title)
	}
	if _, err := s.Get(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	raw, _, err := s.Raw(ctx, "api/x")
	if err != nil || !strings.Contains(string(raw), "abcdefghijklmnop12345") {
		t.Fatalf("raw not raw: %v %q", err, raw)
	}
}

func TestGetAmbiguousIDListsCandidates(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "---\ncairn: 1\nid: dup\n---\nx\n")
	put(t, root, "b.md", "---\ncairn: 1\nid: dup\n---\nx\n")
	_, err := s.Get(context.Background(), "dup")
	if err == nil || !strings.Contains(err.Error(), "a.md") || !strings.Contains(err.Error(), "b.md") || errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestGetExactPathBeatsID(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "dup.md", "# path one\n")
	put(t, root, "z.md", "---\ncairn: 1\nid: dup\n---\nx\n")
	n, err := s.Get(context.Background(), "dup")
	if err != nil || n.Ref != "dup.md" {
		t.Fatalf("%v %v", err, n.Ref)
	}
}

func TestGetRejectsTraversal(t *testing.T) {
	s, _ := newStore(t)
	for _, ref := range []string{"../x", "/etc/passwd", "a/../../x", "a\x00b"} {
		if _, err := s.Get(context.Background(), ref); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%q: got %v", ref, err)
		}
		if _, _, err := s.Raw(context.Background(), ref); err == nil {
			t.Errorf("raw %q accepted", ref)
		}
	}
	// no I/O: the cache was never created
	if ents := s.Entries(); len(ents) != 0 {
		t.Fatal("refreshed before validating")
	}
}

func TestSnippetRuneBoundaryAndRedacted(t *testing.T) {
	text := strings.Repeat("я", 100) + " needle Bearer abcdefghijklmnop12345 " + strings.Repeat("щ", 100) + "\x1b]52;c;AAAA\x07"
	sn := Snippet(text, []string{"NEEDLE"})
	if !utf8.ValidString(sn) || !strings.Contains(sn, "needle") {
		t.Fatalf("bad snippet %q", sn)
	}
	if strings.Contains(sn, "abcdefghijklmnop") || strings.ContainsRune(sn, 0x1b) {
		t.Fatalf("unsafe snippet %q", sn)
	}
	if len(sn) > 2*80+len("needle")+8 {
		t.Fatalf("too long: %d", len(sn))
	}
	if got := Snippet("short text", []string{"zzz"}); got != "short text" {
		t.Fatalf("no match: %q", got)
	}
}

func TestLimitDefaultAndMax(t *testing.T) {
	s, root := newStore(t)
	for i := 0; i < 210; i++ {
		put(t, root, fmt.Sprintf("n%03d.md", i), "word\n")
	}
	if n := len(find(t, s, "word", Filter{})); n != 20 {
		t.Fatalf("default %d", n)
	}
	if n := len(find(t, s, "word", Filter{Limit: 500})); n != 200 {
		t.Fatalf("max %d", n)
	}
	if n := len(find(t, s, "word", Filter{Limit: 3})); n != 3 {
		t.Fatalf("3 -> %d", n)
	}
	l, err := s.List(context.Background(), Filter{Limit: 5})
	if err != nil || len(l) != 5 {
		t.Fatalf("list %d %v", len(l), err)
	}
}

func TestReindexRebuilds(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "x\n")
	refresh(t, s)
	rep, err := s.Reindex(context.Background())
	if err != nil || rep.Notes != 1 || rep.Read != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
}

// anchorEnv is a git project "p" with notes anchored on files and directories.
func anchorEnv(t *testing.T) (*confirmEnv, map[string]string) {
	t.Helper()
	e := newConfirmEnv(t)
	e.r.write("internal/db/pool.go", numbered(1, 40))
	e.r.write("internal/db/conn.go", numbered(1, 40))
	e.r.write("web/app.go", numbered(1, 40))
	e.r.commit("one")
	refs := map[string]string{
		"file": e.add("File", "p:internal/db/pool.go"),
		"dir":  e.add("Dir", "p:internal/db"),
		"web":  e.add("Web", "p:web/app.go"),
		"none": e.add("None"),
	}
	return e, refs
}

func TestFilterAnchorDirectoryContains(t *testing.T) {
	e, refs := anchorEnv(t)
	got := func(f Filter) string {
		hits, err := e.s.Find(context.Background(), Query{Filter: f})
		if err != nil {
			t.Fatal(err)
		}
		var r []string
		for _, h := range hits {
			r = append(r, h.Ref)
		}
		sort.Strings(r)
		return strings.Join(r, ",")
	}
	want := func(keys ...string) string {
		var r []string
		for _, k := range keys {
			r = append(r, refs[k])
		}
		sort.Strings(r)
		return strings.Join(r, ",")
	}
	// A file matches the note anchored on it and the note anchored on its directory.
	if g := got(Filter{Anchor: "internal/db/pool.go"}); g != want("file", "dir") {
		t.Fatalf("file: %q", g)
	}
	if g := got(Filter{Anchor: "p:internal/db/pool.go"}); g != want("file", "dir") {
		t.Fatalf("project form: %q", g)
	}
	if g := got(Filter{Anchor: "internal/db/conn.go"}); g != want("dir") {
		t.Fatalf("conn: %q", g)
	}
	if g := got(Filter{Anchor: "web/app.go"}); g != want("web") {
		t.Fatalf("web: %q", g)
	}
	if g := got(Filter{Anchor: "nothing/here.go"}); g != "" {
		t.Fatalf("no match must be empty, got %q", g)
	}
	// A prefix that is not a path boundary does not match.
	if g := got(Filter{Anchor: "internal/dbx/pool.go"}); g != "" {
		t.Fatalf("boundary: %q", g)
	}
	if _, err := e.s.Find(context.Background(), Query{Filter: Filter{Anchor: "../etc/passwd"}}); err == nil {
		t.Fatal("an unusable anchor filter must be an error, not unfiltered results")
	}
}

func TestFilterStale(t *testing.T) {
	e, refs := anchorEnv(t)
	e.r.write("web/app.go", numbered(100, 140))
	e.r.commit("change web")
	hits, err := e.s.Find(context.Background(), Query{Filter: Filter{Stale: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Ref != refs["web"] || !hits[0].Stale || hits[0].Anchors[0].State != StateChanged {
		t.Fatalf("%+v", hits)
	}
	// Stale applies before the limit: a stale note is not cut by newer fresh ones.
	hits, err = e.s.Find(context.Background(), Query{Filter: Filter{Stale: true, Limit: 1}})
	if err != nil || len(hits) != 1 {
		t.Fatalf("%v %+v", err, hits)
	}
	// Combined with the anchor filter.
	hits, _ = e.s.Find(context.Background(), Query{Filter: Filter{Stale: true, Anchor: "internal/db/pool.go"}})
	if len(hits) != 0 {
		t.Fatalf("%+v", hits)
	}
	// Find, List and Get report anchor states without the filter.
	all, _ := e.s.List(context.Background(), Filter{})
	states := map[string]string{}
	for _, s := range all {
		if len(s.Anchors) > 0 {
			states[s.Ref] = s.Anchors[0].State
		}
	}
	if states[refs["web"]] != StateChanged || states[refs["file"]] != StateFresh {
		t.Fatalf("%v", states)
	}
}

func TestStatusOrderAndCounts(t *testing.T) {
	e, refs := anchorEnv(t)
	e.r.write("web/app.go", numbered(100, 140))
	e.r.write("internal/db/conn.go", numbered(100, 140))
	e.r.commit("changes")
	put(t, e.s.Root.Path, "foreign.md", "# f\n")
	sums, err := e.s.Status(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 5 {
		t.Fatalf("want every non-archived note, got %d", len(sums))
	}
	var order []string
	for _, s := range sums {
		order = append(order, s.Ref)
	}
	stale := map[string]bool{refs["web"]: true, refs["dir"]: true}
	if !stale[order[0]] || !stale[order[1]] || stale[order[2]] {
		t.Fatalf("stale first: %v", order)
	}
	for _, s := range sums[:2] {
		if !s.Stale || s.StaleWhy == "" {
			t.Fatalf("%+v", s)
		}
	}
	// Archived notes are left out unless asked for.
	ed := prep(t, e.s, Change{Verb: VerbArchive, Ref: refs["web"]})
	apply(t, e.s, e.h, ed)
	sums, _ = e.s.Status(context.Background(), Filter{})
	if len(sums) != 4 {
		t.Fatalf("archived listed: %d", len(sums))
	}
	sums, _ = e.s.Status(context.Background(), Filter{Archived: true})
	if len(sums) != 5 {
		t.Fatalf("with archived: %d", len(sums))
	}
}

func anchorRefs(t *testing.T, s Store, f Filter) string {
	t.Helper()
	hits, err := s.Find(context.Background(), Query{Filter: f})
	if err != nil {
		t.Fatal(err)
	}
	var r []string
	for _, h := range hits {
		r = append(r, h.Ref)
	}
	sort.Strings(r)
	return strings.Join(r, ",")
}

func TestFilterAnchorAbsolutePathInsideProject(t *testing.T) {
	e, refs := anchorEnv(t)
	abs := filepath.Join(e.r.Dir, "internal/db/pool.go")
	want := []string{refs["file"], refs["dir"]}
	sort.Strings(want)
	if g := anchorRefs(t, e.s, Filter{Anchor: abs}); g != strings.Join(want, ",") {
		t.Fatalf("absolute: %q want %q", g, want)
	}
	// A directory filter also matches the anchors beneath it.
	if g := anchorRefs(t, e.s, Filter{Anchor: filepath.Join(e.r.Dir, "web")}); g != refs["web"] {
		t.Fatalf("dir filter: %q", g)
	}
	if g := anchorRefs(t, e.s, Filter{Anchor: filepath.Join(e.r.Dir, "elsewhere.go")}); g != "" {
		t.Fatalf("%q", g)
	}
}

func TestFilterAnchorRepoRelativeWhenProjectIsSubdir(t *testing.T) {
	r := newTestRepo(t)
	r.write("svc/db/pool.go", numbered(1, 30))
	r.write("top.go", numbered(1, 30))
	r.commit("one")
	sub := filepath.Join(r.Dir, "svc")
	s, h := writeStore(t, Project{ID: "p", Root: sub})
	ed := prep(t, s, Change{Verb: VerbAdd, Title: "N", Project: "p", Body: "b\n", Anchors: anchors(t, "p:db/pool.go")})
	apply(t, s, h, ed)
	for _, f := range []string{"db/pool.go", "p:db/pool.go", "svc/db/pool.go", "svc/db", filepath.Join(sub, "db/pool.go")} {
		if g := anchorRefs(t, s, Filter{Anchor: f}); g != ed.Ref {
			t.Fatalf("filter %q: got %q", f, g)
		}
	}
	if g := anchorRefs(t, s, Filter{Anchor: "top.go"}); g != "" {
		t.Fatalf("%q", g)
	}
}

func TestFilterAnchorUnmappableIsAnError(t *testing.T) {
	e, _ := anchorEnv(t)
	_, err := e.s.Find(context.Background(), Query{Filter: Filter{Anchor: "ghost:x.go"}})
	if err == nil || !strings.Contains(err.Error(), "ghost:x.go") {
		t.Fatalf("got %v", err)
	}
	s, _ := writeStore(t) // no projects: a relative path maps nowhere
	_, err = s.Find(context.Background(), Query{Filter: Filter{Anchor: "x.go"}})
	if err == nil || !strings.Contains(err.Error(), "x.go") {
		t.Fatalf("got %v", err)
	}
}
