package view

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// The caps of GET /ui/changes (spec "Review"): files over every tree, diff
// bytes in all, diff bytes per file, and the time of each git command.
const (
	ChangesMaxFiles    = 200
	ChangesMaxDiff     = 512 << 10
	ChangesMaxFileDiff = 64 << 10
	ChangesGitTimeout  = 5 * time.Second
	// ChangesDeadline bounds all of one Changes; ChangesMaxTrees the work
	// trees it reads. Either hit: Cut.
	ChangesDeadline = 15 * time.Second
	ChangesMaxTrees = 8
	// changesMaxOut bounds what one git command may print before the rest
	// is dropped (a status of a huge tree, a numstat).
	changesMaxOut = 4 << 20
)

// ChangesJSON is what a project's work trees changed against HEAD: per
// tree, the files of git status with their diffs. Cut: a cap was hit.
type ChangesJSON struct {
	Project string        `json:"project"`
	Trees   []ChangedTree `json:"trees"`
	Cut     bool          `json:"cut"`
}

// ChangedTree is one git work tree of a project: its directory, branch
// and changed files.
type ChangedTree struct {
	Dir    string        `json:"dir"`
	Branch string        `json:"branch"`
	Files  []ChangedFile `json:"files"`
	// Error says why the tree could not be read (whole or in part): a
	// git command that failed or timed out. Empty: read.
	Error string `json:"error,omitempty"`
}

// ChangedFile is one changed path (relative to its tree): Status is M, A,
// D, U (unmerged) or ? (untracked); Diff is its hunks from the first @@
// (none for a binary file), safe and redacted; Cut: the diff was cut.
type ChangedFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Add    int    `json:"add"`
	Del    int    `json:"del"`
	Binary bool   `json:"binary"`
	Diff   string `json:"diff"`
	Cut    bool   `json:"cut"`
}

// gitHard are the options of every git command of Changes: nothing the
// repository configures may run a program (fsmonitor, an external diff,
// a pager) or print a warning into the output.
var gitHard = []string{"-c", "core.fsmonitor=false", "-c", "core.pager=cat", "-c", "diff.external=", "-c", "core.safecrlf=false", "--no-pager"}

// errGitTimeout is a git command of Changes that ran out of time.
var errGitTimeout = errors.New("git timed out")

// changesGit runs git in dir with the hardened options and the read-only
// environment of ReadGitRunner, for at most ChangesGitTimeout, keeping at
// most max bytes of its output (full reports whether it all fit).
func changesGit(ctx context.Context, dir string, max int, args ...string) (out []byte, full bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, ChangesGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append(append([]string{"-C", dir}, gitHard...), args...)...)
	cmd.Env = ReadGitRunner().OS.Env
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = time.Second
	w := &capped{max: max}
	cmd.Stdout = w
	err = cmd.Run()
	if err != nil && ctx.Err() != nil {
		err = errGitTimeout
	}
	return w.b.Bytes(), !w.over, err
}

// gitErr is err as a tree's Error: one safe line.
func gitErr(what string, err error) string {
	return ui.SafeLine(what + ": " + err.Error())
}

// filtersOff are the -c options that switch off every filter driver the
// repository at dir configures (a clean or process filter is a program
// git status and git diff would run). Reading the config runs nothing. A
// driver name -c cannot carry is refused.
func filtersOff(ctx context.Context, dir string) ([]string, error) {
	b, _, err := changesGit(ctx, dir, 1<<20, "config", "-z", "--name-only", "--get-regexp", `^filter\.`)
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return nil, nil // no filter configured
	}
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, k := range strings.Split(string(b), "\x00") {
		k = strings.TrimSpace(k)
		i := strings.LastIndexByte(k, '.')
		if !strings.HasPrefix(k, "filter.") || i <= len("filter.") {
			continue
		}
		d := k[len("filter."):i]
		if seen[d] {
			continue
		}
		seen[d] = true
		if strings.ContainsAny(d, "=\n\x00") {
			return nil, fmt.Errorf("a filter driver name git -c cannot switch off")
		}
		for _, v := range []string{"clean=", "smudge=", "process=", "required=false"} {
			out = append(out, "-c", "filter."+d+"."+v)
		}
	}
	return out, nil
}

// capped keeps the first max bytes written and drops the rest.
type capped struct {
	b    bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.b.Len(); room < len(p) {
		c.over = true
		if room > 0 {
			c.b.Write(p[:room])
		}
		return len(p), nil
	}
	return c.b.Write(p)
}

// Changes is GET /ui/changes: the project's root, its extra directories
// that are git work trees, and the worktrees of the root (spec Settled 7).
func (s realSource) Changes(ctx context.Context, projectID string) (ChangesJSON, error) {
	if err := CheckID(projectID); err != nil {
		return ChangesJSON{}, err
	}
	ws, err := LoadWorkspace(s.e)
	if err != nil {
		return ChangesJSON{}, err
	}
	var dirs []string
	found := false
	for _, p := range ws.Projects {
		if p.ID == projectID {
			found = true
			for _, d := range p.Paths() {
				if d != "" && filepath.IsAbs(d) {
					dirs = append(dirs, filepath.Clean(d))
				}
			}
		}
	}
	if !found {
		return ChangesJSON{}, fmt.Errorf("no project %s", Safe(projectID))
	}
	return ChangesIn(ctx, s.e.Root, projectID, dirs)
}

// ChangesIn is Changes over the directories of a project given by the
// caller (cairn-desk's projects are folders, not workspace entries): dirs
// are absolute and clean, the first one the project's root.
func ChangesIn(ctx context.Context, root fsx.Root, projectID string, dirs []string) (ChangesJSON, error) {
	all, cancel := context.WithTimeout(ctx, ChangesDeadline)
	defer cancel()
	c := &changes{ctx: all, root: root, out: ChangesJSON{Project: projectID, Trees: []ChangedTree{}}, budget: ChangesMaxDiff}
	note := ""
	if len(dirs) > 0 {
		wts, cut, n := worktreesOf(all, dirs[0])
		dirs = append(dirs, wts...)
		c.out.Cut = c.out.Cut || cut
		note = n
	}
	tops := map[string]bool{}
	for _, d := range dirs {
		if c.files >= ChangesMaxFiles || len(c.out.Trees) >= ChangesMaxTrees || all.Err() != nil {
			c.out.Cut = true
			break
		}
		b, _, err := changesGit(all, d, 4096, "rev-parse", "--show-toplevel")
		if errors.Is(err, errGitTimeout) {
			c.out.Trees = append(c.out.Trees, ChangedTree{Dir: ui.SafeLine(d), Files: []ChangedFile{}, Error: gitErr("git rev-parse", err)})
			continue
		}
		if err != nil {
			continue // not a git work tree: nothing to show
		}
		top := strings.TrimSpace(string(b))
		if top == "" || tops[top] {
			continue
		}
		tops[top] = true
		c.tree(d, top)
		if note != "" && d == dirs[0] {
			// The root's tree: say its worktrees are missing.
			if t := &c.out.Trees[len(c.out.Trees)-1]; t.Error == "" {
				t.Error = note
			}
			c.out.Cut, note = true, ""
		}
	}
	if note != "" {
		c.out.Cut = true
	}
	if err := ctx.Err(); err != nil {
		return ChangesJSON{}, err
	}
	return c.out, nil
}

// gitCommonDir is the resolved common git directory of the work tree at
// dir ("" when git cannot say).
func gitCommonDir(ctx context.Context, dir string) string {
	b, _, err := changesGit(ctx, dir, 4096, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return ""
	}
	p, err := filepath.EvalSymlinks(strings.TrimSpace(string(b)))
	if err != nil {
		return ""
	}
	return p
}

// worktreesOf are the worktrees of the repository at root, only those of
// the same repository (the same common git directory): an entry written
// to point elsewhere on disk is left out. At most ChangesMaxTrees are
// kept (4× that looked at); cut: there were more. note says why the
// worktrees could not be listed at all (git older than 2.36 has no
// `worktree list -z`); "" when listed or root is no git work tree.
func worktreesOf(ctx context.Context, root string) (out []string, cut bool, note string) {
	if _, _, err := changesGit(ctx, root, 4096, "rev-parse", "--git-dir"); err != nil {
		return nil, false, "" // not a git work tree
	}
	const old = "worktrees not listed: needs git 2.36 or later"
	common := gitCommonDir(ctx, root)
	if common == "" {
		return nil, false, old
	}
	b, _, err := changesGit(ctx, root, 1<<20, "worktree", "list", "--porcelain", "-z")
	if errors.Is(err, errGitTimeout) {
		return nil, true, ""
	}
	if err != nil {
		return nil, false, old
	}
	n := 0
	for _, f := range strings.Split(string(b), "\x00") {
		p, ok := strings.CutPrefix(f, "worktree ")
		if !ok || !filepath.IsAbs(p) {
			continue
		}
		// Full, or too many entries looked at (each costs a git call).
		if n++; len(out) >= ChangesMaxTrees || n > 4*ChangesMaxTrees {
			return out, true, ""
		}
		if gitCommonDir(ctx, p) == common {
			out = append(out, p)
		}
	}
	return out, false, ""
}

type changes struct {
	ctx    context.Context
	root   fsx.Root
	out    ChangesJSON
	files  int
	budget int
}

// numstat is one line of git diff --numstat.
type numstat struct {
	add, del int
	binary   bool
	diff     string
	has      bool
}

// tree reads the work tree whose top is top, as seen from dir (a
// directory inside the top limits it to that directory).
func (c *changes) tree(dir, top string) {
	var spec []string
	if filepath.Clean(dir) != filepath.Clean(top) {
		spec = []string{"--", "."}
	}
	t := ChangedTree{Dir: ui.SafeLine(dir), Files: []ChangedFile{}}
	off, err := filtersOff(c.ctx, dir)
	if err != nil {
		t.Error = gitErr("git config", err)
		c.out.Trees = append(c.out.Trees, t)
		return
	}
	st, full, err := changesGit(c.ctx, dir, changesMaxOut, append(append(append([]string{}, off...), "status", "--porcelain=v2", "-z", "--branch", "--no-renames", "--untracked-files=all"), spec...)...)
	if err != nil {
		t.Error = gitErr("git status", err)
		c.out.Trees = append(c.out.Trees, t)
		return
	}
	if !full {
		c.out.Cut = true
	}
	type entry struct{ path, status string }
	var es []entry
	base := "HEAD"
	recs := strings.Split(string(st), "\x00")
	if !full && len(recs) > 0 {
		recs = recs[:len(recs)-1] // the last record may be cut
	}
	for _, r := range recs {
		switch {
		case strings.HasPrefix(r, "# branch.head "):
			t.Branch = ui.SafeLine(strings.TrimPrefix(r, "# branch.head "))
		case r == "# branch.oid (initial)":
			base = ""
		case strings.HasPrefix(r, "1 "):
			if f := strings.SplitN(r, " ", 9); len(f) == 9 {
				es = append(es, entry{f[8], statusOf(f[1])})
			}
		case strings.HasPrefix(r, "u "):
			if f := strings.SplitN(r, " ", 11); len(f) == 11 {
				es = append(es, entry{f[10], "U"})
			}
		case strings.HasPrefix(r, "? "):
			es = append(es, entry{r[2:], "?"})
		}
	}
	tracked := false
	for _, e := range es {
		tracked = tracked || e.status != "?"
	}
	stats := map[string]*numstat{}
	if tracked {
		if base == "" {
			b, _, err := changesGit(c.ctx, dir, 4096, "hash-object", "-t", "tree", "/dev/null")
			if err != nil {
				t.Error = gitErr("git hash-object", err)
			}
			base = strings.TrimSpace(string(b))
		}
		if t.Error == "" {
			stats, err = c.diffs(dir, base, off, spec)
			if err != nil {
				t.Error = gitErr("git diff", err)
			}
		}
	}
	for _, e := range es {
		if c.files >= ChangesMaxFiles {
			c.out.Cut = true
			break
		}
		c.files++
		f := ChangedFile{Path: index.Redact(ui.SafeLine(e.path)), Status: e.status}
		if e.status == "?" {
			c.untracked(&f, top, e.path)
		} else if n := stats[e.path]; n != nil {
			f.Add, f.Del, f.Binary = n.add, n.del, n.binary
			c.setDiff(&f, n.diff, !n.has && !n.binary)
		}
		t.Files = append(t.Files, f)
	}
	c.out.Trees = append(c.out.Trees, t)
}

// statusOf is the one letter of a porcelain v2 XY against HEAD.
func statusOf(xy string) string {
	switch {
	case strings.HasPrefix(xy, "A"):
		return "A"
	case strings.Contains(xy, "D"):
		return "D"
	}
	return "M"
}

// diffs are the numstat and the hunks of every tracked change against
// base, by path. The patch is read once, bounded by what is left of the
// diff budget; its sections come in numstat's order.
func (c *changes) diffs(dir, base string, off, spec []string) (map[string]*numstat, error) {
	opts := append(append([]string{}, off...), "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--no-relative", "--ignore-submodules=none")
	ns, _, err := changesGit(c.ctx, dir, changesMaxOut, append(append(append([]string{}, opts...), "--numstat", "-z", base), spec...)...)
	if err != nil {
		return map[string]*numstat{}, err
	}
	out := map[string]*numstat{}
	var order []string
	for _, r := range strings.Split(string(ns), "\x00") {
		f := strings.SplitN(r, "\t", 3)
		if len(f) != 3 {
			continue
		}
		n := &numstat{binary: f[0] == "-"}
		n.add, _ = strconv.Atoi(f[0])
		n.del, _ = strconv.Atoi(f[1])
		out[f[2]] = n
		order = append(order, f[2])
	}
	if c.budget <= 0 || len(order) == 0 {
		return out, nil
	}
	patch, full, err := changesGit(c.ctx, dir, c.budget+ChangesMaxFileDiff, append(append(append([]string{}, opts...), "-p", base), spec...)...)
	if err != nil {
		return out, err
	}
	secs := strings.Split("\n"+string(patch), "\ndiff --git ")[1:]
	for i, sec := range secs {
		if i >= len(order) {
			break
		}
		n := out[order[i]]
		if at := strings.Index(sec, "\n@@ "); at >= 0 && !n.binary {
			n.diff = sec[at+1:]
			if !strings.HasSuffix(n.diff, "\n") {
				n.diff += "\n"
			}
		}
		// The last section of a cut patch is itself cut.
		n.has = full || i < len(secs)-1
	}
	return out, nil
}

// setDiff sets f's diff within the caps (safe, redacted); cut: it was
// already cut before.
func (c *changes) setDiff(f *ChangedFile, d string, cut bool) {
	f.Cut = cut
	if cut {
		c.out.Cut = true
	}
	if d == "" {
		return
	}
	if c.budget <= 0 {
		f.Cut, c.out.Cut = true, true
		return
	}
	lim := min(ChangesMaxFileDiff, c.budget)
	if len(d) > lim {
		d = d[:lim]
		if i := strings.LastIndexByte(d, '\n'); i >= 0 {
			d = d[:i+1]
		}
		f.Cut = true
	}
	if f.Cut {
		c.out.Cut = true
	}
	c.budget -= len(d)
	f.Diff = index.Redact(ui.SafeText(d))
}

// untracked reads an untracked file as a new-file diff: never through a
// symlink, only a regular file, at most ChangesMaxFileDiff bytes.
func (c *changes) untracked(f *ChangedFile, top, rel string) {
	if fsx.CleanRel(rel) != nil {
		return
	}
	b, _, err := c.root.ReadFileBeneath(top, rel, ChangesMaxFileDiff)
	if errors.Is(err, fsx.ErrTooLarge) {
		f.Cut, c.out.Cut = true, true
		return
	}
	if err != nil {
		return // a symlink, a fifo, gone: listed, not read
	}
	if bytes.IndexByte(b, 0) >= 0 {
		f.Binary = true
		return
	}
	s := string(b)
	if s == "" {
		return
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var d strings.Builder
	fmt.Fprintf(&d, "@@ -0,0 +1,%d @@\n", len(lines))
	for _, l := range lines {
		d.WriteString("+" + l)
	}
	if !strings.HasSuffix(s, "\n") {
		d.WriteString("\n\\ No newline at end of file\n")
	}
	f.Add = len(lines)
	c.setDiff(f, d.String(), false)
}
