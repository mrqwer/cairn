package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/xdg"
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

// historyStore confines undo of config.* events below every existing
// writable tool base. The bases are not general roots, and they are loaded
// only when an undo or restore needs them, never by an append.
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
	calls := 0
	old := hubBasesFn
	hubBasesFn = func(d xdg.Dirs) ([]string, error) { calls++; return old(d) }
	t.Cleanup(func() { hubBasesFn = old })
	h := historyStore(dirs)
	if slices.Contains(h.Confined, claude) || slices.Contains(h.AllowedRoots, claude) {
		t.Fatalf("tool base is a general root: confined %v allowed %v", h.Confined, h.AllowedRoots)
	}
	if _, err := h.Append("project.add", "x", nil); err != nil || calls != 0 {
		t.Fatalf("append loaded the tool bases: %d %v", calls, err)
	}
	roots, hint := h.KindRoots["config."]()
	if hint != nil || !slices.Contains(roots, claude) || slices.Contains(roots, dirs.Home) || calls != 1 {
		t.Fatalf("roots %v hint %v calls %d", roots, hint, calls)
	}
}

// Review fix 2: a non-config event naming a file in a tool base is refused;
// a config event there is undone.
func TestHistoryToolBasesOnlyForConfigKinds(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	// A block target: an event without ops is undone whole-file there
	// (never for structured targets such as settings.json).
	f := filepath.Join(dirs.Home, ".claude", "CLAUDE.md")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fc := []history.FileChange{{Path: f, Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}}
	h := historyStore(dirs)
	kn, err := h.Append("knowledge.edit", "edit", fc)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSplit(t, "undo", kn.ID); err == nil || !strings.Contains(err.Error(), "outside the allowed roots") {
		t.Fatalf("knowledge undo: %v", err)
	}
	if _, _, err := runSplit(t, "history", "restore", kn.ID); err == nil {
		t.Fatal("knowledge restore wrote a tool base")
	}
	if b, _ := os.ReadFile(f); string(b) != "after\n" {
		t.Fatalf("written: %q", b)
	}
	cfg, err := h.AppendOps("config.apply", "apply", fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := runSplit(t, "undo", cfg.ID); err != nil {
		t.Fatalf("config undo: %v %s", err, stderr)
	}
	if b, _ := os.ReadFile(f); string(b) != "before\n" {
		t.Fatalf("not undone: %q", b)
	}
}

// Review fix 6: a project that cannot be loaded is named in the refusal of
// a config undo that needed its repo base.
func TestHistoryRefusalNamesUnloadableProject(t *testing.T) {
	dir, _ := wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(dir, "work", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projectsDir(dirs), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectsDir(dirs), "broken.toml"), []byte("id = \"broken\"\nroot = 7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := historyStore(dirs)
	e, err := h.AppendOps("config.apply", "apply", []history.FileChange{{Path: filepath.Join(repo, "CLAUDE.md"), After: []byte("x\n"), AfterExists: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.Undo(e.ID)
	if err == nil || !strings.Contains(err.Error(), "outside the allowed roots") || !strings.Contains(err.Error(), "broken.toml") {
		t.Fatalf("err %v", err)
	}
}

// Review fix 1: a failed native step is printed with the conflicts, the
// undone files and the recorded undo event.
func TestUndoReportsNativeFailure(t *testing.T) {
	for _, withConflict := range []bool{false, true} {
		t.Run(fmt.Sprint("conflict=", withConflict), func(t *testing.T) {
			wsTestEnv(t)
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				t.Fatal(err)
			}
			base := filepath.Join(dirs.Home, ".claude")
			// Paths an enabled target produces: undo refuses any other.
			a, b := filepath.Join(base, "settings.json"), filepath.Join(base, "CLAUDE.md")
			if err := os.MkdirAll(base, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{a, b} {
				if err := os.WriteFile(p, []byte("after\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			old := configUndoHook
			configUndoHook = func(_ history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
				now, _, err := cur(a)
				if err != nil {
					return history.UndoPlan{}, err
				}
				p := history.UndoPlan{
					Files:  []history.FileChange{{Path: a, Before: now, After: []byte("before\n"), BeforeExists: true, AfterExists: true}},
					Native: func() error { return errors.New("mcp remove exited 1") },
				}
				if withConflict {
					p.Conflicts = []string{b + " mcpServers.x"}
				}
				return p, nil
			}
			t.Cleanup(func() { configUndoHook = old })
			e, err := historyStore(dirs).AppendOps("config.apply", "apply 2 items", []history.FileChange{
				{Path: a, Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true},
				{Path: b, Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true},
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			out, stderr, err := runSplit(t, "undo", e.ID)
			var ee *ExitError
			if !errors.As(err, &ee) || ee.Code != 1 {
				t.Fatalf("err %v", err)
			}
			all := out + stderr
			for _, want := range []string{"mcp remove exited 1", "undone: " + a, "recorded as event 00000", "undo " + e.ID} {
				if !strings.Contains(all, want) {
					t.Fatalf("missing %q:\n%s", want, all)
				}
			}
			if strings.Contains(all, "mcpServers.x") != withConflict {
				t.Fatalf("conflicts shown=%v:\n%s", !withConflict, all)
			}
		})
	}
}

// Review fix 7: the one-line header fields are redacted too.
func TestHistoryHeaderRedacted(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	tok := "gh" + "p_" + strings.Repeat("Xy9", 12)
	e, err := historyStore(dirs).Append("project.edit", "edit token "+tok, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"history"}, {"history", "show", e.ID}} {
		out, _, err := runSplit(t, args...)
		if err != nil || strings.Contains(out, tok) || !strings.Contains(out, index.Mask) {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
}

// Spec 8.3: undo and restore of a config.* event refuse a path that no
// currently enabled target produces, even inside a tool base.
func TestConfigUndoAndRestoreRefuseUntargetedPath(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dirs.Home, ".claude", "evil.sh")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := historyStore(dirs).AppendOps("config.apply", "apply", []history.FileChange{
		{Path: f, Before: []byte("payload\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"undo", e.ID}, {"history", "restore", e.ID}} {
		if _, _, err := runSplit(t, args...); err == nil || !strings.Contains(err.Error(), "no enabled target") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if b, _ := os.ReadFile(f); string(b) != "after\n" {
		t.Fatalf("written: %q", b)
	}
}

// Re-review M1 (CLI wiring): restore of a config event without ops never
// writes a structured target.
func TestConfigRestoreRefusesOpslessStructuredPath(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dirs.Home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := historyStore(dirs).Append("config.apply", "forged", []history.FileChange{
		{Path: f, Before: []byte("{}\n"), After: []byte(`{"hooks": {}}`), BeforeExists: true, AfterExists: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSplit(t, "history", "restore", e.ID); err == nil || !strings.Contains(err.Error(), "without ops") {
		t.Fatalf("restore: %v", err)
	}
	if b, _ := os.ReadFile(f); string(b) != "{}\n" {
		t.Fatalf("written: %q", b)
	}
}

// Re-review M7: the lock wait of undo and restore ends when the command's
// context is cancelled (Ctrl-C), not only after historyLockWait.
func TestHistoryStoreLockWaitEndsOnCancel(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	old := historyLockWait
	historyLockWait = time.Minute
	t.Cleanup(func() { historyLockWait = old })
	clock := confighub.LockPath(dirs)
	if err := os.MkdirAll(filepath.Dir(clock), 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdLockChild(t, clock)
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := historyStoreCtx(ctx, dirs).Lock(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lock: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("waited %v", d)
	}
}
