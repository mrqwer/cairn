package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// CacheRoots decides where a cache trim may delete. A cache path is
// resolved through every symlink; the result must sit strictly inside the
// resolved Home or CacheHome and must not equal, contain or sit inside a
// protected directory (secrets, keyrings, config, project roots).
type CacheRoots struct {
	Home      string
	CacheHome string   // $XDG_CACHE_HOME without the app suffix; may be empty
	Projects  []string // workspace project roots ("~/..." or absolute)
	// Protect lists more directories ("~/..." or absolute) a path may not
	// equal, contain or sit inside.
	Protect []string
}

// TmpProtected are the directories a [[host.disk.tmp]] path may not equal,
// contain or sit inside besides the cache ones: a tmpfiles rule ages files
// out recursively, so ~/projects and the XDG config, state and data homes
// (the defaults and xdgHomes, the user's own values) are refused.
func TmpProtected(xdgHomes ...string) []string {
	out := []string{"~/projects", "~/.config", "~/.local/state", "~/.local/share"}
	for _, h := range xdgHomes {
		if filepath.IsAbs(h) && filepath.Clean(h) == h {
			out = append(out, h)
		}
	}
	return out
}

// protectedUnderHome are never cleaned, nor anything containing them.
var protectedUnderHome = []string{".ssh", ".gnupg", ".password-store", ".local/share/keyrings", ".config"}

func (r CacheRoots) expand(p string) string {
	switch {
	case p == "~":
		return r.Home
	case strings.HasPrefix(p, "~/"):
		return r.Home + "/" + p[2:]
	}
	return p
}

// ResolvePath resolves every symlink in p. A missing tail is kept as
// written below its longest existing ancestor.
func ResolvePath(p string) (string, error) {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return "", errors.New("path must be absolute and clean")
	}
	var tail []string
	cur := p
	for {
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(append([]string{r}, tail...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if cur == "/" {
			return "", err
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = filepath.Dir(cur)
	}
}

func inside(p, dir string) bool { return strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/") }

// foldOverlap reports whether a equals, contains or sits inside b,
// comparing path elements case-insensitively (casefold filesystems).
func foldOverlap(a, b string) bool {
	ea := strings.Split(strings.Trim(a, "/"), "/")
	eb := strings.Split(strings.Trim(b, "/"), "/")
	n := min(len(ea), len(eb))
	for i := 0; i < n; i++ {
		if !strings.EqualFold(ea[i], eb[i]) {
			return false
		}
	}
	return true
}

// protected lists the directories (written and resolved) that no cache
// may equal, contain or sit inside.
func (r CacheRoots) protected(home string) []string {
	var prot []string
	for _, d := range protectedUnderHome {
		prot = append(prot, filepath.Join(home, d), filepath.Join(filepath.Clean(r.Home), d))
	}
	for _, pr := range slices.Concat(r.Projects, r.Protect) {
		if p := filepath.Clean(r.expand(pr)); filepath.IsAbs(p) {
			prot = append(prot, p)
			if rp, err := ResolvePath(p); err == nil {
				prot = append(prot, rp)
			}
		}
	}
	return prot
}

// cacheHome returns the written and resolved XDG cache directory when it
// is usable as a base: absolute, clean, resolving strictly inside home
// and clear of protected directories. Otherwise ok is false and only home
// is a base.
func (r CacheRoots) cacheHome(home string) (written, resolved string, ok bool) {
	c := r.CacheHome
	if c == "" || !filepath.IsAbs(c) || filepath.Clean(c) != c {
		return "", "", false
	}
	rc, err := ResolvePath(c)
	if err != nil || !inside(rc, home) {
		return "", "", false
	}
	for _, pr := range r.protected(home) {
		if foldOverlap(rc, pr) {
			return "", "", false
		}
	}
	return c, rc, true
}

// CheckTmp is Check for a tmp rule path: r.Protect should hold
// TmpProtected, and the cache home itself is refused too (caches have
// their own caps).
func (r CacheRoots) CheckTmp(p string) (string, error) {
	res, err := r.Check(p)
	if err != nil {
		return "", err
	}
	c := r.CacheHome
	if c == "" || !filepath.IsAbs(c) {
		c = filepath.Join(r.Home, ".cache")
	}
	if rc, err := ResolvePath(filepath.Clean(c)); err == nil && res == rc {
		return "", fmt.Errorf("%s is the cache directory; use [[host.disk.cache]] with a cap", p)
	}
	return res, nil
}

// Check returns the resolved cache root for p or why it is refused.
func (r CacheRoots) Check(p string) (string, error) {
	if r.Home == "" || !filepath.IsAbs(r.Home) {
		return "", errors.New("home is not known")
	}
	res, err := ResolvePath(r.expand(p))
	if err != nil {
		return "", err
	}
	home, err := ResolvePath(filepath.Clean(r.Home))
	if err != nil {
		return "", err
	}
	type base struct{ written, resolved string }
	bases := []base{{filepath.Clean(r.Home), home}}
	if w, rc, ok := r.cacheHome(home); ok {
		bases = append(bases, base{w, rc})
	}
	// No symlink below a base: the resolved path must be the written one
	// with only the base resolved.
	lex := filepath.Clean(r.expand(p))
	ok := false
	for _, b := range bases {
		if inside(res, b.resolved) && (inside(lex, b.written) && res == b.resolved+lex[len(b.written):] || inside(lex, b.resolved) && res == lex) {
			ok = true
		}
	}
	if !ok {
		if inside(res, home) {
			// Reached through a symlink below home: say how to allow it.
			dir := res
			for d := filepath.Dir(lex); inside(d, filepath.Clean(r.Home)); d = filepath.Dir(d) {
				if fi, err := os.Lstat(d); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
					if rd, err := ResolvePath(d); err == nil {
						dir = rd
					}
				}
			}
			return "", fmt.Errorf("%s is reached through a symlink (resolves to %s); set XDG_CACHE_HOME=%s or use the real path", p, res, dir)
		}
		return "", fmt.Errorf("%s resolves to %s, which is not inside the home or cache directory", p, res)
	}
	if res == home || inside(home, res) {
		return "", fmt.Errorf("%s resolves to home or one of its parents", p)
	}
	for _, pr := range r.protected(home) {
		if foldOverlap(res, pr) {
			return "", fmt.Errorf("%s resolves to %s, which overlaps protected %s", p, res, pr)
		}
	}
	return res, nil
}
