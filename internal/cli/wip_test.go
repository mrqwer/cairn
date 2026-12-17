package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/host/wip"
)

// wipEnv isolates HOME, XDG and git config, writes a config whose WIP root
// holds one repository with a commit, and returns the repository path.
func wipEnv(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := hostTestEnv(t)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// No background maintenance: its objects/maintenance.lock comes and
	// goes while a test compares the tree (seen on macOS runners).
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "maintenance.auto")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
	t.Setenv("GIT_CONFIG_KEY_1", "gc.auto")
	t.Setenv("GIT_CONFIG_VALUE_1", "0")
	root := filepath.Join(dir, "code")
	repo := filepath.Join(root, "r")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(repo, 0o755))
	must(os.MkdirAll(filepath.Join(dir, "run"), 0o700))
	must(os.MkdirAll(filepath.Join(dir, "config/cairn"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte("[host.wip]\nroots = [\""+root+"\"]\n"), 0o644))
	wipGit(t, repo, "init", "-q", "-b", "main")
	must(os.WriteFile(filepath.Join(repo, "a.txt"), []byte("committed\n"), 0o644))
	wipGit(t, repo, "add", "a.txt")
	wipGit(t, repo, "commit", "-q", "-m", "init")
	return repo
}

func wipGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func wipRefs(t *testing.T, repo string) string {
	return strings.TrimSpace(wipGit(t, repo, "for-each-ref", "--format=%(refname)", "refs/wip"))
}

func TestWipSnapshotDryRunWritesNothing(t *testing.T) {
	repo := wipEnv(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(os.Getenv("XDG_STATE_HOME"), "cairn")
	before := treeSum(t, filepath.Dir(repo))
	out, err := runHost(t, "", "host", "wip-snapshot")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, repo) || !strings.Contains(out, "--run") {
		t.Fatalf("output:\n%s", out)
	}
	if refs := wipRefs(t, repo); refs != "" {
		t.Fatalf("refs %q", refs)
	}
	if treeSum(t, filepath.Dir(repo)) != before {
		t.Fatal("dry run changed the repository")
	}
	if _, err := os.Stat(filepath.Join(state, "wip")); err == nil {
		t.Fatal("dry run wrote state")
	}

	out, err = runHost(t, "", "host", "wip-snapshot", "--run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if refs := wipRefs(t, repo); refs != "refs/wip/main/main" {
		t.Fatalf("refs %q\n%s", refs, out)
	}
	if _, err := os.Stat(filepath.Join(state, "wip", "state.json")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(state, "host", "events.jsonl"))
	if err != nil || !strings.Contains(string(b), `"kind":"wip.snapshot"`) {
		t.Fatalf("events %q %v", b, err)
	}
}

func TestWipListShowRestoreBranch(t *testing.T) {
	repo := wipEnv(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "host", "wip-snapshot", "--run"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := runHost(t, "", "wip", "ls", repo, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var js []struct {
		Repo      string `json:"repo"`
		Snapshots []struct {
			ID, Ref string
		} `json:"snapshots"`
	}
	if err := json.Unmarshal([]byte(out), &js); err != nil || len(js) != 1 || len(js[0].Snapshots) != 1 {
		t.Fatalf("%v\n%s", err, out)
	}
	id := js[0].Snapshots[0].ID
	if out, err = runHost(t, "", "wip", "ls", "--all"); err != nil || !strings.Contains(out, id) || !strings.Contains(out, repo) {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err = runHost(t, "", "wip", "show", id, "--repo", repo); err != nil || !strings.Contains(out, "a.txt") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err = runHost(t, "", "wip", "show", strings.TrimSpace(wipGit(t, repo, "rev-parse", "HEAD")), "--repo", repo); err == nil {
		t.Fatalf("HEAD accepted as a snapshot:\n%s", out)
	}
	head := wipGit(t, repo, "rev-parse", "HEAD")
	if out, err = runHost(t, "", "wip", "restore", id, "--repo", repo); err != nil || !strings.Contains(out, "wip/restore-"+id) {
		t.Fatalf("%v\n%s", err, out)
	}
	if wipGit(t, repo, "rev-parse", "HEAD") != head || wipGit(t, repo, "symbolic-ref", "HEAD") != "refs/heads/main\n" {
		t.Fatal("restore checked out")
	}
	if out, err = runHost(t, "", "wip", "restore", id, "a.txt", "--repo", repo); err == nil {
		t.Fatalf("paths without --worktree accepted:\n%s", out)
	}
}

func TestRestoreWorktreeNeedsPathsAndConfirm(t *testing.T) {
	repo := wipEnv(t)
	a := filepath.Join(repo, "a.txt")
	if err := os.WriteFile(a, []byte("saved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "host", "wip-snapshot", "--run"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, _ := runHost(t, "", "wip", "ls", repo, "--json")
	var js []struct {
		Snapshots []struct{ ID string } `json:"snapshots"`
	}
	if err := json.Unmarshal([]byte(out), &js); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	id := js[0].Snapshots[0].ID
	if err := os.WriteFile(a, []byte("current\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := wipStdinTTY
	t.Cleanup(func() { wipStdinTTY = old })
	wipStdinTTY = func(*cobra.Command) bool { return false }

	if out, err := runHost(t, "", "wip", "restore", id, "--worktree", "--repo", repo); err == nil || !strings.Contains(err.Error(), "path") {
		t.Fatalf("no paths: %v\n%s", err, out)
	}
	before := treeSum(t, repo)
	out, err := runHost(t, "", "wip", "restore", id, "a.txt", "--worktree", "--repo", repo)
	if err == nil || !strings.Contains(err.Error(), "--yes") || !strings.Contains(out, "a.txt") {
		t.Fatalf("no tty: %v\n%s", err, out)
	}
	if treeSum(t, repo) != before {
		t.Fatal("refused restore changed the repository")
	}

	wipStdinTTY = func(*cobra.Command) bool { return true }
	if _, err := runHost(t, "n\n", "wip", "restore", id, "a.txt", "--worktree", "--repo", repo); err == nil {
		t.Fatal("declined restore succeeded")
	}
	if treeSum(t, repo) != before {
		t.Fatal("declined restore changed the repository")
	}
	if out, err := runHost(t, "y\n", "wip", "restore", id, "a.txt", "--worktree", "--repo", repo); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if b, _ := os.ReadFile(a); string(b) != "saved\n" {
		t.Fatalf("a.txt %q", b)
	}
	// The pre-restore state was snapshotted first.
	if n := len(strings.Fields(wipGit(t, repo, "reflog", "show", "--format=%H", "refs/wip/main/main"))); n != 2 {
		t.Fatalf("reflog entries %d", n)
	}
}

func TestRestoreWorktreeRefusesUnsavedThenDisplaces(t *testing.T) {
	repo := wipEnv(t)
	env := filepath.Join(repo, ".env")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("saved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "host", "wip-snapshot", "--run"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, _ := runHost(t, "", "wip", "ls", repo, "--json")
	var js []struct {
		Snapshots []struct{ ID string } `json:"snapshots"`
	}
	if err := json.Unmarshal([]byte(out), &js); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	id := js[0].Snapshots[0].ID
	// .env is tracked in HEAD so the snapshot holds it; the current one
	// is a credential the pre-restore snapshot will not take.
	if err := os.WriteFile(env, []byte("OLD=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wipGit(t, repo, "add", ".env")
	wipGit(t, repo, "commit", "-q", "-m", "env")
	if err := os.WriteFile(env, []byte("TOKEN=current\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "wip", "restore", id, ".env", "--worktree", "--yes", "--repo", repo)
	if err == nil || !strings.Contains(err.Error(), "--force-unsaved") || !strings.Contains(err.Error(), ".env") {
		t.Fatalf("%v\n%s", err, out)
	}
	if b, _ := os.ReadFile(env); string(b) != "TOKEN=current\n" {
		t.Fatalf(".env %q", b)
	}
	out, err = runHost(t, "", "wip", "restore", id, ".env", "--worktree", "--yes", "--force-unsaved", "--repo", repo)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	matches, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "cairn", "wip", "displaced", "*", ".env"))
	if len(matches) != 1 {
		t.Fatalf("displaced %v\n%s", matches, out)
	}
	if b, _ := os.ReadFile(matches[0]); string(b) != "TOKEN=current\n" {
		t.Fatalf("displaced copy %q", b)
	}
}

// Overlapping WIP runs would each load-modify-save the state: a run that
// finds the lock held is skipped, and restore --worktree refuses.
func TestWipRunSkipsWhileAnotherHoldsTheLock(t *testing.T) {
	repo := wipEnv(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "host", "wip-snapshot", "--run"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := runHost(t, "", "wip", "ls", repo, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var js []struct {
		Snapshots []struct{ ID string } `json:"snapshots"`
	}
	if err := json.Unmarshal([]byte(out), &js); err != nil || len(js) != 1 || len(js[0].Snapshots) == 0 {
		t.Fatalf("%v\n%s", err, out)
	}
	snaps := js[0].Snapshots
	statePath := filepath.Join(os.Getenv("XDG_STATE_HOME"), "cairn", "wip", "state.json")
	before, _ := os.ReadFile(statePath)

	unlock, busy, err := wip.Lock(filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "cairn"))
	if err != nil || busy {
		t.Fatalf("lock: busy=%v %v", busy, err)
	}
	defer unlock()
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("dirtier\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = runHost(t, "", "host", "wip-snapshot", "--run")
	if err != nil || !strings.Contains(out, "skipped: another WIP run is in progress") {
		t.Fatalf("%v\n%s", err, out)
	}
	if after, _ := os.ReadFile(statePath); string(after) != string(before) {
		t.Fatal("state written while the lock was held")
	}
	if out, err := runHost(t, "", "wip", "restore", snaps[0].ID, "a.txt", "--worktree", "--yes", "--repo", repo); err == nil ||
		!strings.Contains(err.Error(), "another WIP run is in progress") {
		t.Fatalf("restore --worktree ran under the lock: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(b) != "dirtier\n" {
		t.Fatalf("working tree changed: %q", b)
	}
}
