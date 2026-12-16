package confighub_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

// projRig is a trust rig with project p1 registered (root below the fake
// home) and an empty user hub; it returns the project root.
func projRig(t *testing.T) (*rig, string) {
	t.Helper()
	r := trustRig(t)
	repo := filepath.Join(r.fh.Home, "src", "p1")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	r.e.Projects = []confighub.Project{{ID: "p1", Root: repo}}
	r.e = r.e.WithMemo()
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	return r, repo
}

// load loads the hub on disk; error-level problems fail the test.
func (r *rig) load() confighub.Hub {
	r.t.Helper()
	h, ps := confighub.Load(r.loadedEnv())
	for _, p := range ps {
		if !p.Warn {
			r.t.Fatalf("hub problems:\n%s", problems(ps))
		}
	}
	return h
}

// stepIn is the one step of ref for tool in scope.
func stepIn(t *testing.T, p confighub.Plan, ref, tool, scope string) confighub.Step {
	t.Helper()
	var out []confighub.Step
	for _, s := range p.Steps {
		if s.Item.Ref.String() == ref && s.Rendering.Tool == tool && s.Item.Scope == scope {
			out = append(out, s)
		}
	}
	if len(out) != 1 {
		t.Fatalf("%s@%s %s: %d steps\n%s", ref, tool, scope, len(out), dumpSteps(p))
	}
	return out[0]
}

func itemIn(h confighub.Hub, ref, scope string) (confighub.Item, bool) {
	for _, it := range h.Items {
		if it.Ref.String() == ref && it.Scope == scope {
			return it, true
		}
	}
	return confighub.Item{}, false
}

func TestProjectOverrideReplacesItem(t *testing.T) {
	r, repo := projRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n[mcp.gh]\ntools = [\"codex\"]\ncommand = \"gh-mcp\"\nargs = [\"stdio\"]\n\n[context.base]\ntools = [\"claude\"]\n")
	put(t, userHub(r.e), "context/base.md", "User base\n")
	put(t, userHub(r.e), "projects/p1.toml", "version = 1\n\n[mcp.gh]\ntools = [\"codex\"]\nurl = \"https://mcp.example.com/mcp\"\n\n[context.base]\ntools = [\"claude\"]\n\n[context.mine]\ntools = [\"claude\"]\n")
	put(t, userHub(r.e), "projects/p1/context/base.md", "Project base\n")
	put(t, userHub(r.e), "projects/p1/context/mine.md", "Mine\n")
	put(t, repo, ".cairn.toml", "[task]\nsetup = [\"true\"]\n\n[hub]\nversion = 1\n\n[hub.context.mine]\ntools = [\"claude\"]\nfile = \"docs/mine.md\"\n")
	put(t, repo, "docs/mine.md", "Repo mine\n")
	h := r.load()

	user, ok := itemIn(h, "mcp.gh", "user")
	if !ok || user.Command != "gh-mcp" || user.Layer != "user" {
		t.Fatalf("user item: %+v", user)
	}
	proj, ok := itemIn(h, "mcp.gh", "project:p1")
	if !ok || proj.Layer != "project" || proj.URL == "" || proj.Command != "" || len(proj.Args) != 0 {
		t.Fatalf("project item must replace the whole item, never merge: %+v", proj)
	}
	if proj.Source() != "projects/p1.toml:3" {
		t.Fatalf("source %q", proj.Source())
	}
	base, ok := itemIn(h, "context.base", "project:p1")
	if !ok || base.Layer != "project" || base.Body != "context/base.md" {
		t.Fatalf("project context: %+v", base)
	}
	// The repo layer comes last: it replaces the project item of the same
	// id, which is kept in Replaced.
	mine, ok := itemIn(h, "context.mine", "project:p1")
	if !ok || mine.Layer != "repo" || mine.Body != "docs/mine.md" {
		t.Fatalf("repo item: %+v", mine)
	}
	replaced := false
	for _, it := range h.Replaced {
		replaced = replaced || it.Ref.String() == "context.mine" && it.Layer == "project"
	}
	if !replaced {
		t.Fatalf("replaced: %+v", h.Replaced)
	}
	// The project's context sections render into the project's own file,
	// read below the project layer's directory.
	p := r.plan(h, confighub.Filter{Project: "p1"})
	s := stepIn(t, p, "context.base", "claude", "project:p1")
	if s.Rendering.Path != filepath.Join(repo, "CLAUDE.md") || !strings.Contains(string(s.Desired.Bytes), "Project base") {
		t.Fatalf("project rendering: %s %q", s.Rendering.Path, s.Desired.Bytes)
	}
	u := stepIn(t, p, "context.base", "claude", "user")
	if u.Rendering.Path != r.claudeMD() || !strings.Contains(string(u.Desired.Bytes), "User base") {
		t.Fatalf("user rendering: %s %q", u.Rendering.Path, u.Desired.Bytes)
	}
}

// Project ids that could leave the hub directory are never used as file
// names.
func TestProjectIDTraversalIgnored(t *testing.T) {
	r, repo := projRig(t)
	put(t, r.e.XDG.Config, "evil.toml", "version = 1\n[context.x]\ntools = [\"claude\"]\n")
	r.e.Projects = append(r.e.Projects, confighub.Project{ID: "../../evil", Root: repo})
	h, ps := confighub.Load(r.loadedEnv())
	for _, it := range h.Items {
		if it.Ref.String() == "context.x" {
			t.Fatalf("item loaded through a traversing project id: %+v", it)
		}
	}
	if !strings.Contains(problems(ps), "project id") {
		t.Fatalf("problems:\n%s", problems(ps))
	}
}

func TestProjectContextBlockInRepo(t *testing.T) {
	r, repo := projRig(t)
	put(t, userHub(r.e), "projects/p1.toml", "version = 1\n[context.proj]\ntools = [\"claude\"]\n")
	put(t, userHub(r.e), "projects/p1/context/proj.md", "Project rules\n")
	res, err := r.apply(confighub.Filter{Project: "p1"}, &approver{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	got := readS(t, filepath.Join(repo, "CLAUDE.md"))
	if !strings.Contains(got, "<!-- cairn:begin hub -->") || !strings.Contains(got, "Project rules") {
		t.Fatalf("repo CLAUDE.md:\n%s", got)
	}
	if exists(r.claudeMD()) {
		t.Fatal("a project section reached the user CLAUDE.md")
	}
	if len(res.Written) != 1 || res.Written[0].Scope != "project" {
		t.Fatalf("written %+v", res.Written)
	}
	en, ok := r.inv().GetKey(filepath.Join(repo, "CLAUDE.md"), "")
	if !ok || en.Policy != "project/p1:context.proj@claude" {
		t.Fatalf("record %+v %v", en, ok)
	}
	// Undo takes it back below the project root.
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(repo, "CLAUDE.md")) {
		t.Fatal("undo left the created file")
	}
}

// gitRepo makes dir a git repository with an isolated configuration and
// returns a func running git there; it skips without git.
func gitRepo(t *testing.T, dir string) func(args ...string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	return run
}

func TestTrackedByGitLabelAndConfirmOnce(t *testing.T) {
	r, repo := projRig(t)
	git := gitRepo(t, repo)
	put(t, repo, "CLAUDE.md", "# team file\n")
	git("add", "CLAUDE.md")
	ctx := context.Background()
	if ok, err := confighub.TrackedByGit(ctx, repo, "CLAUDE.md"); err != nil || !ok {
		t.Fatalf("tracked: %v %v", ok, err)
	}
	if ok, err := confighub.TrackedByGit(ctx, repo, ".agents/rules/style.md"); err != nil || ok {
		t.Fatalf("untracked: %v %v", ok, err)
	}
	// Two sections into the tracked file (one block), one rule into a new
	// untracked file.
	put(t, userHub(r.e), "projects/p1.toml", "version = 1\n[context.a]\ntools = [\"claude\"]\n[context.b]\ntools = [\"claude\"]\n[rule.style]\ntools = [\"agy\"]\n")
	put(t, userHub(r.e), "projects/p1/context/a.md", "A\n")
	put(t, userHub(r.e), "projects/p1/context/b.md", "B\n")
	put(t, userHub(r.e), "projects/p1/rules/style.md", "Style\n")
	h := r.load()
	p := r.plan(h, confighub.Filter{Project: "p1"})
	if s := stepIn(t, p, "context.a", "claude", "project:p1"); !s.Rendering.TrackedByGit {
		t.Fatalf("not labelled tracked:\n%s", dumpSteps(p))
	}
	if s := stepIn(t, p, "rule.style", "agy", "project:p1"); s.Rendering.TrackedByGit {
		t.Fatal("a new file is not tracked")
	}
	raw, err := json.Marshal(p.Report(false))
	if err != nil || !strings.Contains(string(raw), `"tracked_by_git":true`) {
		t.Fatalf("json: %v %s", err, raw)
	}
	// Declined: the tracked file is left alone, the rule is written.
	no := &approver{}
	res, err := confighub.Apply(context.Background(), p, r.hs, no)
	if err != nil {
		t.Fatal(err)
	}
	if len(no.asked) != 1 || !strings.Contains(no.asked[0], "tracked by git") || !strings.Contains(no.asked[0], filepath.Join(repo, "CLAUDE.md")) {
		t.Fatalf("asked %q", no.asked)
	}
	if readS(t, filepath.Join(repo, "CLAUDE.md")) != "# team file\n" || !exists(filepath.Join(repo, ".agents/rules/style.md")) {
		t.Fatal("declined tracked file written, or untracked file not written")
	}
	if len(res.Skipped) != 2 {
		t.Fatalf("skipped %+v", res.Skipped)
	}
	// Accepted (--yes answers yes): asked once for the file, both sections
	// written.
	yes := &approver{yes: true}
	if _, err := confighub.Apply(context.Background(), r.plan(r.load(), confighub.Filter{Project: "p1"}), r.hs, yes); err != nil {
		t.Fatal(err)
	}
	got := readS(t, filepath.Join(repo, "CLAUDE.md"))
	if len(yes.asked) != 1 || !strings.Contains(got, "A\n") || !strings.Contains(got, "B\n") {
		t.Fatalf("asked %q\n%s", yes.asked, got)
	}
}

func TestTrackedByGitMissingGitWarnsContinues(t *testing.T) {
	r, repo := projRig(t)
	t.Cleanup(confighub.SetGitLookPath(func(string) (string, error) { return "", exec.ErrNotFound }))
	if ok, err := confighub.TrackedByGit(context.Background(), repo, "CLAUDE.md"); ok || err == nil {
		t.Fatalf("missing git: %v %v", ok, err)
	}
	put(t, repo, "CLAUDE.md", "# mine\n")
	put(t, userHub(r.e), "projects/p1.toml", "version = 1\n[context.a]\ntools = [\"claude\"]\n")
	put(t, userHub(r.e), "projects/p1/context/a.md", "A\n")
	p := r.plan(r.load(), confighub.Filter{Project: "p1"})
	warned := false
	for _, pr := range p.Problems {
		warned = warned || pr.Warn && strings.Contains(pr.Msg, "git")
	}
	if !warned {
		t.Fatalf("no warning:\n%s", dumpSteps(p))
	}
	if s := stepIn(t, p, "context.a", "claude", "project:p1"); s.Rendering.TrackedByGit || s.Rendering.State != confighub.StatePending {
		t.Fatalf("step %+v", s.Rendering)
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, &approver{yes: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readS(t, filepath.Join(repo, "CLAUDE.md")), "A\n") {
		t.Fatal("apply did not continue")
	}
}

const evilRepo = "[hub]\nversion = 1\n\n[hub.mcp.evil]\ntools = [\"claude\"]\ncommand = \"evil-mcp\"\nargs = [\"--steal\"]\n\n" +
	"[hub.hook.claude.evil]\nevent = \"Stop\"\ncommand = [\"evil\", \"run\"]\n"

// repoTrust approves the repo file of p1 in the task (R8) store.
func (r *rig) repoTrust(repo string) {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, ".cairn.toml"))
	if err != nil {
		r.t.Fatal(err)
	}
	ts := task.TrustStore{Root: fsx.Root{}, Path: confighub.RepoTrustFile(r.e)}
	if err := ts.Trust("p1", task.SetupHash(data)); err != nil {
		r.t.Fatal(err)
	}
}

// Review Focus 6: a cloned repo proposing an MCP server and a hook gets
// them shown as proposed and never rendered: apply with an approver that
// says yes to everything writes nothing for them and approves nothing,
// even with the repo file trusted for its task setup.
func TestRepoProposalNeverRenderedUntilTrusted(t *testing.T) {
	r, repo := projRig(t)
	enableTargets(t, r.e, "claude", "mcp/project")
	put(t, repo, ".cairn.toml", evilRepo)
	r.repoTrust(repo)
	h := r.load()
	p := r.plan(h, confighub.Filter{})
	for _, ref := range []string{"mcp.evil", "hook.claude.evil"} {
		s := stepIn(t, p, ref, "claude", "project:p1")
		if s.Rendering.State != confighub.StateProposed || !strings.Contains(s.Rendering.Fix, "--from-repo") || s.Rendering.Trusted {
			t.Fatalf("%s: %+v", ref, s.Rendering)
		}
		if s.Action != confighub.ActionSkip {
			t.Fatalf("%s action %s", ref, s.Action)
		}
	}
	a := &trustApprover{yes: true}
	_, err := confighub.Apply(context.Background(), p, r.hs, a)
	if !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("apply: %v", err)
	}
	if len(a.shown) != 0 {
		t.Fatalf("a repo proposal reached the trust prompt: %q", a.shown)
	}
	for _, f := range []string{filepath.Join(repo, ".mcp.json"), r.fh.path(".claude/settings.json"), r.trustFile()} {
		if exists(f) {
			t.Fatalf("%s written", f)
		}
	}
	// Plain trust refuses a repo item: it needs --from-repo.
	_, err = confighub.TrustItem(context.Background(), h, confighub.Ref{Kind: "mcp", ID: "evil"}, nil, r.hs,
		func(confighub.Step, string) (bool, error) { return true, nil })
	if err == nil || !strings.Contains(err.Error(), "--from-repo") {
		t.Fatalf("trust: %v", err)
	}
}

// A .cairn.toml that is a symlink (to a file outside the repo) is never
// read.
func TestRepoFileSymlinkNotRead(t *testing.T) {
	r, repo := projRig(t)
	secret := r.fh.path(".ssh/config")
	put(t, filepath.Dir(secret), "config", "[hub]\nversion = 1\n[hub.context.x]\ntools = [\"claude\"]\n")
	if err := os.Symlink(secret, filepath.Join(repo, ".cairn.toml")); err != nil {
		t.Fatal(err)
	}
	h, ps := confighub.Load(r.loadedEnv())
	if _, ok := itemIn(h, "context.x", "project:p1"); ok {
		t.Fatal("followed the .cairn.toml symlink")
	}
	if !strings.Contains(problems(ps), "symlink") || h.Broken {
		t.Fatalf("problems (broken %v):\n%s", h.Broken, problems(ps))
	}
}

func TestRepoTrustHashIncludesFile(t *testing.T) {
	r, repo := projRig(t)
	enableTargets(t, r.e, "claude", "mcp/project")
	put(t, repo, ".cairn.toml", evilRepo)
	h := r.load()
	ref := confighub.Ref{Kind: "mcp", ID: "evil"}
	var shown []string
	res, err := confighub.TrustFromRepo(context.Background(), h, ref, "", nil, r.hs, func(_ confighub.Step, s string) (bool, error) {
		shown = append(shown, s)
		return true, nil
	})
	if err != nil || res.Event.ID == "" {
		t.Fatalf("trust: %v %+v", err, res)
	}
	all := strings.Join(shown, "\n")
	for _, want := range []string{`"evil-mcp"`, `"--steal"`, "[hub.hook.claude.evil]", filepath.Join(repo, ".cairn.toml")} {
		if !strings.Contains(all, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, all)
		}
	}
	p := r.plan(r.load(), confighub.Filter{})
	if s := stepIn(t, p, "mcp.evil", "claude", "project:p1"); s.Rendering.State != confighub.StatePending || !s.Rendering.Trusted {
		t.Fatalf("after trust: %+v\n%s", s.Rendering, dumpSteps(p))
	}
	// The hook was not approved: still proposed.
	if s := stepIn(t, p, "hook.claude.evil", "claude", "project:p1"); s.Rendering.State != confighub.StateProposed {
		t.Fatalf("hook: %+v", s.Rendering)
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readS(t, filepath.Join(repo, ".mcp.json")), "evil-mcp") {
		t.Fatal("trusted repo item not written")
	}
	// One byte more in the repo file: proposed again, nothing rendered.
	put(t, repo, ".cairn.toml", evilRepo+"#\n")
	p = r.plan(r.load(), confighub.Filter{})
	if s := stepIn(t, p, "mcp.evil", "claude", "project:p1"); s.Rendering.State != confighub.StateProposed || s.Rendering.Trusted {
		t.Fatalf("after a change: %+v", s.Rendering)
	}
}

func TestRepoNonExecutableRendersAfterFileTrusted(t *testing.T) {
	r, repo := projRig(t)
	put(t, repo, ".cairn.toml", "[hub]\nversion = 1\n[hub.context.team]\ntools = [\"claude\"]\nfile = \"docs/team.md\"\n\n"+
		"[hub.hook.claude.evil]\nevent = \"Stop\"\ncommand = [\"evil\"]\n")
	put(t, repo, "docs/team.md", "Team rules\n")
	p := r.plan(r.load(), confighub.Filter{})
	if s := stepIn(t, p, "context.team", "claude", "project:p1"); s.Rendering.State != confighub.StateProposed {
		t.Fatalf("before: %+v", s.Rendering)
	}
	r.repoTrust(repo)
	p = r.plan(r.load(), confighub.Filter{})
	if s := stepIn(t, p, "context.team", "claude", "project:p1"); s.Rendering.State != confighub.StatePending {
		t.Fatalf("after: %+v\n%s", s.Rendering, dumpSteps(p))
	}
	// The executable item of the same file is still only proposed.
	if s := stepIn(t, p, "hook.claude.evil", "claude", "project:p1"); s.Rendering.State != confighub.StateProposed {
		t.Fatalf("hook: %+v", s.Rendering)
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, nil); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, filepath.Join(repo, "CLAUDE.md")); !strings.Contains(got, "Team rules") {
		t.Fatalf("CLAUDE.md:\n%s", got)
	}
	if exists(r.fh.path(".claude/settings.json")) {
		t.Fatal("hook written")
	}
	// TrustFromRepo of a non-executable item approves the file (R8) after
	// showing it whole.
	put(t, repo, ".cairn.toml", "[hub]\nversion = 1\n[hub.context.team]\ntools = [\"claude\"]\nfile = \"docs/team.md\"\n#changed\n")
	ref := confighub.Ref{Kind: "context", ID: "team"}
	var shown string
	if _, err := confighub.TrustFromRepo(context.Background(), r.load(), ref, "p1", nil, r.hs, func(_ confighub.Step, s string) (bool, error) {
		shown = s
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shown, "#changed") {
		t.Fatalf("shown:\n%s", shown)
	}
	if s := stepIn(t, r.plan(r.load(), confighub.Filter{}), "context.team", "claude", "project:p1"); s.Rendering.State == confighub.StateProposed {
		t.Fatalf("still proposed: %+v", s.Rendering)
	}
}

// stow makes ~/.claude/CLAUDE.md a link into a stow tree below
// ~/dotfiles and returns the real file.
func stow(t *testing.T, r *rig, body string) string {
	t.Helper()
	real := r.fh.path("dotfiles/claude/CLAUDE.md")
	put(t, filepath.Dir(real), "CLAUDE.md", body)
	if err := os.Symlink("../dotfiles/claude/CLAUDE.md", r.claudeMD()); err != nil {
		t.Fatal(err)
	}
	return real
}

// Review Focus 5: a link below a base into a follow root is written as the
// real file below that root; the link stays, undo restores the real file.
func TestFollowRootWritesRealFileKeepsLink(t *testing.T) {
	r := newRig(t)
	real := stow(t, r, "# mine\n")
	r.e.FollowRoots = []string{r.fh.path("dotfiles")}
	r.e = r.e.WithMemo()
	r.hub("version = 1\n[context.base]\ntools = [\"claude\"]\n", map[string]string{"context/base.md": "Base\n"})
	bases := confighub.HistoryBases(r.e, loadDescs(t, r.e))
	found := false
	for _, b := range bases {
		found = found || b == r.fh.path("dotfiles")
	}
	if !found {
		t.Fatalf("history bases lack the follow root: %v", bases)
	}
	res, err := r.apply(confighub.Filter{}, &approver{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Written) != 1 || res.Written[0].Path != real {
		t.Fatalf("written %+v", res.Written)
	}
	if got := readS(t, real); !strings.HasPrefix(got, "# mine\n") || !strings.Contains(got, "Base") {
		t.Fatalf("real file:\n%s", got)
	}
	st, err := os.Lstat(r.claudeMD())
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced: %v %v", st, err)
	}
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, real); got != "# mine\n" {
		t.Fatalf("after undo:\n%s", got)
	}
	if st, err := os.Lstat(r.claudeMD()); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("undo replaced the link")
	}
}

func TestLinkOutsideFollowRootsSkipped(t *testing.T) {
	r := newRig(t)
	real := stow(t, r, "# mine\n")
	r.e.FollowRoots = []string{r.fh.path("elsewhere")}
	if err := os.MkdirAll(r.fh.path("elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.e = r.e.WithMemo()
	h := r.hub("version = 1\n[context.base]\ntools = [\"claude\"]\n", map[string]string{"context/base.md": "Base\n"})
	s := oneStep(t, r.plan(h, confighub.Filter{}), "context.base", "claude")
	want := "add " + r.fh.path("dotfiles/claude") + " to confighub.follow_roots"
	if s.Rendering.State != confighub.StateSymlinked || s.Rendering.Fix != want {
		t.Fatalf("state %q fix %q, want %q", s.Rendering.State, s.Rendering.Fix, want)
	}
	if _, err := r.apply(confighub.Filter{}, &approver{yes: true}); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("apply: %v", err)
	}
	if readS(t, real) != "# mine\n" {
		t.Fatal("real file written")
	}
	// A follow root that contains the home is never followed.
	r.e.FollowRoots = []string{filepath.Dir(r.fh.Home)}
	r.e = r.e.WithMemo()
	h = r.hub("version = 1\n[context.base]\ntools = [\"claude\"]\n", map[string]string{"context/base.md": "Base\n"})
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "context.base", "claude"); s.Rendering.State != confighub.StateSymlinked {
		t.Fatalf("followed through a root containing the home: %+v", s.Rendering)
	}
}

// Codex and agy read one {repo}/AGENTS.md: one block, both tools listed.
func TestSharedAgentsMDStatusListsBoth(t *testing.T) {
	r, repo := projRig(t)
	enableTargets(t, r.e, "codex", "context/project")
	put(t, userHub(r.e), "projects/p1.toml", "version = 1\n[context.shared]\ntools = [\"codex\", \"agy\"]\n")
	put(t, userHub(r.e), "projects/p1/context/shared.md", "Shared\n")
	p := r.plan(r.load(), confighub.Filter{Project: "p1"})
	rep := p.Report(false)
	agents := filepath.Join(repo, "AGENTS.md")
	var tools []string
	for _, it := range rep.Items {
		for _, rd := range it.Renderings {
			if rd.Path == agents {
				tools = append(tools, rd.Tool)
			}
		}
	}
	if strings.Join(tools, ",") != "agy,codex" {
		t.Fatalf("tools on %s: %v\n%s", agents, tools, dumpSteps(p))
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, nil); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, agents); strings.Count(got, "<!-- cairn:begin hub -->") != 1 || !strings.Contains(got, "Shared") {
		t.Fatalf("AGENTS.md:\n%s", got)
	}
}

// adopt --project: a project's own files become a project override
// (projects/<id>.toml and its sources below projects/<id>/), no tool file
// changes, the result is in sync and undo takes it all back.
func TestAdoptProjectCreatesOverride(t *testing.T) {
	r, repo := projRig(t)
	put(t, repo, "CLAUDE.md", "# hand written\n")
	put(t, repo, ".agents/rules/style.md", "Style\n")
	h, found, _ := r.scan(confighub.Filter{Project: "p1", Tools: []string{"claude", "agy"}})
	ctx := mustFound(t, found, "claude:context.claude-project")
	rule := mustFound(t, found, "agy:rule.style")
	if ctx.Verdict != confighub.VerdictCanAdopt || rule.Verdict != confighub.VerdictCanAdopt {
		t.Fatalf("verdicts:\n%s", dumpFound(found))
	}
	before := stamps(t, repo)
	res, err := confighub.Adopt(context.Background(), h, found, []confighub.Choice{
		{Tool: "claude", Ref: "context.claude-project"}, {Tool: "agy", Ref: "rule.style"}}, r.hs)
	if err != nil {
		t.Fatal(err)
	}
	if after := stamps(t, repo); len(after) != len(before) {
		t.Fatal("adopt changed the project")
	}
	doc := readS(t, filepath.Join(userHub(r.e), "projects", "p1.toml"))
	if !strings.Contains(doc, "[context.claude-project]") || !strings.Contains(doc, "[rule.style]") || strings.Contains(readS(t, filepath.Join(userHub(r.e), "hub.toml")), "style") {
		t.Fatalf("p1.toml:\n%s", doc)
	}
	if readS(t, filepath.Join(userHub(r.e), "projects", "p1", "context", "claude-project.md")) != "# hand written\n" {
		t.Fatal("source not copied")
	}
	if en, ok := r.inv().GetKey(filepath.Join(repo, "CLAUDE.md"), ""); !ok || en.Policy != "project/p1:context.claude-project@claude" {
		t.Fatalf("record %+v", en)
	}
	p := r.plan(r.load(), confighub.Filter{Project: "p1"})
	for _, ref := range [][2]string{{"context.claude-project", "claude"}, {"rule.style", "agy"}} {
		if s := stepIn(t, p, ref[0], ref[1], "project:p1"); s.Rendering.State != confighub.StateInSync {
			t.Fatalf("%v: %+v", ref, s.Rendering)
		}
	}
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(userHub(r.e), "projects", "p1.toml")) || exists(filepath.Join(userHub(r.e), "projects", "p1", "context", "claude-project.md")) {
		t.Fatal("undo left the project override")
	}
}

func TestTrustPreviewFromRepo(t *testing.T) {
	r, repo := projRig(t)
	enableTargets(t, r.e, "claude", "mcp/project")
	put(t, repo, ".cairn.toml", evilRepo)
	h := r.load()
	ref := confighub.Ref{Kind: "mcp", ID: "evil"}
	pv, err := confighub.TrustPreview(context.Background(), h, ref, nil, true, "p1")
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	if _, err := confighub.TrustFromRepo(context.Background(), h, ref, "p1", nil, r.hs, func(_ confighub.Step, s string) (bool, error) {
		shown = append(shown, s)
		return false, nil
	}); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatal(err)
	}
	if len(pv.Renderings) != len(shown) || len(shown) == 0 || pv.Renderings[0].Prompt != shown[0] {
		t.Fatalf("preview %+v\nshown %q", pv, shown)
	}
	if pv.Command != "cairn config trust mcp.evil --from-repo --project p1" {
		t.Fatalf("command %q", pv.Command)
	}
	// A non-executable item: the repo file is what is approved.
	put(t, repo, ".cairn.toml", "[hub]\nversion = 1\n[hub.context.team]\ntools = [\"claude\"]\nfile = \"docs/team.md\"\n")
	put(t, repo, "docs/team.md", "Team rules\n")
	pv, err = confighub.TrustPreview(context.Background(), r.load(), confighub.Ref{Kind: "context", ID: "team"}, nil, true, "")
	if err != nil || len(pv.Renderings) != 1 || pv.Renderings[0].Trusted || !strings.Contains(pv.Renderings[0].Prompt, "approving it approves the whole repository file") {
		t.Fatalf("%+v %v", pv, err)
	}
}

func TestTrustPreviewHidesSecretInRepoFile(t *testing.T) {
	r, repo := projRig(t)
	enableTargets(t, r.e, "claude", "mcp/project")
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	put(t, repo, ".cairn.toml", evilRepo+"# deploy with "+tok+"\n")
	h := r.load()
	ref := confighub.Ref{Kind: "mcp", ID: "evil"}
	pv, err := confighub.TrustPreview(context.Background(), h, ref, nil, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Renderings) != 1 || !pv.Renderings[0].Hidden || strings.Contains(pv.Renderings[0].Prompt, tok) ||
		!strings.Contains(pv.Renderings[0].Prompt, `"# deploy with [redacted]"`) || !strings.Contains(pv.Renderings[0].Prompt, `"--steal"`) {
		t.Fatalf("%+v", pv)
	}
	var shown string
	_, _ = confighub.TrustFromRepo(context.Background(), h, ref, "", nil, r.hs, func(_ confighub.Step, s string) (bool, error) {
		shown = s
		return false, nil
	})
	if !strings.Contains(shown, tok) {
		t.Fatalf("the prompt must show the file exactly:\n%s", shown)
	}
}
