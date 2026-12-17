package agents_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents"
	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/testtool"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

// syncBuf is a goroutine-safe output buffer.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type paneFixture struct {
	store   conv.Store
	tool    string
	log     string
	env     agents.PaneEnv
	out     *syncBuf
	closed  atomic.Int32
	archive atomic.Int32
}

func newPaneFixture(t *testing.T, exit int, keys string) *paneFixture {
	t.Helper()
	dir := t.TempDir()
	f := &paneFixture{store: conv.Store{Dir: "/state/agents", Root: fsx.Root{Dir: dir}}, out: &syncBuf{}}
	f.tool = testtool.Write(t, dir, testtool.Spec{Name: "fake", ExitCode: exit})
	f.log = filepath.Join(dir, "fake.log")
	a := adapter.Adapter{Name: "fake",
		Capabilities: adapter.Capabilities{PreassignID: true, ResumeByID: true, Hooks: "none"},
		Commands: map[string][]string{
			"start":  {f.tool, "start", "{id}", "--name", "{name}"},
			"resume": {f.tool, "resume", "{native_id}"},
		},
		Env: adapter.Env{Set: map[string]string{"FAKE_SET": "1"}}}
	f.env = agents.PaneEnv{
		Store:    f.store,
		Adapter:  func(name string) (adapter.Adapter, bool) { return a, name == "fake" },
		Attached: func(context.Context) (bool, error) { return true, nil },
		Run: func(_ context.Context, argv, env []string, dir string) (int, error) {
			c := exec.Command(argv[0], argv[1:]...)
			c.Env, c.Dir = env, dir
			err := c.Run()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return ee.ExitCode(), nil
			}
			return 0, err
		},
		Keys:    strings.NewReader(keys),
		Out:     f.out,
		Poll:    5 * time.Millisecond,
		Close:   func(conv.Conversation) error { f.closed.Add(1); return nil },
		Archive: func(conv.Conversation) error { f.archive.Add(1); return nil },
	}
	return f
}

func (f *paneFixture) put(t *testing.T, c conv.Conversation) {
	t.Helper()
	if c.Tool == "" {
		c.Tool = "fake"
	}
	if err := f.store.Put(c); err != nil {
		t.Fatal(err)
	}
}

func (f *paneFixture) argvs(t *testing.T) [][]string {
	t.Helper()
	b, err := os.ReadFile(f.log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	var cur []string
	in := false
	for _, l := range strings.Split(string(b), "\n") {
		switch {
		case l == "ARGV:":
			in, cur = true, nil
		case l == "ENV:":
			in = false
			out = append(out, cur)
		case in:
			cur = append(cur, strings.TrimPrefix(l, "  "))
		}
	}
	return out
}

func TestPaneLazyDoesNotStartDetached(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "lazy one", State: conv.StateStarting})
	var polls atomic.Int32
	f.env.Attached = func(context.Context) (bool, error) { polls.Add(1); return false, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_ = agents.RunPane(ctx, f.env, "C1")
	if got := f.argvs(t); len(got) != 0 {
		t.Fatalf("tool started while detached: %v", got)
	}
	if polls.Load() < 3 {
		t.Fatalf("attach polled %d times", polls.Load())
	}
	if !strings.Contains(f.out.String(), "lazy one") {
		t.Fatalf("pane does not show the name:\n%s", f.out.String())
	}
}

func TestPaneStartsOnAttach(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "fix login", State: conv.StateStarting})
	var n atomic.Int32
	f.env.Attached = func(context.Context) (bool, error) { return n.Add(1) > 3, nil }
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	got := f.argvs(t)
	if len(got) != 1 || strings.Join(got[0], " ") != "start "+uuid+" --name fix login" {
		t.Fatalf("argv %q", got)
	}
	if n.Load() < 4 {
		t.Fatalf("started before attach (polls %d)", n.Load())
	}
	c, _, _ := f.store.Get("C1")
	if len(c.LaunchArgv) == 0 || c.State != conv.StateStopped || c.StateSource != conv.SourceObserved {
		t.Fatalf("record %+v", c)
	}
	if f.closed.Load() != 1 {
		t.Fatal("x did not close")
	}
	b, _ := os.ReadFile(f.log)
	if !strings.Contains(string(b), "FAKE_SET=1") || !strings.Contains(string(b), "CAIRN_CONVERSATION=C1") || !strings.Contains(string(b), "CAIRN_NO_SWITCH=1") {
		t.Fatalf("env not applied:\n%s", b)
	}
}

func TestPaneStartRequestSkipsWait(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateStarting})
	f.env.Attached = func(context.Context) (bool, error) { return false, nil }
	if err := agents.RequestStart(f.store, "C1"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := agents.RunPane(ctx, f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if len(f.argvs(t)) != 1 {
		t.Fatal("start request ignored")
	}
}

func TestPaneUsesResumeWhenNativeKnown(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateIdle,
		LaunchArgv: []string{"fake", "start"}})
	f.env.Now = true
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	got := f.argvs(t)
	if len(got) != 1 || strings.Join(got[0], " ") != "resume "+uuid {
		t.Fatalf("argv %q", got)
	}
}

func TestPaneRefusesSecondResume(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "busy", State: conv.StateIdle, LaunchArgv: []string{"x"}})
	rel, err := f.store.AcquireLock("fake", uuid)
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	f.env.Now = true
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if got := f.argvs(t); len(got) != 0 {
		t.Fatalf("tool started although the conversation is locked: %v", got)
	}
	if out := f.out.String(); !strings.Contains(out, "pid "+strconv.Itoa(os.Getpid())) {
		t.Fatalf("message does not name the holder:\n%s", out)
	}
}

func TestPaneConcurrentResumeStartsOnce(t *testing.T) {
	f := newPaneFixture(t, 0, "")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateIdle, LaunchArgv: []string{"x"}})
	// The fake tool sleeps so both panes overlap.
	slow := filepath.Join(filepath.Dir(f.tool), "slow")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nsleep 0.3\nexec "+f.tool+" \"$@\"\n"), 0o755); err != nil { //nolint:gosec // test tool
		t.Fatal(err)
	}
	f.env.Now = true
	base := f.env.Adapter
	f.env.Adapter = func(n string) (adapter.Adapter, bool) {
		a, ok := base(n)
		a.Commands = map[string][]string{"start": {slow, "start", "{id}"}, "resume": {slow, "resume", "{native_id}"}}
		return a, ok
	}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env := f.env
			env.Keys = strings.NewReader("x")
			_ = agents.RunPane(context.Background(), env, "C1")
		}()
	}
	wg.Wait()
	if got := f.argvs(t); len(got) != 1 {
		t.Fatalf("tool started %d times: %v", len(got), got)
	}
}

func TestPaneExitShowsMenu(t *testing.T) {
	f := newPaneFixture(t, 3, "?ra")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "menu", State: conv.StateStarting})
	f.env.Now = true
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	for _, want := range []string{"exited (status 3)", "r resume", "x close", "a archive"} {
		if !strings.Contains(out, want) {
			t.Fatalf("menu lacks %q:\n%s", want, out)
		}
	}
	got := f.argvs(t)
	if len(got) != 2 || got[0][0] != "start" || got[1][0] != "resume" {
		t.Fatalf("r should resume: %q", got)
	}
	if f.archive.Load() != 1 || f.closed.Load() != 0 {
		t.Fatalf("archive=%d close=%d", f.archive.Load(), f.closed.Load())
	}
	c, _, _ := f.store.Get("C1")
	if c.State != conv.StateFailed {
		t.Fatalf("state %q", c.State)
	}
}

func TestPaneEOFLeavesQuietly(t *testing.T) {
	f := newPaneFixture(t, 0, "")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateStarting})
	f.env.Now = true
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if f.closed.Load() != 0 || f.archive.Load() != 0 {
		t.Fatal("EOF must not unbind")
	}
}

func TestPaneUnknownConversation(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	if err := agents.RunPane(context.Background(), f.env, "NOPE"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "NOPE") || len(f.argvs(t)) != 0 {
		t.Fatalf("out:\n%s", f.out.String())
	}
}

func TestPaneDiscoversNativeID(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	home := t.TempDir()
	cwd := t.TempDir()
	tool := filepath.Join(t.TempDir(), "disco")
	script := "#!/bin/sh\nd=" + home + "/sessions/day\nmkdir -p \"$d\"\nprintf '{\"cwd\":\"%s\"}\\n' \"$PWD\" > \"$d/rollout-x-" + uuid + ".jsonl\"\nsleep 1.2\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil { //nolint:gosec // test tool
		t.Fatal(err)
	}
	a := dirDiffAdapter()
	a.Commands["start"] = []string{tool}
	f.env.Adapter = func(string) (adapter.Adapter, bool) { return a, true }
	f.env.Root, f.env.Home, f.env.Now = fsx.Root{Dir: "/"}, home, true
	f.put(t, conv.Conversation{ID: "C1", Name: "d", Cwd: cwd, State: conv.StateStarting})
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	c, _, _ := f.store.Get("C1")
	if c.NativeID != uuid {
		t.Fatalf("native id %q\n%s", c.NativeID, f.out.String())
	}
}

func TestStaleStartRequestIgnored(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateStarting})
	if err := agents.RequestStart(f.store, "C1"); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Minute)
	p := filepath.Join(f.store.Root.Dir, f.store.Dir, "start", "C1")
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	f.env.Attached = func(context.Context) (bool, error) { return false, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_ = agents.RunPane(ctx, f.env, "C1")
	if len(f.argvs(t)) != 0 {
		t.Fatal("stale start request started the tool")
	}
}

// Review I1: one lock per conversation id always, plus the native id once
// known; either held means in use.
func TestConvLocksCoverCairnAndNativeIDs(t *testing.T) {
	f := newPaneFixture(t, 0, "")
	c := conv.Conversation{ID: "C1", Tool: "fake"}
	rel, err := agents.AcquireConvLocks(f.store, c)
	if err != nil {
		t.Fatal(err)
	}
	c.NativeID = uuid
	if _, err := agents.AcquireConvLocks(f.store, c); err == nil {
		t.Fatal("cairn-id lock ignored once the native id is known")
	}
	rel()
	other := conv.Conversation{ID: "C2", Tool: "fake", NativeID: uuid}
	rel2, err := agents.AcquireConvLocks(f.store, other)
	if err != nil {
		t.Fatal(err)
	}
	defer rel2()
	if _, err := agents.AcquireConvLocks(f.store, c); err == nil {
		t.Fatal("two records of one native conversation both locked")
	}
}

// discoveryTool writes a session file for its cwd, then sleeps.
func discoveryTool(t *testing.T, home string, sleep string) string {
	t.Helper()
	tool := filepath.Join(t.TempDir(), "disco")
	script := "#!/bin/sh\nd=" + home + "/sessions/day\nmkdir -p \"$d\"\nprintf '{\"cwd\":\"%s\"}\\n' \"$PWD\" > \"$d/rollout-x-" + uuid + ".jsonl\"\nsleep " + sleep + "\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil { //nolint:gosec // test tool
		t.Fatal(err)
	}
	return tool
}

func discoveryFixture(t *testing.T, sleep string) (*paneFixture, string) {
	t.Helper()
	f := newPaneFixture(t, 0, "x")
	home := t.TempDir()
	a := dirDiffAdapter()
	a.Commands["start"] = []string{discoveryTool(t, home, sleep)}
	f.env.Adapter = func(string) (adapter.Adapter, bool) { return a, true }
	f.env.Root, f.env.Home, f.env.Now = fsx.Root{Dir: "/"}, home, true
	f.put(t, conv.Conversation{ID: "C1", Name: "d", Cwd: t.TempDir(), State: conv.StateStarting})
	return f, home
}

// Review I4: a tool that exits before the first poll is still identified.
func TestPaneFinalDiscoveryAfterExit(t *testing.T) {
	f, _ := discoveryFixture(t, "0")
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := f.store.Get("C1"); c.NativeID != uuid {
		t.Fatalf("native id %q\n%s", c.NativeID, f.out.String())
	}
}

// Review I1: once discovery finds the id, the native lock is held too.
func TestPaneTakesNativeLockAfterDiscovery(t *testing.T) {
	f, _ := discoveryFixture(t, "2")
	done := make(chan error, 1)
	go func() { done <- agents.RunPane(context.Background(), f.env, "C1") }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, _, _ := f.store.Get("C1")
		if c.NativeID == uuid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not discovered")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// the lock follows the recorded id: poll for it (a loaded CI runner
	// takes more than a fixed pause), within the tool's 2 s run
	for held := false; !held; time.Sleep(20 * time.Millisecond) {
		rel, err := f.store.AcquireLock("fake", uuid)
		if held = err != nil; !held {
			rel()
			if time.Now().After(deadline) {
				t.Fatal("native id lock not held while the tool runs")
			}
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Review M2: waiting for another launch's discovery honours ctx and says so.
func TestPaneDiscoveryLockWaitHonoursCtx(t *testing.T) {
	f, _ := discoveryFixture(t, "0")
	c, _, _ := f.store.Get("C1")
	rel, err := f.store.AcquireLock("discover", agents.DiscoverLockKey(c.Cwd))
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_ = agents.RunPane(ctx, f.env, "C1")
	if time.Since(start) > 3*time.Second {
		t.Fatalf("waited %v despite ctx", time.Since(start))
	}
	if !strings.Contains(f.out.String(), "waiting") {
		t.Fatalf("no waiting message:\n%s", f.out.String())
	}
}

// Review I5: a launched conversation whose transcript does not exist is
// started again with the same id; with a transcript it is resumed.
func TestPaneResumesOnlyWithTranscript(t *testing.T) {
	home := t.TempDir()
	for _, withTranscript := range []bool{false, true} {
		f := newPaneFixture(t, 0, "x")
		base := f.env.Adapter
		f.env.Adapter = func(n string) (adapter.Adapter, bool) {
			a, ok := base(n)
			a.History = adapter.History{Locator: "~/tr/{native_id}.jsonl", Parser: "x@1"}
			return a, ok
		}
		f.env.Root, f.env.Home, f.env.Now = fsx.Root{Dir: "/"}, home, true
		_ = os.RemoveAll(filepath.Join(home, "tr"))
		if withTranscript {
			_ = os.MkdirAll(filepath.Join(home, "tr"), 0o700)
			_ = os.WriteFile(filepath.Join(home, "tr", uuid+".jsonl"), []byte("{}\n"), 0o600)
		}
		f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateStopped, LaunchArgv: []string{"x"}})
		if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
			t.Fatal(err)
		}
		got := f.argvs(t)
		want := "start"
		if withTranscript {
			want = "resume"
		}
		if len(got) != 1 || got[0][0] != want || got[0][1] != uuid {
			t.Fatalf("transcript=%v: argv %q", withTranscript, got)
		}
	}
}

// Review M6: a missing working directory is reported, not silently replaced.
func TestPaneWarnsMissingCwd(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.env.Now = true
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", Cwd: "/nonexistent/dir", State: conv.StateStarting})
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "/nonexistent/dir") {
		t.Fatalf("no note:\n%s", f.out.String())
	}
}

func TestPaneInjectsHookArgs(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateStarting})
	var gotID string
	f.env.Hooks = func(_ adapter.Adapter, c conv.Conversation) ([]string, error) {
		gotID = c.ID
		return []string{"--settings", "/h/C1.json"}, nil
	}
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	got := f.argvs(t)
	if gotID != "C1" || len(got) != 1 || strings.Join(got[0], " ") != "--settings /h/C1.json start "+uuid+" --name n" {
		t.Fatalf("argv %q (hooks for %q)", got, gotID)
	}
	c, _, _ := f.store.Get("C1")
	if len(c.LaunchArgv) < 3 || c.LaunchArgv[1] != "--settings" {
		t.Fatalf("launch argv %q", c.LaunchArgv)
	}
}

// TestPaneHookFailureDegradesToObserved: a hook that cannot be set up never
// keeps the tool from starting; the state is then observed.
func TestPaneHookFailureDegradesToObserved(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateStarting})
	f.env.Hooks = func(adapter.Adapter, conv.Conversation) ([]string, error) { return nil, errors.New("disk full") }
	var during conv.Conversation
	run := f.env.Run
	f.env.Run = func(ctx context.Context, argv, env []string, dir string) (int, error) {
		during, _, _ = f.store.Get("C1")
		return run(ctx, argv, env, dir)
	}
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if got := f.argvs(t); len(got) != 1 || strings.Join(got[0], " ") != "start "+uuid+" --name n" {
		t.Fatalf("argv %q", got)
	}
	if !strings.Contains(f.out.String(), "disk full") {
		t.Fatalf("no note:\n%s", f.out.String())
	}
	if during.StateSource != conv.SourceObserved {
		t.Fatalf("state source while running: %+v", during)
	}
}

// TestPaneLaunchResetsLiveState: a state left by a crash (working, from a
// hook) is reset to starting/observed by the next launch.
func TestPaneLaunchResetsLiveState(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateWaiting, StateSource: conv.SourceHook,
		WaitingReason: "old", LaunchArgv: []string{"x"}})
	var during conv.Conversation
	f.env.Run = func(context.Context, []string, []string, string) (int, error) {
		during, _, _ = f.store.Get("C1")
		return 0, nil
	}
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if during.State != conv.StateStarting || during.StateSource != conv.SourceObserved || during.WaitingReason != "" {
		t.Fatalf("while running: %+v", during)
	}
}

func TestPaneObservesIdleTool(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateStarting})
	quietSince := time.Now().Add(-time.Hour)
	f.env.Activity = func() (time.Time, error) { return quietSince, nil }
	f.env.ObservePoll = 5 * time.Millisecond
	var sawIdle bool
	f.env.Run = func(context.Context, []string, []string, string) (int, error) {
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if c, _, _ := f.store.Get("C1"); c.State == conv.StateIdle && c.StateSource == conv.SourceObserved {
				sawIdle = true
				break
			}
		}
		return 2, nil
	}
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if !sawIdle {
		t.Fatal("quiet tool never observed idle")
	}
	if c, _, _ := f.store.Get("C1"); c.State != conv.StateFailed || c.StateSource != conv.SourceObserved {
		t.Fatalf("after exit: %+v", c)
	}
}

// TestPaneObserveLeavesHookStateAlone: once hooks report, observation does
// not override them, and an unchanged observation writes no record.
func TestPaneObserveLeavesHookStateAlone(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateStarting})
	f.env.Activity = func() (time.Time, error) { return time.Now().Add(-time.Hour), nil }
	f.env.ObservePoll = 5 * time.Millisecond
	var c conv.Conversation
	data := filepath.Join(f.store.Root.Dir, "state/agents/conversations.jsonl")
	var before, after []byte
	f.env.Run = func(context.Context, []string, []string, string) (int, error) {
		_, _ = f.store.Update("C1", func(r *conv.Conversation) error {
			r.State, r.StateSource = conv.StateWaiting, conv.SourceHook
			return nil
		})
		before, _ = os.ReadFile(data)
		time.Sleep(100 * time.Millisecond)
		after, _ = os.ReadFile(data)
		c, _, _ = f.store.Get("C1")
		return 0, nil
	}
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if c.State != conv.StateWaiting || c.StateSource != conv.SourceHook {
		t.Fatalf("observation overrode hooks: %+v", c)
	}
	if string(before) != string(after) {
		t.Fatal("an unchanged observation wrote a record")
	}
}

// TestPaneObserveRevivesIdleWhenHooksNeverSayWorking: a tool whose hooks
// only report idle (codex notify) is moved from a hook idle back to working
// by fresh output; a tool with a working hook is not.
func TestPaneObserveRevivesIdleWhenHooksNeverSayWorking(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hooks adapter.HookConfig
		mode  string
		want  string
	}{
		{"idle-only hook", adapter.HookConfig{Flag: "-c", Key: "notify", Kind: "idle"}, "config-override", conv.StateWorking},
		{"working hook", adapter.HookConfig{Flag: "--settings", Format: adapter.HookFormatClaudeSettings,
			Events: map[string]string{"UserPromptSubmit": "working", "Stop": "idle"}}, "settings-file", conv.StateIdle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPaneFixture(t, 0, "x")
			a, _ := f.env.Adapter("fake")
			a.Capabilities.Hooks, a.Hooks = tc.mode, tc.hooks
			f.env.Adapter = func(name string) (adapter.Adapter, bool) { return a, name == "fake" }
			f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateStarting})
			var fresh atomic.Bool
			f.env.Activity = func() (time.Time, error) {
				if fresh.Load() {
					return time.Now(), nil
				}
				return time.Now().Add(-time.Hour), nil
			}
			f.env.ObservePoll = 5 * time.Millisecond
			var got conv.Conversation
			f.env.Run = func(context.Context, []string, []string, string) (int, error) {
				time.Sleep(30 * time.Millisecond)
				_, _ = f.store.Update("C1", func(r *conv.Conversation) error {
					r.State, r.StateSource = conv.StateIdle, conv.SourceHook
					return nil
				})
				fresh.Store(true)
				time.Sleep(100 * time.Millisecond)
				got, _, _ = f.store.Get("C1")
				return 0, nil
			}
			if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
				t.Fatal(err)
			}
			if got.State != tc.want {
				t.Fatalf("state %q want %q (%+v)", got.State, tc.want, got)
			}
		})
	}
}

// agyTool fakes agy: a brain transcript that names no directory, and the
// last-conversations cache mapping $PWD to the new conversation.
func agyTool(t *testing.T, home, sleep string) string {
	t.Helper()
	tool := filepath.Join(t.TempDir(), "agy")
	ag := home + "/.gemini/antigravity-cli"
	script := "#!/bin/sh\nd=" + ag + "/brain/" + uuid + "/.system_generated/logs\nmkdir -p \"$d\" " + ag + "/cache\n" +
		"echo '{\"step_index\":0,\"type\":\"USER_INPUT\",\"created_at\":\"2026-10-01T09:00:00Z\"}' > \"$d/transcript.jsonl\"\n" +
		"printf '{\"/elsewhere\":\"11111111-1111-4111-8111-111111111111\",\"%s\":\"" + uuid + "\"}' \"$PWD\" > " + ag + "/cache/last_conversations.json\n" +
		"sleep " + sleep + "\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil { //nolint:gosec // test tool
		t.Fatal(err)
	}
	return tool
}

// agy's id is read from its last-conversations cache for the launch's
// directory, well before the discovery window ends.
func TestPaneDiscoversAgyFromLastConversations(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	home := t.TempDir()
	a := builtin(t, "agy")
	a.Commands["start"] = []string{agyTool(t, home, "0.8")}
	f.env.Adapter = func(string) (adapter.Adapter, bool) { return a, true }
	f.env.Root, f.env.Home, f.env.Now = fsx.Root{Dir: "/"}, home, true
	f.put(t, conv.Conversation{ID: "C1", Tool: "agy", Name: "d", Cwd: t.TempDir(), State: conv.StateStarting})
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := f.store.Get("C1"); c.NativeID != uuid {
		t.Fatalf("native id %q\n%s", c.NativeID, f.out.String())
	}
}

// Two launches in one directory (one through a symlink) with an agy that
// writes its cache late: the second waits for the first to be identified
// (the lock is on the resolved directory), and each gets its own id.
func TestPaneConcurrentAgyLaunchesOneDir(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	home := t.TempDir()
	cwd := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(cwd, link); err != nil {
		t.Fatal(err)
	}
	const other = "22222222-2222-4222-8222-222222222222"
	cache := home + "/.gemini/antigravity-cli/cache"
	tool := filepath.Join(t.TempDir(), "agy")
	script := "#!/bin/sh\nmkdir -p " + cache + "\ncase \"$CAIRN_CONVERSATION\" in C1) id=" + uuid + ";; *) id=" + other + ";; esac\n" +
		"sleep 0.6\nprintf '{\"" + cwd + "\":\"%s\"}' \"$id\" > " + cache + "/last_conversations.json\nsleep 0.4\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil { //nolint:gosec // test tool
		t.Fatal(err)
	}
	a := builtin(t, "agy")
	a.Commands["start"] = []string{tool}
	f.env.Adapter = func(string) (adapter.Adapter, bool) { return a, true }
	f.env.Root, f.env.Home, f.env.Now = fsx.Root{Dir: "/"}, home, true
	f.put(t, conv.Conversation{ID: "C1", Tool: "agy", Name: "a", Cwd: cwd, State: conv.StateStarting})
	f.put(t, conv.Conversation{ID: "C2", Tool: "agy", Name: "b", Cwd: link, State: conv.StateStarting})
	var wg sync.WaitGroup
	for i, id := range []string{"C1", "C2"} {
		if i == 1 {
			time.Sleep(150 * time.Millisecond)
		}
		env := f.env
		env.Keys = strings.NewReader("x")
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := agents.RunPane(context.Background(), env, id); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	c1, _, _ := f.store.Get("C1")
	c2, _, _ := f.store.Get("C2")
	if c1.NativeID != uuid || c2.NativeID != other {
		t.Fatalf("ids %q %q\n%s", c1.NativeID, c2.NativeID, f.out.String())
	}
}

// A forked conversation runs the tool's fork command on its first launch
// and resumes its own id afterwards.
func TestPaneFirstLaunchOfForkRunsFork(t *testing.T) {
	f := newPaneFixture(t, 0, "rx")
	base, _ := f.env.Adapter("fake")
	base.Capabilities.Fork = true
	base.Commands["fork"] = []string{f.tool, "fork", "{id}", "--to", "{new_id}"}
	f.env.Adapter = func(name string) (adapter.Adapter, bool) { return base, name == "fake" }
	f.put(t, conv.Conversation{ID: "C2", NativeID: uuid, Name: "fork", State: conv.StateStarting,
		ForkedFrom: "C1", ForkedFromNative: parentUUID})
	f.env.Now = true
	if err := agents.RunPane(context.Background(), f.env, "C2"); err != nil {
		t.Fatal(err)
	}
	got := f.argvs(t)
	if len(got) != 2 || strings.Join(got[0], " ") != "fork "+parentUUID+" --to "+uuid || strings.Join(got[1], " ") != "resume "+uuid {
		t.Fatalf("argv %q", got)
	}
}

// forkDiscoveryFixture: a tool that assigns its own ids (found by dir-diff
// under <root>/sessions) and forks natively, like codex.
func forkDiscoveryFixture(t *testing.T, keys string) (*paneFixture, string, string) {
	t.Helper()
	f := newPaneFixture(t, 0, keys)
	a, _ := f.env.Adapter("fake")
	a.Capabilities = adapter.Capabilities{ResumeByID: true, Fork: true, Hooks: "none", Discovery: "dir-diff"}
	a.Commands["fork"] = []string{f.tool, "fork", "{id}"}
	a.History = adapter.History{Locator: "/sessions/rollout-{native_id}.jsonl"}
	f.env.Adapter = func(name string) (adapter.Adapter, bool) { return a, name == "fake" }
	f.env.Root = f.store.Root
	f.env.Now = true
	cwd := t.TempDir()
	return f, cwd, f.store.Root.Path("/sessions")
}

const forkUUID = "5e2a7c9d-1b3f-4e6a-8c0d-9f1e2b3a4c5d"

// Review 5: a fork whose new id was not found is marked pending; it is
// never forked a second time.
func TestPaneForkUndiscoveredIsPending(t *testing.T) {
	f, cwd, _ := forkDiscoveryFixture(t, "rx")
	f.put(t, conv.Conversation{ID: "C2", Name: "fork", Cwd: cwd, State: conv.StateStarting,
		ForkedFrom: "C1", ForkedFromNative: parentUUID})
	if err := agents.RunPane(context.Background(), f.env, "C2"); err != nil {
		t.Fatal(err)
	}
	got := f.argvs(t)
	if len(got) != 1 || got[0][0] != "fork" {
		t.Fatalf("argv %q: the fork must run exactly once", got)
	}
	c, _, _ := f.store.Get("C2")
	if c.ForkPendingSince == nil || c.NativeID != "" {
		t.Fatalf("record %+v", c)
	}
	if out := f.out.String(); !strings.Contains(out, "fork created but id unknown") || !strings.Contains(out, "cairn agent import") {
		t.Fatalf("out:\n%s", out)
	}
}

// Review 5: on relaunch a pending fork retries discovery and resumes the
// id it finds.
func TestPaneForkPendingRetriesDiscovery(t *testing.T) {
	f, cwd, sessions := forkDiscoveryFixture(t, "x")
	since := time.Now().Add(-time.Minute)
	f.put(t, conv.Conversation{ID: "C2", Name: "fork", Cwd: cwd, State: conv.StateStopped,
		ForkedFrom: "C1", ForkedFromNative: parentUUID, ForkPendingSince: &since, LaunchArgv: []string{"fork"}})
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessions, "rollout-"+forkUUID+".jsonl"), []byte(`{"cwd":"`+cwd+`"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := agents.RunPane(context.Background(), f.env, "C2"); err != nil {
		t.Fatal(err)
	}
	got := f.argvs(t)
	if len(got) != 1 || strings.Join(got[0], " ") != "resume "+forkUUID {
		t.Fatalf("argv %q", got)
	}
	c, _, _ := f.store.Get("C2")
	if c.NativeID != forkUUID || c.ForkPendingSince != nil {
		t.Fatalf("record %+v", c)
	}
}

// TestPaneMissingToolOneLine: a tool that is not installed ends in one
// line naming it and the fix, not exec's message and a false status 0.
func TestPaneMissingToolOneLine(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	base := f.env.Adapter
	f.env.Adapter = func(n string) (adapter.Adapter, bool) {
		a, ok := base(n)
		a.Commands = map[string][]string{"start": {"cairn-no-such-tool", "start", "{id}"}, "resume": {"cairn-no-such-tool", "resume", "{native_id}"}}
		return a, ok
	}
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "gone", State: conv.StateStarting})
	f.env.Now = true
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	out := f.out.String()
	if !strings.Contains(out, "gone: cairn-no-such-tool is not installed or not on PATH; fix: install it, then r resumes (cairn doctor agents checks the tool)") {
		t.Fatalf("no clear line:\n%s", out)
	}
	if strings.Contains(out, "exec:") || strings.Contains(out, "status 0") {
		t.Fatalf("raw exec error or a false status:\n%s", out)
	}
	if c, _, _ := f.store.Get("C1"); c.State != conv.StateFailed {
		t.Fatalf("state %q", c.State)
	}
}
