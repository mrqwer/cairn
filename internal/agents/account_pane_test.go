package agents_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents"
	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
)

func TestPaneLaunchesOnRecordedAccount(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", Account: "work", State: conv.StateIdle, LaunchArgv: []string{"x"}})
	f.env.Now = true
	var asked string
	f.env.Account = func(_ adapter.Adapter, c conv.Conversation) ([]string, error) {
		asked = c.Account
		return []string{"FAKE_HOME=/accounts/fake/work"}, nil
	}
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(f.log)
	if asked != "work" || !strings.Contains(string(b), "FAKE_HOME=/accounts/fake/work") {
		t.Fatalf("account %q, env:\n%s", asked, b)
	}
}

func TestPaneAccountErrorDoesNotStart(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", Account: "gone", State: conv.StateIdle, LaunchArgv: []string{"x"}})
	f.env.Now = true
	f.env.Account = func(adapter.Adapter, conv.Conversation) ([]string, error) {
		return nil, errors.New("unknown account gone")
	}
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if len(f.argvs(t)) != 0 || !strings.Contains(f.out.String(), "unknown account gone") {
		t.Fatalf("started anyway: %v\n%s", f.argvs(t), f.out.String())
	}
}

// TestPaneSwitchResumesOnNewAccount: a switch request stops the running
// tool (its context ends), records the account and resumes the same native
// id on it at once; two runs never overlap.
func TestPaneSwitchResumesOnNewAccount(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateIdle, LaunchArgv: []string{"x"}})
	f.env.Now = true
	f.env.Account = func(_ adapter.Adapter, c conv.Conversation) ([]string, error) {
		if c.Account == "" {
			return nil, nil
		}
		return []string{"FAKE_HOME=/accounts/fake/" + c.Account}, nil
	}
	var mu sync.Mutex
	var runs [][]string
	var envs [][]string
	var live, maxLive atomic.Int32
	started := make(chan struct{}, 2)
	f.env.Run = func(ctx context.Context, argv, env []string, _ string) (int, error) {
		n := live.Add(1)
		defer live.Add(-1)
		if n > maxLive.Load() {
			maxLive.Store(n)
		}
		mu.Lock()
		runs = append(runs, argv)
		envs = append(envs, env)
		first := len(runs) == 1
		mu.Unlock()
		started <- struct{}{}
		if first {
			<-ctx.Done() // the tool runs until it is stopped
			return -1, nil
		}
		return 0, nil
	}
	done := make(chan error, 1)
	go func() { done <- agents.RunPane(context.Background(), f.env, "C1") }()
	<-started
	if err := agents.RequestSwitch(f.store, "C1", "work"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("pane did not switch:\n%s", f.out.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(runs) != 2 || maxLive.Load() != 1 {
		t.Fatalf("runs %q, at most %d at once", runs, maxLive.Load())
	}
	for i, argv := range runs {
		if strings.Join(argv[1:], " ") != "resume "+uuid {
			t.Fatalf("run %d: %q", i, argv)
		}
	}
	has := func(env []string, kv string) bool { return slices.Contains(env, kv) }
	if has(envs[0], "FAKE_HOME=/accounts/fake/work") || !has(envs[1], "FAKE_HOME=/accounts/fake/work") {
		t.Fatalf("env not switched:\n%v\n%v", envs[0], envs[1])
	}
	if c, _, _ := f.store.Get("C1"); c.Account != "work" {
		t.Fatalf("account not recorded: %+v", c)
	}
	if !strings.Contains(f.out.String(), "account work") {
		t.Fatalf("out:\n%s", f.out.String())
	}
}

// A switch to main records "" and runs without the variable.
func TestPaneSwitchRequestBeforeLaunchApplies(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", Account: "work", State: conv.StateIdle, LaunchArgv: []string{"x"}})
	f.env.Now = true
	if err := agents.RequestSwitch(f.store, "C1", "main"); err != nil {
		t.Fatal(err)
	}
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := f.store.Get("C1"); c.Account != "" || len(f.argvs(t)) != 1 {
		t.Fatalf("record %+v runs %v", c, f.argvs(t))
	}
}

// An inherited account variable never reaches a tool running on main.
func TestPaneMainUnsetsInheritedAccountVar(t *testing.T) {
	t.Setenv("FAKE_HOME", "/accounts/fake/work")
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", NativeID: uuid, Name: "n", State: conv.StateIdle, LaunchArgv: []string{"x"}})
	f.env.Now = true
	base, _ := f.env.Adapter("fake")
	base.Account = adapter.Account{Env: "FAKE_HOME", Base: "~/.fake", Private: []string{"auth"}, Login: []string{"x"}, LoggedIn: "auth"}
	f.env.Adapter = func(name string) (adapter.Adapter, bool) { return base, name == "fake" }
	f.env.Account = func(adapter.Adapter, conv.Conversation) ([]string, error) { return nil, nil }
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(f.log)
	if len(f.argvs(t)) != 1 || strings.Contains(string(b), "FAKE_HOME=") {
		t.Fatalf("main inherited the account variable:\n%s", b)
	}
}

// A running tool whose id is unknown is not stopped by a switch request:
// a relaunch could only start a new conversation.
func TestPaneSwitchWithoutNativeIDDoesNotStop(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	f.put(t, conv.Conversation{ID: "C1", Name: "n", State: conv.StateIdle})
	f.env.Now = true
	a, _ := f.env.Adapter("fake")
	a.Capabilities.PreassignID, a.Capabilities.Discovery = false, "none"
	a.Commands = map[string][]string{"start": {"fake-start"}, "resume": {"fake-resume", "{native_id}"}}
	f.env.Adapter = func(name string) (adapter.Adapter, bool) { return a, name == "fake" }
	ran := false
	f.env.Run = func(ctx context.Context, _, _ []string, _ string) (int, error) {
		ran = true
		if err := agents.RequestSwitch(f.store, "C1", "work"); err != nil {
			t.Error(err)
		}
		select {
		case <-ctx.Done():
			t.Error("the tool was stopped")
		case <-time.After(200 * time.Millisecond):
		}
		return 0, nil
	}
	if err := agents.RunPane(context.Background(), f.env, "C1"); err != nil {
		t.Fatal(err)
	}
	if !ran || !agents.CancelSwitch(f.store, "C1") {
		t.Fatalf("ran %v, or the request was taken:\n%s", ran, f.out.String())
	}
}

func TestCancelSwitchOwnsTheRequestOnce(t *testing.T) {
	f := newPaneFixture(t, 0, "x")
	if agents.CancelSwitch(f.store, "C1") {
		t.Fatal("cancelled a request that was never made")
	}
	if err := agents.RequestSwitch(f.store, "C1", "work"); err != nil {
		t.Fatal(err)
	}
	if !agents.CancelSwitch(f.store, "C1") || agents.CancelSwitch(f.store, "C1") {
		t.Fatal("a request must be withdrawn exactly once")
	}
}
