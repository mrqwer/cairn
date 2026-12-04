package knowledge

import (
	"context"
	"errors"
	"fmt"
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
