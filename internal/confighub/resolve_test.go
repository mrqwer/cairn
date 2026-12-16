package confighub_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

func itemOf(kind, tool, id string) confighub.Item {
	return confighub.Item{Ref: confighub.Ref{Kind: kind, Tool: tool, ID: id}}
}

func TestResolveEnvTemplates(t *testing.T) {
	e, fh := newFakeHome(t)
	ds := loadDescs(t, e)
	cl := descOf(t, ds, "claude")
	ctx := targetOf(t, cl, "context", "user")

	r, err := fh.resolve(e, cl, ctx, itemOf("context", "", "main"), "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Abs != fh.path(".claude/CLAUDE.md") || r.Base != fh.path(".claude") || r.Rel != "CLAUDE.md" {
		t.Fatalf("default: %+v", r)
	}

	custom := filepath.Join(fh.Home, "cc")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatal(err)
	}
	// A sentinel in the real process environment must be ignored.
	t.Setenv("CLAUDE_CONFIG_DIR", "/etc/sentinel")
	fh.setenv("CLAUDE_CONFIG_DIR", custom)
	e2 := e.WithMemo()
	r, err = fh.resolve(e2, cl, ctx, itemOf("context", "", "main"), "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Abs != filepath.Join(custom, "CLAUDE.md") {
		t.Fatalf("env set: %+v", r)
	}
	fh.setenv("CLAUDE_CONFIG_DIR", "")
	r, err = fh.resolve(e.WithMemo(), cl, ctx, itemOf("context", "", "main"), "")
	if err != nil || r.Base != fh.path(".claude") {
		t.Fatalf("env empty falls back to default: %+v %v", r, err)
	}

	// {id} in path and key.
	mcp := targetOf(t, descOf(t, ds, "codex"), "mcp", "user")
	r, err = fh.resolve(e, descOf(t, ds, "codex"), mcp, itemOf("mcp", "", "github"), "")
	if err != nil || r.Key != "mcp_servers.github" || r.Rel != "config.toml" {
		t.Fatalf("mcp: %+v %v", r, err)
	}
	sk := targetOf(t, cl, "skill", "user")
	r, err = fh.resolve(e, cl, sk, itemOf("skill", "", "review"), "")
	if err != nil || r.Rel != "skills/review" {
		t.Fatalf("skill: %+v %v", r, err)
	}

	// {repo} comes from the registered project.
	repo := filepath.Join(fh.Home, "projects", "p1")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	e.Projects = []confighub.Project{{ID: "p1", Root: repo}}
	pt := targetOf(t, cl, "context", "project")
	r, err = fh.resolve(e.WithMemo(), cl, pt, itemOf("context", "", "main"), "p1")
	if err != nil || r.Abs != filepath.Join(repo, "CLAUDE.md") {
		t.Fatalf("project: %+v %v", r, err)
	}
	if _, err = confighub.Resolve(e.WithMemo(), cl, pt, itemOf("context", "", "main"), ""); err == nil {
		t.Fatal("project scope without a project must fail")
	}
	if _, err = confighub.Resolve(e.WithMemo(), cl, pt, itemOf("context", "", "main"), "nope"); err == nil {
		t.Fatal("unknown project must fail")
	}
}

func TestResolveRefusesUnsafeIDAndPath(t *testing.T) {
	e, fh := newFakeHome(t)
	ds := loadDescs(t, e)
	cl := descOf(t, ds, "claude")
	sk := targetOf(t, cl, "skill", "user")
	for _, id := range []string{"", "../x", "a/b", "a.b", ".", "..", "x\x1b[2J", "a b", strings.Repeat("a", 200)} {
		_, err := fh.resolve(e, cl, sk, itemOf("skill", "", id), "")
		if err == nil {
			t.Errorf("id %q accepted", id)
			continue
		}
		if strings.ContainsAny(err.Error(), "\x1b") {
			t.Errorf("error text not safe: %q", err.Error())
		}
	}
	for _, p := range []string{"../x", "/abs", "a//b", "./a", "a/../b", ""} {
		bad := sk
		bad.Path = p
		if _, err := fh.resolve(e, cl, bad, itemOf("skill", "", "ok"), ""); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	bad := sk
	bad.Base = "nosuchbase"
	if _, err := fh.resolve(e, cl, bad, itemOf("skill", "", "ok"), ""); err == nil {
		t.Error("unknown base accepted")
	}
}

func TestCheckBaseRefusesSecretsDirs(t *testing.T) {
	e, fh := newFakeHome(t)
	for _, s := range []string{".ssh", ".gnupg", ".aws", ".kube", ".ssh/sub"} {
		if err := confighub.CheckBase(e, fh.path(s)); err == nil {
			t.Errorf("%s accepted", s)
		}
	}
	for _, ok := range []string{fh.Home, fh.path(".claude"), fh.path("dotfiles/claude"), e.XDG.Config, filepath.Join(e.XDG.Data, "x")} {
		if err := confighub.CheckBase(e, ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"/etc", "/", filepath.Join(fh.Root, "elsewhere"), "relative/path"} {
		if err := confighub.CheckBase(e, bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	// A registered project root and a follow root are allowed.
	proj := filepath.Join(fh.Root, "work", "p")
	e.Projects = []confighub.Project{{ID: "p", Root: proj}}
	e.FollowRoots = []string{filepath.Join(fh.Root, "stow")}
	for _, ok := range []string{proj, filepath.Join(proj, ".agents"), filepath.Join(fh.Root, "stow", "claude")} {
		if err := confighub.CheckBase(e, ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	// Resolve refuses a base env pointing into ~/.ssh.
	ds := loadDescs(t, e)
	cl := descOf(t, ds, "claude")
	if err := os.MkdirAll(fh.path(".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	fh.setenv("CLAUDE_CONFIG_DIR", fh.path(".ssh"))
	if _, err := confighub.Resolve(e.WithMemo(), cl, targetOf(t, cl, "context", "user"), itemOf("context", "", "m"), ""); err == nil {
		t.Fatal("Resolve accepted ~/.ssh as a base")
	}
	// A resolved path below the home base is also checked.
	hm := targetOf(t, cl, "mcp", "user")
	hm.Path = ".ssh/config"
	if _, err := confighub.Resolve(e.WithMemo(), cl, hm, itemOf("mcp", "", "m"), ""); err == nil {
		t.Fatal("Resolve accepted a path inside ~/.ssh")
	}
}

func TestBaseSymlinkResolvedInnerSymlinkSkipped(t *testing.T) {
	e, fh := newFakeHome(t)
	ds := loadDescs(t, e)
	cl := descOf(t, ds, "claude")
	ctx := targetOf(t, cl, "context", "user")

	// ~/.claude -> dotfiles/claude (stow).
	dot := fh.path("dotfiles/claude")
	if err := os.MkdirAll(dot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(fh.path(".claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dot, fh.path(".claude")); err != nil {
		t.Fatal(err)
	}
	r, err := fh.resolve(e.WithMemo(), cl, ctx, itemOf("context", "", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Base != dot || r.Abs != filepath.Join(dot, "CLAUDE.md") {
		t.Fatalf("base symlink not resolved: %+v", r)
	}
	fh.mustInside(t, r.Abs)

	real := filepath.Join(dot, "real.md")
	if err := os.WriteFile(real, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A file symlink, a link to a link, and a dangling link are never read.
	if err := os.Symlink(real, filepath.Join(dot, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	st, err := confighub.Inspect(e, r)
	if err != nil || st.Problem != "symlinked" || st.Exists && len(st.Data) != 0 {
		t.Fatalf("file link: %+v %v", st, err)
	}
	if err := os.Symlink("CLAUDE.md", filepath.Join(dot, "l2.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dot, "gone"), filepath.Join(dot, "dangling.md")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"l2.md", "dangling.md"} {
		rr := r
		rr.Rel, rr.Abs = rel, filepath.Join(dot, rel)
		st, err = confighub.Inspect(e, rr)
		if err != nil || st.Problem != "symlinked" {
			t.Errorf("%s: %+v %v", rel, st, err)
		}
	}
	// A directory symlink inside the base is not followed either.
	if err := os.MkdirAll(fh.path("elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fh.path("elsewhere"), filepath.Join(dot, "skills")); err != nil {
		t.Fatal(err)
	}
	rr := r
	rr.Rel, rr.Abs = "skills/x", filepath.Join(dot, "skills/x")
	if st, err = confighub.Inspect(e, rr); err != nil || st.Problem != "symlinked" {
		t.Errorf("dir link: %+v %v", st, err)
	}
}

func TestBaseOutsideAllowedRootsRefusedUnlessFollowed(t *testing.T) {
	e, fh := newFakeHome(t)
	ds := loadDescs(t, e)
	cl := descOf(t, ds, "claude")
	ctx := targetOf(t, cl, "context", "user")
	stow := filepath.Join(fh.Root, "stow", "claude")
	if err := os.MkdirAll(stow, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(fh.path(".claude"))
	if err := os.Symlink(stow, fh.path(".claude")); err != nil {
		t.Fatal(err)
	}
	if _, err := confighub.Resolve(e.WithMemo(), cl, ctx, itemOf("context", "", "m"), ""); err == nil {
		t.Fatal("base resolving outside home accepted without follow_roots")
	}
	e.FollowRoots = []string{filepath.Join(fh.Root, "stow")}
	r, err := fh.resolve(e.WithMemo(), cl, ctx, itemOf("context", "", "m"), "")
	if err != nil || r.Base != stow {
		t.Fatalf("followed root: %+v %v", r, err)
	}
}

func TestMissingBaseNotCreated(t *testing.T) {
	e, fh := newFakeHome(t)
	ds := loadDescs(t, e)
	cl := descOf(t, ds, "claude")
	missing := filepath.Join(fh.Home, "nowhere")
	fh.setenv("CLAUDE_CONFIG_DIR", missing)
	r, err := confighub.Resolve(e.WithMemo(), cl, targetOf(t, cl, "context", "user"), itemOf("context", "", "m"), "")
	if !errors.Is(err, confighub.ErrBaseMissing) {
		t.Fatalf("err = %v", err)
	}
	if _, serr := os.Lstat(missing); !os.IsNotExist(serr) {
		t.Fatal("missing base was created")
	}
	st, err := confighub.Inspect(e, r)
	if err != nil || st.Problem != "base missing" {
		t.Fatalf("inspect: %+v %v", st, err)
	}
	// A project root that does not exist.
	e.Projects = []confighub.Project{{ID: "p", Root: filepath.Join(fh.Home, "noproj")}}
	if _, err = confighub.Resolve(e.WithMemo(), cl, targetOf(t, cl, "context", "project"), itemOf("context", "", "m"), "p"); !errors.Is(err, confighub.ErrBaseMissing) {
		t.Fatalf("project: %v", err)
	}
}

func resolvedIn(t *testing.T, e confighub.Env, fh *fakeHome, rel string) confighub.Resolved {
	t.Helper()
	base := fh.path(".claude")
	return confighub.Resolved{Tool: "claude", Base: base, Rel: rel, Abs: filepath.Join(base, rel)}
}

func TestInspectStates(t *testing.T) {
	e, fh := newFakeHome(t)
	base := fh.path(".claude")
	write := func(rel string, data []byte, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}

	st, err := confighub.Inspect(e, resolvedIn(t, e, fh, "absent.md"))
	if err != nil || st.Exists || st.Problem != "" {
		t.Fatalf("absent: %+v %v", st, err)
	}

	write("ok.md", []byte("hello"), 0o644)
	st, err = confighub.Inspect(e, resolvedIn(t, e, fh, "ok.md"))
	if err != nil || !st.Exists || string(st.Data) != "hello" || st.Problem != "" || st.Mode.Perm() != 0o644 {
		t.Fatalf("ok: %+v %v", st, err)
	}

	write("big.md", make([]byte, 8<<20), 0o644)
	if st, err = confighub.Inspect(e, resolvedIn(t, e, fh, "big.md")); err != nil || st.Problem != "" {
		t.Fatalf("exactly 8 MiB must be readable: %+v %v", st, err)
	}
	write("huge.md", make([]byte, 8<<20+1), 0o644)
	if st, err = confighub.Inspect(e, resolvedIn(t, e, fh, "huge.md")); err != nil || st.Problem != "too-large" {
		t.Fatalf("huge: %+v %v", st, err)
	}

	if os.Geteuid() != 0 {
		write("ro.md", []byte("x"), 0o444)
		if st, err = confighub.Inspect(e, resolvedIn(t, e, fh, "ro.md")); err != nil || st.Problem != "read-only" || string(st.Data) != "x" {
			t.Fatalf("read-only file: %+v %v", st, err)
		}
		write("rod/f.md", []byte("x"), 0o644)
		if err := os.Chmod(filepath.Join(base, "rod"), 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(base, "rod"), 0o755) })
		if st, err = confighub.Inspect(e, resolvedIn(t, e, fh, "rod/f.md")); err != nil || st.Problem != "read-only" {
			t.Fatalf("read-only dir: %+v %v", st, err)
		}
		// Absent file in a read-only dir.
		if st, err = confighub.Inspect(e, resolvedIn(t, e, fh, "rod/new.md")); err != nil || st.Problem != "read-only" || st.Exists {
			t.Fatalf("absent in read-only dir: %+v %v", st, err)
		}
	}

	if err := syscall.Mkfifo(filepath.Join(base, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err = confighub.Inspect(e, resolvedIn(t, e, fh, "pipe")); err != nil || st.Problem != "not-a-file" {
		t.Fatalf("fifo: %+v %v", st, err)
	}
	if err := os.MkdirAll(filepath.Join(base, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st, err = confighub.Inspect(e, resolvedIn(t, e, fh, "adir")); err != nil || st.Problem != "not-a-file" {
		t.Fatalf("dir: %+v %v", st, err)
	}
	// A regular file where a directory belongs.
	if st, err = confighub.Inspect(e, resolvedIn(t, e, fh, "ok.md/x")); err != nil || st.Problem != "not-a-file" {
		t.Fatalf("file as dir: %+v %v", st, err)
	}
}

func TestFakeHomeCatchesEscape(t *testing.T) {
	_, fh := newFakeHome(t)
	probe := &fakeHome{Root: fh.Root}
	probe.record(fh.path(".claude/CLAUDE.md"))
	if v := probe.violations(); len(v) != 0 {
		t.Fatalf("inside path flagged: %v", v)
	}
	probe.record("/etc/x")
	if v := probe.violations(); len(v) != 1 || v[0] != "/etc/x" {
		t.Fatalf("escape not caught: %v", v)
	}
	// The real environment is the fake one.
	if got := os.Getenv("HOME"); got != fh.Home {
		t.Fatalf("HOME = %q", got)
	}
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"} {
		fh.mustInside(t, os.Getenv(k))
	}
}

func TestResolveCleansTrailingSlashAndHidesEnvValue(t *testing.T) {
	e, fh := newFakeHome(t)
	ds := loadDescs(t, e)
	cl := descOf(t, ds, "claude")
	ctx := targetOf(t, cl, "context", "user")
	fh.setenv("CLAUDE_CONFIG_DIR", fh.path(".claude")+"//")
	r, err := fh.resolve(e.WithMemo(), cl, ctx, itemOf("context", "", "m"), "")
	if err != nil || r.Base != fh.path(".claude") {
		t.Fatalf("trailing slash: %+v %v", r, err)
	}
	fh.setenv("CLAUDE_CONFIG_DIR", "relative-secret-value")
	_, err = confighub.Resolve(e.WithMemo(), cl, ctx, itemOf("context", "", "m"), "")
	if err == nil || strings.Contains(err.Error(), "relative-secret-value") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckBaseResolvesSymlinkedSecretsDir(t *testing.T) {
	e, fh := newFakeHome(t)
	real := fh.path("vault/ssh-real")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, fh.path(".ssh")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{real, filepath.Join(real, "sub"), fh.path(".ssh")} {
		if err := confighub.CheckBase(e, p); err == nil {
			t.Errorf("%s accepted", p)
		}
	}
}
