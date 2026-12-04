package knowledge

import "testing"

func TestMatchTable(t *testing.T) {
	cases := []struct {
		pat, rel  string
		dir, want bool
	}{
		{"*.tmp", "a.tmp", false, true},
		{"*.tmp", "sub/a.tmp", false, true},
		{"*.tmp", "a.md", false, false},
		{"?.md", "a.md", false, true},
		{"?.md", "ab.md", false, false},
		{"[ab].md", "b.md", false, true},
		{"[!ab].md", "b.md", false, false},
		{"[!ab].md", "c.md", false, true},
		{"drafts", "drafts", true, true},
		{"drafts", "a/drafts/x.md", false, true},
		{"drafts/", "drafts", true, true},
		{"drafts/", "drafts", false, false},
		{"drafts/", "drafts/x.md", false, true},
		{"/top", "top", true, true},
		{"/top", "a/top", true, false},
		{"a/b", "a/b", false, true},
		{"a/b", "x/a/b", false, false},
		{"a/*.md", "a/x.md", false, true},
		{"a/*.md", "a/b/x.md", false, false},
		{"**/x.md", "x.md", false, true},
		{"**/x.md", "p/q/x.md", false, true},
		{"a/**", "a/b/c.md", false, true},
		{"a/**", "a", true, false},
		{"a/**/z.md", "a/z.md", false, true},
		{"a/**/z.md", "a/b/c/z.md", false, true},
		{"a/**/z.md", "b/z.md", false, false},
		{"*", "", true, false},
		{"[", "x", false, false},
	}
	for _, c := range cases {
		if got := Match([]string{c.pat}, c.rel, c.dir); got != c.want {
			t.Errorf("Match(%q, %q, dir=%v) = %v, want %v", c.pat, c.rel, c.dir, got, c.want)
		}
	}
	if Match(nil, "a", false) || !Match([]string{"no", "a"}, "a", false) {
		t.Fatal("pattern list")
	}
}
