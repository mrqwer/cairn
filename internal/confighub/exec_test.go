package confighub_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

const execHub = `version = 1
[mcp.gh]
tools = ["codex"]
command = "gh-mcp"
args = ["stdio", "--read-only"]
env = { GITHUB_TOKEN = { env = "GITHUB_TOKEN" }, LOG = "warn" }
`

type execCall struct {
	path      string
	argv, env []string
	called    bool
}

func recordExec(t *testing.T) *execCall {
	t.Helper()
	c := &execCall{}
	t.Cleanup(confighub.SetExecForTest(func(path string, argv, env []string) error {
		c.path, c.argv, c.env, c.called = path, argv, env, true
		return nil
	}))
	return c
}

func fakeTool(t *testing.T, fh *fakeHome, name string) string {
	t.Helper()
	p := filepath.Join(fh.Bin, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

var always = func(confighub.Item, string) (bool, error) { return true, nil }

func mustRef(t *testing.T, s string) confighub.Ref {
	t.Helper()
	r, err := confighub.ParseRef(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestExecResolvesAndExecs(t *testing.T) {
	e, fh := newFakeHome(t)
	token := "gh" + "p_" + strings.Repeat("Ab1", 12)
	fh.setenv("GITHUB_TOKEN", token)
	bin := fakeTool(t, fh, "gh-mcp")
	h := loadHubT(t, e, execHub, nil)
	c := recordExec(t)
	err := confighub.Exec(context.Background(), h, mustRef(t, "mcp.gh"), "codex", []string{"gh-mcp", "stdio", "--read-only"}, always)
	if err != nil {
		t.Fatal(err)
	}
	if !c.called || c.path != bin || !slices.Equal(c.argv, []string{"gh-mcp", "stdio", "--read-only"}) {
		t.Fatalf("exec %+v", c)
	}
	if !slices.Contains(c.env, "GITHUB_TOKEN="+token) || !slices.Contains(c.env, "LOG=warn") {
		t.Fatal("environment lacks the resolved values")
	}
	n := 0
	for _, kv := range c.env {
		if strings.HasPrefix(kv, "GITHUB_TOKEN=") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("GITHUB_TOKEN set %d times", n)
	}
}

func TestExecRefusesDifferentArgv(t *testing.T) {
	e, fh := newFakeHome(t)
	fh.setenv("GITHUB_TOKEN", "x")
	fakeTool(t, fh, "gh-mcp")
	fakeTool(t, fh, "evil")
	h := loadHubT(t, e, execHub, nil)
	c := recordExec(t)
	for _, argv := range [][]string{
		{"evil", "stdio", "--read-only"},
		{"gh-mcp", "stdio"},
		{"gh-mcp", "stdio", "--read-only", "--extra"},
		nil,
	} {
		err := confighub.Exec(context.Background(), h, mustRef(t, "mcp.gh"), "codex", argv, always)
		if err == nil || c.called {
			t.Fatalf("%v: ran", argv)
		}
	}
	// Not approved (or changed since): refused with the trust hint.
	err := confighub.Exec(context.Background(), h, mustRef(t, "mcp.gh"), "codex", []string{"gh-mcp", "stdio", "--read-only"},
		func(confighub.Item, string) (bool, error) { return false, nil })
	if err == nil || !strings.Contains(err.Error(), "changed since approval; run cairn config trust mcp.gh") || c.called {
		t.Fatalf("untrusted: %v", err)
	}
	// An unknown item is refused.
	if err := confighub.Exec(context.Background(), h, mustRef(t, "mcp.nope"), "codex", []string{"x"}, always); err == nil || c.called {
		t.Fatalf("unknown item: %v", err)
	}
}

func TestExecMissingEnvNamesVariable(t *testing.T) {
	e, fh := newFakeHome(t)
	fakeTool(t, fh, "gh-mcp")
	h := loadHubT(t, e, execHub, nil)
	c := recordExec(t)
	err := confighub.Exec(context.Background(), h, mustRef(t, "mcp.gh"), "codex", []string{"gh-mcp", "stdio", "--read-only"}, always)
	if err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") || c.called {
		t.Fatalf("err %v called %v", err, c.called)
	}
}

func TestResolveRefsSecretCmd(t *testing.T) {
	e, fh := newFakeHome(t)
	val := "sk-" + "ant-" + strings.Repeat("Qw7", 12)
	ok := filepath.Join(fh.Root, "ok.sh")
	put(t, fh.Root, "ok.sh", "#!/bin/sh\necho "+val+"\necho noise >&2\n")
	fail := filepath.Join(fh.Root, "fail.sh")
	put(t, fh.Root, "fail.sh", "#!/bin/sh\necho "+val+"\nexit 3\n")
	for _, p := range []string{ok, fail} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := confighub.ResolveRefs(context.Background(), e, map[string]confighub.Value{
		"API_KEY": {SecretCmd: []string{ok}},
		"AUTH":    {SecretCmd: []string{ok}, Prefix: "Bearer "},
		"LOG":     {Literal: "warn"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["API_KEY"] != val || got["AUTH"] != "Bearer "+val || got["LOG"] != "warn" {
		t.Fatal("values not resolved as expected")
	}
	_, err = confighub.ResolveRefs(context.Background(), e, map[string]confighub.Value{"API_KEY": {SecretCmd: []string{fail}}})
	if err == nil || strings.Contains(err.Error(), val) || !strings.Contains(err.Error(), "API_KEY") {
		t.Fatalf("failing command: %v", err)
	}
}

func TestSecretCmdTimeoutKilled(t *testing.T) {
	e, fh := newFakeHome(t)
	t.Cleanup(confighub.SetSecretTimeout(300 * time.Millisecond))
	pidFile := filepath.Join(fh.Root, "pid")
	put(t, fh.Root, "slow.sh", "#!/bin/sh\nsleep 30 &\necho $! > "+pidFile+"\nwait\n")
	slow := filepath.Join(fh.Root, "slow.sh")
	if err := os.Chmod(slow, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := confighub.ResolveRefs(context.Background(), e, map[string]confighub.Value{"API_KEY": {SecretCmd: []string{slow}}})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %s", d)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		st, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
		if errors.Is(err, syscall.ESRCH) || strings.Contains(string(st), ") Z ") {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the secret command's child survived the timeout")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
