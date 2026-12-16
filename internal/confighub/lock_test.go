package confighub_test

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

// TestHelperHoldLock is not a test: run as a child process with
// CAIRN_TEST_HOLD_LOCK set, it holds that flock until stdin closes.
func TestHelperHoldLock(t *testing.T) {
	p := os.Getenv("CAIRN_TEST_HOLD_LOCK")
	if p == "" {
		t.Skip("helper process only")
	}
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	_, _ = os.Stdout.WriteString("locked\n")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func holdLockChild(t *testing.T, path string) (release func()) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldLock$")
	cmd.Env = append(os.Environ(), "CAIRN_TEST_HOLD_LOCK="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	release = func() { _ = stdin.Close(); _ = cmd.Wait() }
	t.Cleanup(release)
	if l, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || l != "locked\n" {
		t.Fatalf("helper: %q %v", l, err)
	}
	return release
}

func TestWriterLockWaitsThenBusy(t *testing.T) {
	e, _ := newFakeHome(t)
	p := confighub.LockPath(e.XDG)
	if p != filepath.Join(e.XDG.State, "confighub", "lock") {
		t.Fatalf("lock path %s", p)
	}
	release := holdLockChild(t, p)
	start := time.Now()
	_, err := confighub.WriterLock(e.XDG, 200*time.Millisecond)()
	if !errors.Is(err, confighub.ErrBusy) || err.Error() != "busy: another cairn config command is writing; try again" {
		t.Fatalf("err %v", err)
	}
	if d := time.Since(start); d < 200*time.Millisecond || d > 5*time.Second {
		t.Fatalf("waited %v", d)
	}
	release()
	rel, err := confighub.WriterLock(e.XDG, 0)()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := confighub.WriterLock(e.XDG, 0)(); !errors.Is(err, confighub.ErrBusy) {
		t.Fatalf("second holder: %v", err)
	}
	rel()
	st, err := os.Stat(filepath.Dir(p))
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("lock dir %v %v", st.Mode(), err)
	}
}

// HistoryBases lists the existing, writable tool bases undo may write
// below: never home (~/.claude.json is the tool's), never a missing or a
// read-only base; project bases per registered project.
func TestHistoryBases(t *testing.T) {
	e, fh := newFakeHome(t)
	repo := filepath.Join(fh.Root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	e.Projects = []confighub.Project{{ID: "demo", Root: repo}, {ID: "gone", Root: filepath.Join(fh.Root, "gone")}}
	if os.Geteuid() == 0 {
		t.Skip("root writes read-only dirs")
	}
	ro := fh.path(".gemini/antigravity-cli")
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	ds, ps := confighub.LoadDescriptors(e)
	if len(ps) != 0 {
		t.Fatal(ps)
	}
	got := confighub.HistoryBases(e, ds)
	fh.mustInside(t, got...)
	for _, want := range []string{fh.path(".claude"), fh.path(".codex"), fh.path(".gemini/config"), repo} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	for _, bad := range []string{fh.Home, ro, filepath.Join(fh.Root, "gone")} {
		if slices.Contains(got, bad) {
			t.Errorf("%s listed: %v", bad, got)
		}
	}
	if !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) {
		t.Errorf("not sorted and unique: %v", got)
	}
}

// Review fix 3: a base that contains the home or one of cairn's XDG
// directories (a descriptor base {home}/.local, a project registered at
// ~/.config) is never a history base: undo could otherwise rewrite
// history.jsonl, managed.json or the lock files.
func TestHistoryBasesExcludeAncestorsOfCairnDirs(t *testing.T) {
	e, fh := newFakeHome(t)
	for _, d := range []string{e.XDG.Config, e.XDG.State, e.XDG.Data, e.XDG.Cache} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfgParent := filepath.Dir(e.XDG.Config)
	stateParent := filepath.Dir(e.XDG.State)
	e.Projects = []confighub.Project{{ID: "cfg", Root: cfgParent}, {ID: "home", Root: fh.Home}, {ID: "root", Root: fh.Root}}
	targets := filepath.Join(e.XDG.Config, "hub", "targets")
	if err := os.MkdirAll(targets, 0o755); err != nil {
		t.Fatal(err)
	}
	ds, _ := confighub.LoadDescriptors(e)
	for i := range ds {
		if ds[i].Tool == "claude" {
			ds[i].Bases["state"] = stateParent
			ds[i].Bases["data"] = e.XDG.Data
		}
	}
	got := confighub.HistoryBases(e, ds)
	for _, bad := range []string{cfgParent, stateParent, e.XDG.Data, fh.Home, fh.Root} {
		if slices.Contains(got, bad) {
			t.Errorf("%s listed: %v", bad, got)
		}
	}
	if !slices.Contains(got, fh.path(".claude")) {
		t.Errorf("claude base missing: %v", got)
	}
}

// Review fix 11: the lock directory is made once, not on every poll: a
// directory removed during the wait is not recreated by the poller.
func TestWriterLockMakesDirOnce(t *testing.T) {
	e, _ := newFakeHome(t)
	p := confighub.LockPath(e.XDG)
	release := holdLockChild(t, p)
	done := make(chan error, 1)
	go func() { _, err := confighub.WriterLock(e.XDG, 600*time.Millisecond)(); done <- err }()
	time.Sleep(150 * time.Millisecond)
	// Removed while still held, so the poller cannot take the lock in the
	// moment between the holder's exit and the removal.
	if err := os.RemoveAll(filepath.Dir(p)); err != nil {
		t.Fatal(err)
	}
	release()
	err := <-done
	if err == nil {
		t.Fatal("lock taken after its directory was removed")
	}
	if _, err := os.Stat(filepath.Dir(p)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock dir recreated while polling: %v", err)
	}
}
