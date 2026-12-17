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

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// The caps of GET /ui/changes (spec "Review"): files over every tree, diff
// bytes in all, diff bytes per file, and the time of each git command.
const (
	ChangesMaxFiles    = 200
	ChangesMaxDiff     = 512 << 10
	ChangesMaxFileDiff = 64 << 10
	ChangesGitTimeout  = 5 * time.Second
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
	return w.b.Bytes(), !w.over, err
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
	if len(dirs) > 0 {
		dirs = append(dirs, worktreesOf(ctx, dirs[0])...)
	}
	c := &changes{ctx: ctx, root: s.e.Root, out: ChangesJSON{Project: projectID, Trees: []ChangedTree{}}, budget: ChangesMaxDiff}
	tops := map[string]bool{}
	for _, d := range dirs {
		if c.files >= ChangesMaxFiles {
			c.out.Cut = true
			break
		}
		b, _, err := changesGit(ctx, d, 4096, "rev-parse", "--show-toplevel")
		if err != nil {
			if ctx.Err() != nil {
				return ChangesJSON{}, ctx.Err()
			}
			continue // not a git work tree: nothing to show
		}
		top := strings.TrimSpace(string(b))
		if top == "" || tops[top] {
			continue
		}
		tops[top] = true
		c.tree(d, top)
	}
	return c.out, ctx.Err()
}

// worktreesOf are the other worktrees of the repository at root.
func worktreesOf(ctx context.Context, root string) []string {
	b, _, err := changesGit(ctx, root, 1<<20, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil
	}
	var out []string
	for _, f := range strings.Split(string(b), "\x00") {
		if p, ok := strings.CutPrefix(f, "worktree "); ok && filepath.IsAbs(p) {
			out = append(out, p)
		}
	}
	return out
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
	st, full, err := changesGit(c.ctx, dir, changesMaxOut, append([]string{"status", "--porcelain=v2", "-z", "--branch", "--no-renames", "--untracked-files=all"}, spec...)...)
	if err != nil {
		return
	}
	if !full {
		c.out.Cut = true
	}
	t := ChangedTree{Dir: ui.SafeLine(dir), Files: []ChangedFile{}}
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
				return
			}
			base = strings.TrimSpace(string(b))
		}
		stats = c.diffs(dir, base, spec)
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
func (c *changes) diffs(dir, base string, spec []string) map[string]*numstat {
	opts := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--no-relative", "--ignore-submodules=none"}
	ns, _, err := changesGit(c.ctx, dir, changesMaxOut, append(append(append([]string{}, opts...), "--numstat", "-z", base), spec...)...)
	if err != nil {
		return nil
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
		return out
	}
	patch, full, err := changesGit(c.ctx, dir, c.budget+ChangesMaxFileDiff, append(append(append([]string{}, opts...), "-p", base), spec...)...)
	if err != nil {
		return out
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
	return out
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
