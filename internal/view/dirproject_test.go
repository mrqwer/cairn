package view

import "testing"

func TestProjectOfDir(t *testing.T) {
	ps := []DirProject{
		{ID: "app", Root: "/src/app", Dirs: []string{"/src/shared"}},
		{ID: "lib", Root: "/src/app/vendor/lib"},
		{ID: "wt", Root: "/src/wt", Worktrees: []string{"/src/app/.wt/x"}},
		{ID: "shared", Root: "/src/shared"},
	}
	for dir, want := range map[string]string{
		"/src/app":              "app",
		"/src/app/cmd":          "app",
		"/src/app/vendor/lib/a": "lib",
		"/src/app/.wt/x/y":      "wt",
		"/src/shared/z":         "shared", // a root beats another's dir of equal length
		"/src/application":      "",
		"/elsewhere":            "",
	} {
		p, ok := ProjectOfDir(ps, dir)
		if ok != (want != "") || p.ID != want {
			t.Errorf("%s: %q %v, want %q", dir, p.ID, ok, want)
		}
	}
}
