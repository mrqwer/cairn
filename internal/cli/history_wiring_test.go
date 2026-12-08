package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/confighub"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/xdg"
)

// cairn undo must take the knowledge write lock and confine writes below
// the knowledge roots: the history store the CLI builds carries both.
func TestHistoryStoreTakesKnowledgeLockAndConfines(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	h := historyStore(dirs)
	if len(h.Confined) == 0 || h.Confined[0] != filepath.Join(dirs.Data, "knowledge") {
		t.Fatalf("confined %v", h.Confined)
	}
	if h.Lock == nil {
		t.Fatal("no writer lock")
	}
	release, err := h.Lock()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(knowledge.LockPath(dirs), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("knowledge lock not held by the history Lock: %v", err)
	}
	release()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("not released: %v", err)
	}
}

// Review Focus 4: a snapshot holding a literal token (the user's own, in a
// part of a tool file cairn does not own) stays byte-exact in the 0600
// history file, but cairn history show prints it masked.
func TestHistoryShowRedactsSnapshots(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	before := []byte("{\n  \"env\": {\"GITHUB_TOKEN\": \"" + tok + "\"}\n}\n")
	after := []byte("{\n  \"env\": {\"GITHUB_TOKEN\": \"" + tok + "\"},\n  \"model\": \"x\"\n}\n")
	h := historyStore(dirs)
	e, err := h.AppendOps("config.apply", "apply setting.claude.model", []history.FileChange{{
		Path: filepath.Join(dirs.Home, ".claude", "settings.json"), Before: before, After: after, BeforeExists: true, AfterExists: true,
	}}, json.RawMessage(`[{"key":"model"}]`))
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := runSplit(t, "history", "show", e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, tok) || strings.Contains(out, strings.Repeat("Ab1", 12)) || !strings.Contains(out, index.Mask) {
		t.Fatalf("show not redacted:\n%s", out)
	}
	if !strings.Contains(out, `"model": "x"`) {
		t.Fatalf("diff lost:\n%s", out)
	}
	got, err := h.Get(e.ID)
	if err != nil || !bytes.Equal(got.Files[0].Before, before) || !bytes.Equal(got.Files[0].After, after) {
		t.Fatalf("snapshot not byte-exact: %v", err)
	}
	st, err := os.Stat(h.Path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("history mode %v %v", st.Mode(), err)
	}
}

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

// lockFree reports whether nobody holds the flock at path.
func lockFree(t *testing.T, path string) bool {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Error(err)
		return false
	}
	defer func() { _ = f.Close() }()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return false
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	return true
}

// Undo and restore take the confighub lock, then the knowledge lock, and
// release in reverse: with the confighub lock held elsewhere undo waits,
// then fails busy, and the knowledge lock is never taken meanwhile.
func TestHistoryStoreLockOrder(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	old := historyLockWait
	historyLockWait = 400 * time.Millisecond
	t.Cleanup(func() { historyLockWait = old })
	h := historyStore(dirs)
	e, err := h.Append("project.add", "add project x", nil)
	if err != nil {
		t.Fatal(err)
	}
	klock, clock := knowledge.LockPath(dirs), confighub.LockPath(dirs)
	if err := os.MkdirAll(filepath.Dir(klock), 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdLockChild(t, clock)
	done := make(chan error, 1)
	start := time.Now()
	go func() { _, err := h.Undo(e.ID); done <- err }()
	var undoErr error
	for waiting := true; waiting; {
		select {
		case undoErr = <-done:
			waiting = false
		case <-time.After(20 * time.Millisecond):
			if !lockFree(t, klock) {
				t.Error("knowledge lock taken while the confighub lock is unavailable")
			}
		}
	}
	if !errors.Is(undoErr, confighub.ErrBusy) {
		t.Fatalf("undo: %v", undoErr)
	}
	if d := time.Since(start); d < 400*time.Millisecond {
		t.Fatalf("did not wait: %v", d)
	}
	_, stderr, err := runSplit(t, "undo", e.ID)
	if err == nil || !strings.Contains(err.Error()+stderr, "busy: another cairn config command is writing") {
		t.Fatalf("cli undo: %v %s", err, stderr)
	}
	release()

	// Knowledge busy: the confighub lock taken first is given back.
	krelease := holdLockChild(t, klock)
	if _, err := h.Lock(); !errors.Is(err, knowledge.ErrBusy) {
		t.Fatalf("lock: %v", err)
	}
	if !lockFree(t, clock) {
		t.Fatal("confighub lock kept after the knowledge lock failed")
	}
	krelease()

	rel, err := h.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if lockFree(t, clock) || lockFree(t, klock) {
		t.Fatal("both locks must be held")
	}
	rel()
	if !lockFree(t, clock) || !lockFree(t, klock) {
		t.Fatal("not released")
	}
}

// historyStore confines undo below every existing writable tool base.
func TestHistoryStoreConfinesToolBases(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(dirs.Home, ".claude")
	if err := os.MkdirAll(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	h := historyStore(dirs)
	if !slices.Contains(h.Confined, claude) || !slices.Contains(h.AllowedRoots, claude) {
		t.Fatalf("confined %v allowed %v", h.Confined, h.AllowedRoots)
	}
	if slices.Contains(h.AllowedRoots, dirs.Home) || slices.Contains(h.Confined, dirs.Home) {
		t.Fatal("home allowed")
	}
}
