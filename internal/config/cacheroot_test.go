package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/config"
)

func mk(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func ln(t *testing.T, target, link string) {
	t.Helper()
	mk(t, filepath.Dir(link))
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// TestCacheRootResolvesSymlinks reproduces the review's attacks: a cache
// path reaching outside the caches through a symlinked parent.
func TestCacheRootResolvesSymlinks(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home/u")
	mk(t, filepath.Join(home, "projects"))
	mk(t, filepath.Join(home, ".ssh"))
	mk(t, filepath.Join(home, "work/app"))
	rootLike := filepath.Join(base, "rootlike")
	mk(t, filepath.Join(rootLike, "usr"))

	cases := []struct {
		name, path string
		setup      func(home string)
	}{
		{"parent link to home", "~/.cache/lnk/projects", func(h string) { ln(t, h, filepath.Join(h, ".cache/lnk")) }},
		{"cache dir link to root", "~/.cache2/usr", func(h string) { ln(t, rootLike, filepath.Join(h, ".cache2")) }},
		{"ancestor of home", filepath.Dir(home), nil},
		{"home", "~", nil},
		{"outside home", rootLike, nil},
		{"contains ssh", "~", nil},
		{"link into ssh", "~/.cache/s", func(h string) { ln(t, filepath.Join(h, ".ssh"), filepath.Join(h, ".cache/s")) }},
		{"inside password store", "~/.password-store/x", nil},
		{"keyrings", "~/.local/share/keyrings", nil},
		{"config", "~/.config/x", nil},
		{"project root", "~/work/app/.cache", nil},
		{"contains project", "~/work", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.setup != nil {
				c.setup(home)
			}
			r := config.CacheRoots{Home: home, CacheHome: filepath.Join(home, ".cache"), Projects: []string{"~/work/app"}}
			if got, err := r.Check(c.path); err == nil {
				t.Fatalf("%s accepted as %s", c.path, got)
			}
		})
	}
	r := config.CacheRoots{Home: home, CacheHome: filepath.Join(home, ".cache")}
	for _, ok := range []string{"~/.cache/go-build", "~/.npm/_cacache", "~/.local/share/pnpm/store"} {
		got, err := r.Check(ok)
		if err != nil {
			t.Fatalf("%s refused: %v", ok, err)
		}
		if !strings.HasPrefix(got, home+"/") {
			t.Fatalf("%s resolved to %s", ok, got)
		}
	}
}

func TestValidateCacheThroughSymlinkRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	ln(t, home, filepath.Join(home, ".cache/lnk"))
	cfg := loadUser(t, "[[host.disk.cache]]\nname=\"x\"\npath=\"~/.cache/lnk/projects\"\nmax=\"1G\"\n")
	if errs := cfg.Validate(); len(errs) == 0 {
		t.Fatal("cache through a symlink to home accepted")
	}
}

func TestCacheHomeMustBeInsideHome(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home/u")
	mk(t, home)
	outside := filepath.Join(base, "outside")
	mk(t, outside)
	for _, ch := range []string{"/", filepath.Dir(base), "relative/cache", home, filepath.Join(home, ".ssh")} {
		r := config.CacheRoots{Home: home, CacheHome: ch}
		if got, err := r.Check(outside); err == nil {
			t.Errorf("XDG_CACHE_HOME=%s: %s accepted as %s", ch, outside, got)
		}
	}
	ok := filepath.Join(home, "c")
	mk(t, ok)
	if _, err := (config.CacheRoots{Home: home, CacheHome: ok}).Check(filepath.Join(ok, "x")); err != nil {
		t.Fatal(err)
	}
}

func TestProtectedNamesCaseInsensitive(t *testing.T) {
	home := t.TempDir()
	r := config.CacheRoots{Home: home}
	for _, p := range []string{"~/.SSH/x", "~/.GnuPG", "~/.Config/foo", "~/.local/SHARE/Keyrings"} {
		if _, err := r.Check(p); err == nil {
			t.Errorf("%s accepted", p)
		}
	}
	r.Projects = []string{"~/Work/App"}
	if _, err := r.Check("~/work/app/x"); err == nil {
		t.Error("project root differing in case accepted")
	}
}

func TestSymlinkRefusalSuggestsCacheHome(t *testing.T) {
	home := t.TempDir()
	real := filepath.Join(home, "data/cache")
	mk(t, real)
	ln(t, real, filepath.Join(home, ".cache"))
	_, err := config.CacheRoots{Home: home}.Check("~/.cache/go-build")
	if err == nil || !strings.Contains(err.Error(), "XDG_CACHE_HOME="+real) {
		t.Fatalf("err = %v", err)
	}
}
