package agents_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/agents"
	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/conv"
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
