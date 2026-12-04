package knowledge

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
)

func TestFilterWithinKeepsOnlyListedProjects(t *testing.T) {
	s, root := newStore(t)
	s.Projects = []Project{{ID: "api", Root: t.TempDir()}, {ID: "web", Root: t.TempDir()}}
	put(t, root, "api/a.md", "---\nproject: api\n---\nzzz\n")
	put(t, root, "web/b.md", "---\nproject: web\n---\nzzz\n")
	put(t, root, "free.md", "zzz\n")
	cases := []struct {
		within []string
		want   string
	}{
		{nil, "api/a.md,free.md,web/b.md"},
		{[]string{"api", ""}, "api/a.md,free.md"},
		{[]string{""}, "free.md"},
	}
	for _, c := range cases {
		hits := find(t, s, "zzz", Filter{Within: c.within})
		if got := sortedRefs(hits); got != c.want {
			t.Errorf("within %q: got %q want %q", c.within, got, c.want)
		}
	}
}

func TestFilterLineKeepsRangesContainingIt(t *testing.T) {
	s, root := newStore(t)
	s.Projects = []Project{{ID: "api", Root: t.TempDir()}}
	put(t, root, "r.md", "---\ncairn: 1\nproject: api\nanchors:\n  - api:pool.go#L10-20\n---\nx\n")
	put(t, root, "f.md", "---\ncairn: 1\nproject: api\nanchors:\n  - api:pool.go\n---\nx\n")
	put(t, root, "d.md", "---\ncairn: 1\nproject: api\nanchors:\n  - api:internal\n---\nx\n")
	put(t, root, "o.md", "---\ncairn: 1\nproject: api\nanchors:\n  - api:pool.go#L30\n---\nx\n")
	ctx := context.Background()
	got := func(f Filter) string {
		sums, err := s.Status(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		hs := make([]Hit, len(sums))
		for i, m := range sums {
			hs[i] = Hit{Summary: m}
		}
		return sortedRefs(hs)
	}
	if g := got(Filter{Anchor: "api:pool.go", Line: 15}); g != "f.md,r.md" {
		t.Fatalf("line 15: %q", g)
	}
	if g := got(Filter{Anchor: "api:pool.go", Line: 30}); g != "f.md,o.md" {
		t.Fatalf("line 30: %q", g)
	}
	if g := got(Filter{Anchor: "api:internal/db.go", Line: 3}); g != "d.md" {
		t.Fatalf("dir: %q", g)
	}
	if g := got(Filter{Anchor: "api:pool.go"}); g != "f.md,o.md,r.md" {
		t.Fatalf("no line: %q", g)
	}
}

func TestGetFilteredHidesOutOfScopeAndArchived(t *testing.T) {
	s, root := newStore(t)
	s.Projects = []Project{{ID: "api", Root: t.TempDir()}, {ID: "web", Root: t.TempDir()}}
	put(t, root, "api/a.md", "---\ncairn: 1\nid: AID\nproject: api\n---\nzzz\n")
	put(t, root, "web/b.md", "---\ncairn: 1\nid: BID\nproject: web\n---\nzzz\n")
	put(t, root, "api/old.md", "---\ncairn: 1\nproject: api\narchived: 2026-01-01T00:00:00Z\n---\nzzz\n")
	ctx := context.Background()
	f := Filter{Within: []string{"api", ""}}
	if n, err := s.GetFiltered(ctx, "AID", f); err != nil || n.Ref != "api/a.md" {
		t.Fatalf("in scope: %v %v", err, n.Ref)
	}
	for _, ref := range []string{"BID", "web/b.md", "web/b", "api/old.md"} {
		if _, err := s.GetFiltered(ctx, ref, f); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: got %v, want not found", ref, err)
		}
	}
}

func TestGetFilteredChecksTheFileAsReadNow(t *testing.T) {
	s, root := newStore(t)
	s.Projects = []Project{{ID: "api", Root: t.TempDir()}, {ID: "web", Root: t.TempDir()}}
	put(t, root, "n.md", "---\nproject: api\n---\nzzz\n")
	refresh(t, s)
	// the file moves to another project after the index was built
	put(t, root, "n.md", "---\nproject: web\n---\nsecret of web\n")
	s.NoRefresh = true
	if _, err := s.GetFiltered(context.Background(), "n.md", Filter{Within: []string{"api", ""}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestNoRefreshUsesLastManifest(t *testing.T) {
	s, root := newStore(t)
	put(t, root, "a.md", "zzz\n")
	refresh(t, s)
	put(t, root, "b.md", "zzz\n")
	s.NoRefresh = true
	if got := sortedRefs(find(t, s, "zzz", Filter{})); got != "a.md" {
		t.Fatalf("got %q", got)
	}
	s.NoRefresh = false
	if got := sortedRefs(find(t, s, "zzz", Filter{})); got != "a.md,b.md" {
		t.Fatalf("got %q", got)
	}
}

func sortedRefs(hits []Hit) string {
	refs := make([]string, len(hits))
	for i, h := range hits {
		refs[i] = h.Ref
	}
	sort.Strings(refs)
	return strings.Join(refs, ",")
}

func TestGetFilteredAmbiguousIDNamesOnlyKeptNotes(t *testing.T) {
	s, root := newStore(t)
	s.Projects = []Project{{ID: "api", Root: t.TempDir()}, {ID: "web", Root: t.TempDir()}}
	put(t, root, "api/a.md", "---\ncairn: 1\nid: dup\nproject: api\n---\nx\n")
	put(t, root, "web/b.md", "---\ncairn: 1\nid: dup\nproject: web\n---\nx\n")
	put(t, root, "web/c.md", "---\ncairn: 1\nid: dup2\nproject: web\n---\nx\n")
	put(t, root, "api/d.md", "---\ncairn: 1\nid: dup2\nproject: api\n---\nx\n")
	put(t, root, "e.md", "---\ncairn: 1\nid: dup2\n---\nx\n")
	f := Filter{Within: []string{"api", ""}}
	if n, err := s.GetFiltered(context.Background(), "dup", f); err != nil || n.Ref != "api/a.md" {
		t.Fatalf("%v %v", err, n.Ref)
	}
	_, err := s.GetFiltered(context.Background(), "dup2", f)
	if err == nil || strings.Contains(err.Error(), "web/") || !strings.Contains(err.Error(), "api/d.md") {
		t.Fatalf("got %v", err)
	}
}
