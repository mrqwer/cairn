package config

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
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
	allowed := []string{home}
	if r.CacheHome != "" && filepath.IsAbs(r.CacheHome) {
		if c, err := ResolvePath(filepath.Clean(r.CacheHome)); err == nil {
			allowed = append(allowed, c)
		}
	}
	// No symlink below home or the cache directory: the resolved path must
	// be the written one with only that base resolved.
	lex := filepath.Clean(r.expand(p))
	ok := false
	for i, a := range allowed {
		base := filepath.Clean(r.Home)
		if i == 1 {
			base = filepath.Clean(r.CacheHome)
		}
		if inside(res, a) && (inside(lex, base) && res == a+lex[len(base):] || inside(lex, a) && res == lex) {
			ok = true
		}
	}
	if !ok {
		return "", fmt.Errorf("%s resolves to %s, which is not inside the home or cache directory, or is reached through a symlink", p, res)
	}
	if res == home || inside(home, res) {
		return "", fmt.Errorf("%s resolves to home or one of its parents", p)
	}
	var prot []string
	for _, d := range protectedUnderHome {
		prot = append(prot, filepath.Join(home, d))
		prot = append(prot, filepath.Join(r.Home, d))
	}
	for _, pr := range r.Projects {
		prot = append(prot, filepath.Clean(r.expand(pr)))
	}
	for _, pr := range prot {
		if !filepath.IsAbs(pr) {
			continue
		}
		rp, err := ResolvePath(pr)
		if err != nil {
			continue
		}
		if res == rp || inside(res, rp) || inside(rp, res) {
			return "", fmt.Errorf("%s resolves to %s, which overlaps protected %s", p, res, rp)
		}
	}
	return res, nil
}
