package view

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// Implicit projects (spec v3 §3.1): a conversation of no declared project
// belongs to the repository it ran in, the git root holding its working
// directory (else that directory). They are listed after the declared
// projects, marked ImplicitGlyph; cairn project add promotes one.

// ImplicitGlyph marks an implicit project's row.
const ImplicitGlyph = "~"

// ImportProgress is how far a background import is (index.Import).
type ImportProgress = index.ImportProgress

// ImplicitRoot is the implicit project of a conversation run in cwd: the
// nearest directory holding .git (a repository or a worktree), else cwd;
// "" without a usable cwd. A repository at home itself (dotfiles) is not
// taken for a directory below home: those stay their own.
func ImplicitRoot(r fsx.Root, home, cwd string) string {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return ""
	}
	cwd, home = filepath.Clean(cwd), filepath.Clean(home)
	for d := cwd; ; d = filepath.Dir(d) {
		if d == home && d != cwd {
			break
		}
		if _, err := r.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	return cwd
}

// ImplicitRoots are the implicit roots of the conversations of cs that
// have a working directory, by conversation id; each directory is looked
// up once.
func ImplicitRoots(r fsx.Root, home string, cs []conv.Conversation) map[string]string {
	out := map[string]string{}
	seen := map[string]string{}
	for _, c := range cs {
		if c.Cwd == "" {
			continue
		}
		root, ok := seen[c.Cwd]
		if !ok {
			root = ImplicitRoot(r, home, c.Cwd)
			seen[c.Cwd] = root
		}
		if root != "" {
			out[c.ID] = root
		}
	}
	return out
}

// implicitNames names each root by the shortest tail of its path no other
// root shares and no name in taken is ("api", else "work/api", …); home
// itself is "~".
func implicitNames(roots []string, home string, taken map[string]bool) map[string]string {
	tail := func(root string, n int) string {
		parts := strings.Split(strings.Trim(root, "/"), "/")
		return strings.Join(parts[max(len(parts)-n, 0):], "/")
	}
	out := map[string]string{}
	for _, root := range roots {
		if root == filepath.Clean(home) {
			out[root] = "~"
			continue
		}
		depth := strings.Count(strings.Trim(root, "/"), "/") + 1
		name := root
		for n := 1; n <= depth; n++ {
			cand := tail(root, n)
			clash := taken[cand]
			for _, other := range roots {
				if other != root && tail(other, n) == cand {
					clash = true
					break
				}
			}
			if !clash {
				name = cand
				break
			}
		}
		out[root] = name
	}
	return out
}

// implicitProjects groups the conversations of convs (by project id: those
// of no shown project) into implicit projects by their root (roots, by
// conversation id), newest first; those without a root are unassigned.
// taken are the declared projects' ids, which no implicit name repeats.
func implicitProjects(convs map[string][]HomeConv, roots map[string]string, home string, taken map[string]bool) (ps []HomeProject, unassigned []HomeConv) {
	by := map[string][]HomeConv{}
	for _, cs := range convs {
		for _, c := range cs {
			if root := roots[c.ID]; root != "" {
				by[root] = append(by[root], c)
			} else {
				unassigned = append(unassigned, c)
			}
		}
	}
	keys := make([]string, 0, len(by))
	for root := range by {
		keys = append(keys, root)
	}
	names := implicitNames(keys, home, taken)
	for _, root := range keys {
		ps = append(ps, HomeProject{ID: ui.SafeLine(names[root]), Root: ui.SafeLine(root), rawRoot: root, Implicit: true, Convs: sortConvs(by[root])})
	}
	slices.SortFunc(ps, func(a, b HomeProject) int {
		if c := newest(b).Compare(newest(a)); c != 0 {
			return c
		}
		return strings.Compare(a.Root, b.Root)
	})
	return ps, sortConvs(unassigned)
}

// newest is the last activity of p's conversations.
func newest(p HomeProject) (t time.Time) {
	for _, c := range p.Convs {
		if c.At.After(t) {
			t = c.At
		}
	}
	return t
}

// ImportingLine is the strip's part while an import runs: "importing
// 64/214 conversations… (claude 180 · codex 34)" (recorded so far / all).
func ImportingLine(p ImportProgress) string {
	tools := make([]string, 0, len(p.ByTool))
	for t := range p.ByTool {
		tools = append(tools, t)
	}
	slices.Sort(tools)
	var by []string
	for _, t := range tools {
		by = append(by, ui.SafeLine(t)+" "+itoa(p.ByTool[t]))
	}
	noun := "conversations…"
	if p.Total == 1 {
		noun = "conversation…"
	}
	s := "importing " + itoa(p.Done) + "/" + itoa(p.Total) + " " + noun
	if len(by) > 1 {
		s += " (" + strings.Join(by, " · ") + ")"
	}
	return s
}

// OtherRepos names the home group of the implicit projects when declared
// ones exist.
const OtherRepos = "other repos"

// OtherReposRow is that group's row for n implicit projects.
func OtherReposRow(n int) string { return ImplicitGlyph + " " + OtherRepos + " (" + itoa(n) + ")" }

// OtherReposHelp is the preview of that row.
func OtherReposHelp(n int) string {
	return ui.Plural(n, "repository", "repositories") + " with conversations and no project file · l / h open and close the list"
}

// ImplicitHelp is the line an implicit project's preview ends with.
const ImplicitHelp = "no project file: conversations are grouped by the repository they ran in"

// ActionPromote is cairn project add on an implicit project.
const ActionPromote = "project.promote"

// PromoteAction makes the implicit project at root a declared one named
// after its directory (one tmux window, template shell).
func PromoteAction(root string) Action {
	return Action{ID: ActionPromote, Label: "Promote to a project", Argv: []string{"project", "add", workspace.Slug(filepath.Base(root)), "--root=" + root, "--template=shell"},
		Mode: ModeRun, Web: ModeConfirm}
}

// ImplicitRepos are the implicit projects of the recorded conversations
// (archived ones left out) that no project of ws holds, newest first: what
// cairn project ls offers to promote when nothing is declared.
func ImplicitRepos(e Env, ws *Workspace) ([]HomeProject, error) {
	cs, err := AgentStore(e.Dirs, e.Root).List(conv.Filter{})
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, p := range ws.Projects {
		taken[p.ID] = true
	}
	free := cs[:0]
	for _, c := range cs {
		if shownProjectOf(ws.Projects, c) == "" {
			free = append(free, c)
		}
	}
	hcs := map[string][]HomeConv{}
	for _, c := range free {
		hcs[""] = append(hcs[""], HomeConv{ID: c.ID, At: c.LastActivityAt})
	}
	ps, _ := implicitProjects(hcs, ImplicitRoots(e.Root, e.Dirs.Home, free), e.Dirs.Home, taken)
	return ps, nil
}

// shownProjectOf is the project home lists conversation c under: its own
// when that one is shown (active), else the active project whose root or
// one of its dirs holds c's cwd (the deepest wins, a root over another
// project's dir), so a promoted repository takes its conversations at
// once; "" for none.
func shownProjectOf(ps []workspace.Project, c conv.Conversation) string {
	best, bestScore := "", -1
	for _, p := range ps {
		if p.Status != workspace.StatusActive {
			continue
		}
		if p.ID == c.Project {
			return p.ID
		}
		if c.Cwd == "" {
			continue
		}
		for i, d := range p.Paths() {
			rel, err := filepath.Rel(d, c.Cwd)
			if d == "" || err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
				continue
			}
			score := 2 * len(filepath.Clean(d))
			if i == 0 {
				score++
			}
			if score > bestScore {
				best, bestScore = p.ID, score
			}
		}
	}
	return best
}
