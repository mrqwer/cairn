package confighub

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"golang.org/x/sys/unix"
)

// ErrBaseMissing is returned when a tool's base directory does not exist.
// A base is never created.
var ErrBaseMissing = errors.New("base directory missing")

// ErrBaseOutside is returned for a base that is not inside the home, a
// project root, cairn's XDG directories or a follow root, or that is inside
// a secrets directory.
var ErrBaseOutside = errors.New("base outside allowed roots")

// ErrProjectUnknown is returned when a {repo} base names no registered
// project.
var ErrProjectUnknown = errors.New("no registered project")

const maxConfigFile = 8 << 20

// Resolved is a target bound to one item: Base is the symlink-resolved base
// directory, Rel the confined relative path below it.
type Resolved struct {
	Tool string
	// Binary is the tool's binary as the descriptor names it (what a
	// native target runs).
	Binary    string
	Target    Target
	Base, Rel string
	Abs, Key  string
}

func serr(format string, a ...any) error {
	return errors.New(ui.SafeLine(fmt.Sprintf(format, a...)))
}

// expand replaces {name} and {env:NAME|default} in s. vars resolves plain
// names; getenv resolves env references and nothing else reads the process
// environment. The default of an env reference may itself use templates.
func expand(s string, vars func(string) (string, bool), getenv func(string) string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			b.WriteByte(s[i])
			continue
		}
		depth, j := 0, -1
		for k := i; k < len(s); k++ {
			if s[k] == '{' {
				depth++
			} else if s[k] == '}' {
				if depth--; depth == 0 {
					j = k
					break
				}
			}
		}
		if j < 0 {
			return "", serr("unbalanced { in %q", s)
		}
		inner := s[i+1 : j]
		if spec, ok := strings.CutPrefix(inner, "env:"); ok {
			name, def, _ := strings.Cut(spec, "|")
			if !envNameRe.MatchString(name) {
				return "", serr("invalid environment variable name %q in %q", name, s)
			}
			val := getenv(name)
			if val == "" {
				var err error
				if val, err = expand(def, vars, getenv); err != nil {
					return "", err
				}
			}
			b.WriteString(val)
		} else {
			val, ok := vars(inner)
			if !ok {
				return "", serr("unknown template variable {%s} in %q", inner, s)
			}
			b.WriteString(val)
		}
		i = j
	}
	return b.String(), nil
}

func (e Env) getenv(k string) string {
	if e.Getenv == nil {
		return ""
	}
	return e.Getenv(k)
}

// Resolve binds target t of descriptor d to item it. project is the id of a
// registered project and is required when the base uses {repo}. Variables
// come from e.Getenv only. The base must exist; it is resolved through
// symlinks (a stowed ~/.claude works) and checked by CheckBase; everything
// below it is confined by Rel and never followed through symlinks.
func Resolve(e Env, d Descriptor, t Target, it Item, project string) (Resolved, error) {
	id := it.Ref.ID
	if !keyRe.MatchString(id) || len(id) > 128 {
		return Resolved{}, serr("unsafe item id %q", id)
	}
	tmpl, ok := d.Bases[t.Base]
	if !ok {
		return Resolved{}, serr("%s: unknown base %q", d.Tool, t.Base)
	}
	var repo string
	if strings.Contains(tmpl, "{repo}") {
		for _, p := range e.Projects {
			if p.ID == project && project != "" {
				repo = p.Root
			}
		}
		if repo == "" {
			return Resolved{}, fmt.Errorf("%w %s for {repo} (%s %s)", ErrProjectUnknown, ui.SafeLine(strconv.Quote(project)), d.Tool, t.Kind)
		}
	}
	baseVars := e.baseVars(repo)
	idVars := func(n string) (string, bool) {
		if n == "id" {
			return id, true
		}
		return baseVars(n)
	}
	expanded, err := expand(tmpl, baseVars, e.getenv)
	if err != nil {
		return Resolved{}, err
	}
	if !filepath.IsAbs(expanded) {
		return Resolved{}, serr("%s base %q does not expand to an absolute path", d.Tool, t.Base)
	}
	expanded = filepath.Clean(expanded)
	rel, err := expand(t.Path, idVars, e.getenv)
	if err != nil {
		return Resolved{}, err
	}
	if err := fsx.CleanRel(rel); err != nil {
		return Resolved{}, serr("%s path: %v", d.Tool, err)
	}
	key, err := expand(t.Key, idVars, e.getenv)
	if err != nil {
		return Resolved{}, err
	}
	if err := CheckBase(e, expanded); err != nil {
		return Resolved{}, err
	}
	base, err := e.resolveBase(expanded)
	if err != nil {
		return Resolved{Tool: d.Tool, Binary: d.Binary, Target: t, Rel: rel, Key: key}, err
	}
	if err := CheckBase(e, base); err != nil {
		return Resolved{}, err
	}
	// A link below the base into a follow root: the real file there is the
	// target, confined below that root (spec 14). Never below a project
	// base: the links in a project are the repository's, and following them
	// would let a cloned repo (or a project item) write the user's own files.
	if !strings.Contains(tmpl, "{repo}") {
		if fr, frel, ok := e.follow(base, rel); ok {
			base, rel = fr, frel
		}
	}
	abs := filepath.Join(base, rel)
	if err := checkSecrets(e, abs); err != nil {
		return Resolved{}, err
	}
	return Resolved{Tool: d.Tool, Binary: d.Binary, Target: t, Base: base, Rel: rel, Abs: abs, Key: key}, nil
}

// baseVars are the variables of a base template; repo is the project root
// for {repo}.
func (e Env) baseVars(repo string) func(string) (string, bool) {
	return func(n string) (string, bool) {
		switch n {
		case "home":
			return e.XDG.Home, e.XDG.Home != ""
		case "repo":
			return repo, repo != ""
		case "cairn_config":
			return e.XDG.Config, e.XDG.Config != ""
		}
		return "", false
	}
}

// HistoryBases is every existing, writable, symlink-resolved base of ds
// that passes CheckBase: the directories undo of a config.* event may
// write below (confined). A {repo} base counts once per registered
// project; every usable follow root is one too (apply writes the real
// files below it). Never included: the home base (the tool's own ~/.claude.json,
// written only by the tool) and any base equal to or containing the home
// or one of cairn's XDG directories (config, state, data, cache), so undo
// can never reach history.jsonl, managed.json or the locks. The result is
// sorted and unique.
func HistoryBases(e Env, ds []Descriptor) []string {
	var protected []string
	for _, d := range []string{e.XDG.Home, e.XDG.Config, e.XDG.State, e.XDG.Data, e.XDG.Cache} {
		if d != "" {
			protected = append(protected, forms(d)...)
		}
	}
	containsProtected := func(base string) bool {
		for _, p := range protected {
			if within(p, base) {
				return true
			}
		}
		return false
	}
	seen := map[string]bool{}
	var out []string
	add := func(tmpl, repo string) {
		expanded, err := expand(tmpl, e.baseVars(repo), e.getenv)
		if err != nil || !filepath.IsAbs(expanded) {
			return
		}
		expanded = filepath.Clean(expanded)
		if CheckBase(e, expanded) != nil {
			return
		}
		base, err := e.resolveBase(expanded)
		if err != nil || CheckBase(e, base) != nil || containsProtected(base) || seen[base] {
			return
		}
		if unix.Access(base, unix.W_OK) != nil {
			return
		}
		seen[base] = true
		out = append(out, base)
	}
	for _, d := range ds {
		for name, tmpl := range d.Bases {
			if name == "home" {
				continue
			}
			if !strings.Contains(tmpl, "{repo}") {
				add(tmpl, "")
				continue
			}
			for _, p := range e.Projects {
				if p.Root != "" {
					add(tmpl, p.Root)
				}
			}
		}
	}
	for _, fr := range e.followRoots() {
		if !seen[fr] && !containsProtected(fr) && unix.Access(fr, unix.W_OK) == nil {
			seen[fr] = true
			out = append(out, fr)
		}
	}
	sort.Strings(out)
	return out
}

// resolveBase is EvalSymlinks of an existing directory, memoised per Env.
func (e Env) resolveBase(expanded string) (string, error) {
	if m := e.memo; m != nil {
		m.mu.Lock()
		got, ok := m.m[expanded]
		m.mu.Unlock()
		if ok {
			return got, nil
		}
	}
	res, err := filepath.EvalSymlinks(expanded)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
			return "", fmt.Errorf("%w: %s", ErrBaseMissing, ui.SafeLine(expanded))
		}
		return "", serr("base %s: %v", expanded, err)
	}
	st, err := os.Stat(res)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("%w: %s is not a directory", ErrBaseMissing, ui.SafeLine(expanded))
	}
	if m := e.memo; m != nil {
		m.mu.Lock()
		m.m[expanded] = res
		m.mu.Unlock()
	}
	return res, nil
}

func within(p, root string) bool {
	r, err := filepath.Rel(root, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// forms is p plus, when it exists, its symlink-resolved form.
func forms(p string) []string {
	out := []string{filepath.Clean(p)}
	if r, err := filepath.EvalSymlinks(p); err == nil && r != out[0] {
		out = append(out, r)
	}
	return out
}

func anyWithin(p string, roots []string) bool {
	for _, r := range roots {
		if r == "" {
			continue
		}
		for _, f := range forms(r) {
			if within(p, f) {
				return true
			}
		}
	}
	return false
}

// secretDirs are directories of the home a base must never be inside.
var secretDirs = []string{".ssh", ".gnupg", ".aws", ".kube"}

func checkSecrets(e Env, p string) error {
	if e.XDG.Home == "" {
		return nil
	}
	for _, h := range forms(e.XDG.Home) {
		for _, sec := range secretDirs {
			for _, f := range forms(filepath.Join(h, sec)) {
				if within(p, f) {
					return fmt.Errorf("%w: %s is inside ~/%s", ErrBaseOutside, ui.SafeLine(p), sec)
				}
			}
		}
	}
	return nil
}

// CheckBase refuses a base that is not an absolute path inside $HOME, a
// registered project root, one of cairn's XDG directories or a follow root,
// and one inside ~/.ssh, ~/.gnupg, ~/.aws or ~/.kube.
func CheckBase(e Env, base string) error {
	if !filepath.IsAbs(base) {
		return fmt.Errorf("%w: %s is not absolute", ErrBaseOutside, ui.SafeLine(base))
	}
	base = filepath.Clean(base)
	if err := checkSecrets(e, base); err != nil {
		return err
	}
	roots := []string{e.XDG.Home, e.XDG.Config, e.XDG.State, e.XDG.Data, e.XDG.Cache}
	for _, p := range e.Projects {
		roots = append(roots, p.Root)
	}
	roots = append(roots, e.FollowRoots...)
	if !anyWithin(base, roots) {
		return fmt.Errorf("%w: %s", ErrBaseOutside, ui.SafeLine(base))
	}
	return nil
}

// FileState is what Inspect found at a Resolved path. Problem is one of
// "symlinked", "too-large", "read-only", "not-a-file" or "base missing"; Data
// is only set for a regular file that was read.
type FileState struct {
	Exists  bool
	Data    []byte
	Mode    fs.FileMode
	Problem string
}

// Inspect reads the file r names, confined below its base. Problems are
// reported in FileState; an error is an unexpected I/O failure.
func Inspect(e Env, r Resolved) (FileState, error) {
	if r.Base == "" {
		return FileState{Problem: "base missing"}, nil
	}
	if st, err := os.Stat(r.Base); err != nil || !st.IsDir() {
		return FileState{Problem: "base missing"}, nil
	}
	data, info, err := fsx.Root{}.ReadFileBeneath(r.Base, r.Rel, maxConfigFile)
	switch {
	case err == nil:
		st := FileState{Exists: true, Data: data, Mode: info.Mode()}
		if !writable(r) {
			st.Problem = "read-only"
		}
		return st, nil
	case errors.Is(err, fsx.ErrSymlink):
		return FileState{Problem: "symlinked"}, nil
	case errors.Is(err, fsx.ErrTooLarge):
		return FileState{Exists: true, Problem: "too-large"}, nil
	case errors.Is(err, fsx.ErrUnsafePath), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.EISDIR):
		return FileState{Exists: true, Problem: "not-a-file"}, nil
	case errors.Is(err, fs.ErrNotExist):
		st := FileState{}
		if !dirWritable(r) {
			st.Problem = "read-only"
		}
		return st, nil
	}
	return FileState{}, serr("read %s: %v", r.Abs, err)
}

// writable reports whether an existing file and its directory accept a write
// (an atomic replace needs both).
func writable(r Resolved) bool {
	return unix.Access(filepath.Join(r.Base, r.Rel), unix.W_OK) == nil && dirWritable(r)
}

// dirWritable checks the nearest existing directory above the file.
func dirWritable(r Resolved) bool {
	dir := filepath.Dir(filepath.Join(r.Base, r.Rel))
	for dir != r.Base && within(dir, r.Base) {
		if _, err := os.Lstat(dir); err == nil {
			break
		}
		dir = filepath.Dir(dir)
	}
	return unix.Access(dir, unix.W_OK) == nil
}
