// Package nvim installs cairn's Neovim runtime directory and checks it for
// cairn doctor. The files themselves live in the top-level nvim package.
package nvim

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
	runtime "github.com/mrqwer/cairn/v3/nvim"
)

// Dir is the installed runtime directory: <Data>/nvim (~/.local/share/cairn/nvim).
func Dir(d xdg.Dirs) string { return filepath.Join(d.Data, "nvim") }

// Change kinds of Plan and Install.
const (
	KindCreate = "create"
	KindUpdate = "update"
	KindSame   = "same"
)

// States of an installed directory.
const (
	StateMissing  = "missing"
	StateCurrent  = "current"
	StateOutdated = "outdated"
)

// Change is what install does to one embedded file (Rel is slash-separated
// below the runtime directory).
type Change struct {
	Rel  string
	Kind string
}

var root = fsx.Root{}

// files are the embedded paths, sorted.
func files() ([]string, error) {
	var out []string
	err := fs.WalkDir(runtime.Files, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return err
	})
	sort.Strings(out)
	return out, err
}

// Plan compares dir with the embedded files without writing.
func Plan(dir string) ([]Change, error) {
	names, err := files()
	if err != nil {
		return nil, err
	}
	out := make([]Change, 0, len(names))
	for _, f := range names {
		want, err := runtime.Files.ReadFile(f)
		if err != nil {
			return nil, err
		}
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		switch {
		case errors.Is(err, os.ErrNotExist):
			out = append(out, Change{f, KindCreate})
		case err != nil:
			return nil, err
		case bytes.Equal(got, want):
			out = append(out, Change{f, KindSame})
		default:
			out = append(out, Change{f, KindUpdate})
		}
	}
	return out, nil
}

// State is missing (no embedded file present), current or outdated.
func State(dir string) string {
	cs, err := Plan(dir)
	if err != nil {
		return StateOutdated
	}
	created, same := 0, 0
	for _, c := range cs {
		switch c.Kind {
		case KindCreate:
			created++
		case KindSame:
			same++
		}
	}
	switch {
	case created == len(cs):
		return StateMissing
	case same == len(cs):
		return StateCurrent
	}
	return StateOutdated
}

// Install writes every embedded file that is missing or differs (atomic,
// mode 0644; directories 0755) and returns what it did.
func Install(dir string) ([]Change, error) {
	cs, err := Plan(dir)
	if err != nil {
		return nil, err
	}
	base := filepath.Dir(dir)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, err
	}
	for _, c := range cs {
		if c.Kind == KindSame {
			continue
		}
		data, err := runtime.Files.ReadFile(c.Rel)
		if err != nil {
			return nil, err
		}
		if err := root.WriteAtomicBeneath(base, filepath.Base(dir)+"/"+c.Rel, data, 0o644); err != nil {
			return nil, err
		}
	}
	return cs, nil
}

// Uninstall removes the embedded files present in dir, then the
// directories left empty (dir included). Any other file is kept and
// listed. With dry nothing is removed. On an error, removed holds the
// files already gone and the error names the path that failed.
func Uninstall(dir string, dry bool) (removed, kept []string, err error) {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	names, err := files()
	if err != nil {
		return nil, nil, err
	}
	ours := map[string]bool{}
	for _, f := range names {
		ours[f] = true
	}
	var dirs []string
	err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		switch {
		case rel == ".":
		case d.IsDir():
			dirs = append(dirs, rel)
		case ours[rel]:
			removed = append(removed, rel)
		default:
			kept = append(kept, rel)
		}
		return nil
	})
	if err != nil || dry {
		return removed, kept, err
	}
	base, name := filepath.Dir(dir), filepath.Base(dir)
	planned := removed
	removed = nil
	for _, f := range planned {
		if err := root.RemoveBeneath(base, name+"/"+f); err != nil {
			// What is gone so far is reported; the error names the file.
			return removed, kept, fmt.Errorf("remove %s: %w", filepath.Join(dir, filepath.FromSlash(f)), err)
		}
		removed = append(removed, f)
	}
	// Deepest first; a directory still holding a kept file stays.
	sort.Slice(dirs, func(i, j int) bool { return strings.Count(dirs[i], "/") > strings.Count(dirs[j], "/") })
	for _, d := range append(dirs, ".") {
		rel := name
		if d != "." {
			rel += "/" + d
		}
		if err := root.RemoveEmptyDirBeneath(base, rel); err != nil && !isNotEmpty(err) {
			return removed, kept, fmt.Errorf("remove %s: %w", filepath.Join(base, filepath.FromSlash(rel)), err)
		}
	}
	return removed, kept, nil
}

func isNotEmpty(err error) bool {
	return errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, fs.ErrExist)
}
