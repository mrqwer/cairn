package confighub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// Projects (spec 6, 12, 14): project override layers, repo proposals,
// tracked_by_git and follow_roots.

// RepoFileName is a repository's own cairn file; its [hub] table is the
// repo proposal layer.
const RepoFileName = task.RepoFile

// maxRepoFile bounds the read of a repo's .cairn.toml: every status and
// apply loads it for every registered project (measured: about 1.6 s on
// 1 MiB of tables; about 0.1 s for 1 900 items in 229 KiB).
const maxRepoFile = 256 << 10

// RepoTrustFile is the task (R8) trust store: per project the hash of the
// repo file the user approved. A non-executable repo item renders once its
// repo file is approved there.
func RepoTrustFile(e Env) string { return filepath.Join(e.XDG.State, "agents", "trust.json") }

func repoTrustStore(e Env) task.TrustStore {
	return task.TrustStore{Root: fsx.Root{}, Path: RepoTrustFile(e)}
}

// hubProjects is the registered projects whose layers are read, sorted by
// id: an id that is not a plain name (it names a file below the hub) or a
// root that is not an absolute path is left out with a warning.
func hubProjects(e Env, ps *[]Problem) []Project {
	var out []Project
	seen := map[string]bool{}
	for _, p := range e.Projects {
		switch {
		case !ValidID(p.ID):
			*ps = append(*ps, Problem{File: hubFileName, Warn: true,
				Msg: ui.SafeLine(fmt.Sprintf("project id %q is not usable as a file name; its project layers are not read", p.ID))})
			continue
		case !filepath.IsAbs(p.Root):
			*ps = append(*ps, Problem{File: hubFileName, Warn: true,
				Msg: ui.SafeLine(fmt.Sprintf("project %s: root %q is not absolute; its project layers are not read", p.ID, p.Root))})
			continue
		case seen[p.ID]:
			continue
		}
		seen[p.ID] = true
		out = append(out, Project{ID: p.ID, Root: filepath.Clean(p.Root)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// projectLayer is the user's own override of project p:
// <Config>/hub/projects/<id>.toml, its files below <Config>/hub/projects/<id>/.
func projectLayer(e Env, p Project) Layer {
	dir := filepath.Join(e.XDG.Config, hubDirName, "projects", p.ID)
	return Layer{Name: LayerProject, Project: p.ID, Dir: dir, File: dir + ".toml"}
}

// repoLayer is the repo proposal of project p: <root>/.cairn.toml [hub],
// its files below the project root.
func repoLayer(p Project) Layer {
	return Layer{Name: LayerRepo, Project: p.ID, Dir: p.Root, File: filepath.Join(p.Root, RepoFileName)}
}

// loadRepoLayer reads <root>/.cairn.toml confined below the project root
// (no symlink followed, at most 256 KiB) and loads its [hub] table. The file
// is hostile input: every problem is a warning, and a layer with one is
// marked broken (its recorded output is kept, never removed).
func loadRepoLayer(e Env, l *Layer) ([]Item, []Problem) {
	c := &layerCtx{e: e, l: *l, label: l.label()}
	warnAll := func() []Problem {
		if len(c.ps) > 0 {
			l.broken = true
		}
		for i := range c.ps {
			c.ps[i].Warn = true
		}
		return c.ps
	}
	data, _, err := fsx.Root{}.ReadFileBeneath(l.Dir, RepoFileName, maxRepoFile)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case errors.Is(err, fsx.ErrSymlink):
		c.problem(0, "%s is a symlink; a repo file is never followed, so it is not read", RepoFileName)
		return nil, warnAll()
	case errors.Is(err, fsx.ErrTooLarge):
		c.problem(0, "%s is larger than 256 KiB; not read", RepoFileName)
		return nil, warnAll()
	default:
		c.problem(0, "cannot read %s: %s", RepoFileName, safeMsg(err))
		return nil, warnAll()
	}
	l.data, l.RepoHash = data, task.SetupHash(data)
	var top map[string]any
	if err := toml.Unmarshal(data, &top); err != nil {
		c.decodeProblem(err)
		return nil, warnAll()
	}
	raw, ok := top["hub"]
	if !ok {
		return nil, nil
	}
	hub, ok := raw.(map[string]any)
	if !ok {
		c.problem(0, "[hub] must be a table")
		return nil, warnAll()
	}
	c.pos = positions{}
	for k, line := range scanPositions(data) {
		if rest, ok := strings.CutPrefix(k, "hub."); ok {
			c.pos[rest] = line
		}
	}
	c.l = *l
	items, _ := c.items(hub)
	return items, warnAll()
}

// layerOf is the layer item it was declared in.
func (h Hub) layerOf(it Item) (Layer, bool) {
	k := it.LayerKey()
	for _, l := range h.Layers {
		if l.Key() == k {
			return l, true
		}
	}
	return Layer{}, false
}

// projectRoot is the registered root of project id ("" when unknown).
func (e Env) projectRoot(id string) string {
	for _, p := range e.Projects {
		if p.ID == id && id != "" {
			return filepath.Clean(p.Root)
		}
	}
	return ""
}

// repoTrustHash is the approval of an executable repo item: its canonical
// trust value plus the hash of the whole repo file (spec 12), so one byte
// changed in .cairn.toml makes it proposed again. "" without a file hash.
func repoTrustHash(value []byte, fileHash string) string {
	if fileHash == "" {
		return ""
	}
	return TrustHash(append(append(slices.Clone(value), "\x00repo-file:"...), fileHash...))
}

// repoFileTrusted reports whether the task (R8) store approves the repo
// file of project at hash; an unreadable store approves nothing.
func repoFileTrusted(e Env, project, hash string) bool {
	if hash == "" {
		return false
	}
	ok, err := repoTrustStore(e).Trusted(project, hash)
	return err == nil && ok
}

// gitLookPath finds git for TrackedByGit (a seam for tests).
var gitLookPath = exec.LookPath

// gitTimeout bounds one git call.
const gitTimeout = 10 * time.Second

// ErrGitUnavailable wraps a TrackedByGit failure that leaves the answer
// unknown (git missing, timed out, refused).
var ErrGitUnavailable = errors.New("git cannot tell whether the file is tracked")

// TrackedByGit reports whether rel (below root) is tracked by the git
// repository root is in: git ls-files --error-unmatch, read only (no
// optional locks, no fsmonitor, no hooks, literal pathspecs), with a
// minimal environment that ignores the user's and the system's git
// configuration, bounded to 10 s. A root whose .git is a symlink is not
// asked (false and an error). root not in a repository, or rel not
// tracked: false. git missing or failing: false and an error wrapping
// ErrGitUnavailable, which callers report as a warning and go on.
func TrackedByGit(ctx context.Context, root, rel string) (bool, error) {
	if err := fsx.CleanRel(rel); err != nil {
		return false, fmt.Errorf("%w: %s", ErrGitUnavailable, safeMsg(err))
	}
	// A .git that is a symlink would answer from another repository (a
	// cloned repo chooses its links): not asked.
	if st, err := os.Lstat(filepath.Join(root, ".git")); err == nil && st.Mode()&fs.ModeSymlink != 0 {
		return false, fmt.Errorf("%w: %s/.git is a symlink; not followed", ErrGitUnavailable, ui.SafeLine(root))
	}
	bin, err := gitLookPath("git")
	if err != nil {
		return false, fmt.Errorf("%w: git not found", ErrGitUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--no-pager", "--literal-pathspecs",
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
		"-C", root, "ls-files", "--error-unmatch", "--", rel)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + root, "LC_ALL=C", "LANG=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat",
	}
	cmd.Dir = root
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	if err == nil {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, fmt.Errorf("%w: git ls-files timed out", ErrGitUnavailable)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		msg := stderr.String()
		if ee.ExitCode() == 1 || strings.Contains(msg, "not a git repository") {
			return false, nil
		}
		first, _, _ := strings.Cut(strings.TrimSpace(msg), "\n")
		if len(first) > 200 {
			first = first[:200]
		}
		return false, fmt.Errorf("%w: git ls-files: %s", ErrGitUnavailable, cleanLine(first))
	}
	return false, fmt.Errorf("%w: %s", ErrGitUnavailable, safeMsg(err))
}

// followRoots are the usable follow roots of e, symlink-resolved: existing
// directories outside the secrets directories that neither equal nor
// contain the home or one of cairn's XDG directories (a root that broad
// would let any link through, and undo never writes below it).
func (e Env) followRoots() []string {
	var protected []string
	for _, d := range []string{e.XDG.Home, e.XDG.Config, e.XDG.State, e.XDG.Data, e.XDG.Cache} {
		if d != "" {
			protected = append(protected, forms(d)...)
		}
	}
	var out []string
	for _, r := range e.FollowRoots {
		if !filepath.IsAbs(r) {
			continue
		}
		res, err := filepath.EvalSymlinks(filepath.Clean(r))
		if err != nil {
			continue
		}
		if st, err := os.Stat(res); err != nil || !st.IsDir() || checkSecrets(e, res) != nil {
			continue
		}
		if slices.ContainsFunc(protected, func(p string) bool { return within(p, res) }) {
			continue
		}
		if !slices.Contains(out, res) {
			out = append(out, res)
		}
	}
	return out
}

// linkedPath walks rel below base without following anything: it reports
// whether an existing component is a symlink, and the path that existing
// part resolves to (EvalSymlinks) joined with the components that do not
// exist yet.
func linkedPath(base, rel string) (real string, linked bool) {
	parts := strings.Split(rel, "/")
	p := base
	n := 0
	for _, c := range parts {
		next := filepath.Join(p, c)
		st, err := os.Lstat(next)
		if err != nil {
			break
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			linked = true
		}
		p, n = next, n+1
	}
	if !linked {
		return "", false
	}
	res, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", true
	}
	return filepath.Join(append([]string{res}, parts[n:]...)...), true
}

// follow rebinds a target whose path below base passes a symlink into a
// follow root (spec 14): the real file below that root is read and
// written (confined below the root, never through a further link); the
// link stays. ok is false when nothing below base is a link, or the link
// leads outside every follow root (the target is then symlinked).
func (e Env) follow(base, rel string) (root, realRel string, ok bool) {
	if len(e.FollowRoots) == 0 {
		return "", "", false
	}
	real, linked := linkedPath(base, rel)
	if !linked || real == "" {
		return "", "", false
	}
	for _, fr := range e.followRoots() {
		r, err := filepath.Rel(fr, real)
		if err != nil || r == "." || !within(real, fr) || fsx.CleanRel(r) != nil ||
			slices.Contains(strings.Split(r, "/"), ".git") || checkSecrets(e, real) != nil {
			continue
		}
		return fr, r, true
	}
	return "", "", false
}

// followFix is the fix of a symlinked target: the directory the link
// leads to, to add to confighub.follow_roots (the doctor when it cannot be
// resolved).
func followFix(r Resolved) string {
	if r.Base == "" {
		return fixDoctor
	}
	real, linked := linkedPath(r.Base, r.Rel)
	if !linked || real == "" {
		return fixDoctor
	}
	dir := real
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		dir = filepath.Dir(real)
	}
	return "add " + dir + " to confighub.follow_roots"
}
