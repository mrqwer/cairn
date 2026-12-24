package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/drafts"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// testHubServer runs a hub on a temp data dir; it returns the data dir and URL.
func testHubServer(t *testing.T) (string, string) {
	t.Helper()
	data := t.TempDir()
	h, closeFn, err := hub.NewHandler(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(func() { closeFn(); ts.Close() })
	return data, ts.URL
}

// jsonHub joins the fixture home to a fresh hub as quinn (qa), with bob (backend) and one
// bug handoff from quinn to backend that bob's agent opened a fact point on.
func jsonHub(t *testing.T, _ *jsonFix) {
	t.Helper()
	data, url := testHubServer(t)
	ctx := context.Background()
	join := func(name, role string) (string, string) {
		code, err := hub.Invite(data, name, role, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, _, p, a, err := (&client.Client{URL: url}).Join(ctx, code)
		if err != nil {
			t.Fatal(err)
		}
		return p, a
	}
	qp, qa := join("quinn", "qa")
	bp, ba := join("bob", "backend")
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := hubcli.SaveToken(dirs.State, hubcli.Token{URL: url, Member: "quinn", Role: "qa", Person: qp, Agent: qa}); err != nil {
		t.Fatal(err)
	}
	v, err := (&client.Client{URL: url, Token: qp}).Create(ctx, client.NewHandoff{To: "backend", Kind: "bug", Ref: "SHOP-42",
		Title: "Cart total off by one cent", Spec: "# Context\nCart\n# What is needed\nRound half-up\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&client.Client{URL: url, Token: bp}).Post(ctx, v.ID, handoff.Message{Op: "claim"}); err != nil {
		t.Fatal(err)
	}
	if _, err := (&client.Client{URL: url, Token: ba}).Post(ctx, v.ID, handoff.Message{Op: "open", PKind: "question", Class: "fact",
		Text: "Total in cents?", Evidence: []handoff.Evidence{{Ref: "cart/total.go:42"}}}); err != nil {
		t.Fatal(err)
	}
}

// jsonHubDraft is jsonHub plus one draft quinn's agent left: a spec to frontend.
func jsonHubDraft(t *testing.T, f *jsonFix) {
	t.Helper()
	jsonHub(t, f)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := drafts.ForState(dirs.State).Save(drafts.Draft{Author: "quinn", New: &client.NewHandoff{To: "frontend", Title: "Show the rounded total",
		Kind: "spec", Spec: "# Context\nCart\n", Ref: "SHOP-42"}, Note: "check the rounding rule"}); err != nil {
		t.Fatal(err)
	}
}

// cairn hub join stores the tokens under the state dir and hub.url in cairn.toml (an
// undoable settings change); cairn handoff then works against it.
func TestHubJoinWritesSetting(t *testing.T) {
	dir := hostTestEnv(t)
	data, url := testHubServer(t)
	code, err := hub.Invite(data, "fay", "frontend", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "hub", "join", url, code)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "joined "+url+" as fay (frontend)") || !strings.Contains(out, "settings: hub.url = "+url) {
		t.Fatalf("join: %s", out)
	}
	if got := readFile(t, dir+"/config/cairn/cairn.toml"); !regexp.MustCompile(`(?m)^url = '` + regexp.QuoteMeta(url) + `'`).MatchString(got) {
		t.Fatalf("cairn.toml:\n%s", got)
	}
	if fi, err := os.Stat(dir + "/state/cairn/hub/token.json"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token: %v %v", fi, err)
	}
	if out, err := runHost(t, "", "settings", "hub.url"); err != nil || out != url+"\n" {
		t.Fatalf("settings: %q %v", out, err)
	}
	if out, err := runHost(t, "", "handoff", "ls"); err != nil || out != "no handoffs\n" {
		t.Fatalf("ls: %q %v", out, err)
	}
	// A bad hub.url is refused by settings validation.
	if _, err := runHost(t, "", "settings", "hub.url", "ftp://x"); err == nil {
		t.Fatal("ftp hub.url accepted")
	}
}

// A launch passes the adapter's mcp_args only once a hub is joined: claude gets a cairn-owned
// config file (0600) naming this cairn and `mcp`.
func TestAgentsLaunchPassesHubMCP(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	ap := filepath.Join(dir, "config/cairn/tools/fake.toml")
	b, err := os.ReadFile(ap)
	if err != nil {
		t.Fatal(err)
	}
	b = []byte(strings.Replace(string(b), `"{name}"]`, `"{name}", "{profile_args...}"]`, 1))
	b = []byte(strings.Replace(string(b), `"{native_id}"]`, `"{native_id}", "{profile_args...}"]`, 1))
	if err := os.WriteFile(ap, append([]byte(`mcp_args = ["--mcp-config", "{mcp_config}"]`+"\n"), b...), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "d1")
	c := onlyConv(t, dir)
	launch := func() string {
		var mu sync.Mutex
		var argv []string
		old := runTool
		defer func() { runTool = old }()
		runTool = func(_ context.Context, a, _ []string, _ string) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			argv = a
			return 0, nil
		}
		out, _ := runHost(t, "x", "agent", "pane", c.ID, "--now")
		mu.Lock()
		defer mu.Unlock()
		if argv == nil {
			t.Fatalf("not launched:\n%s", out)
		}
		return strings.Join(argv, "\x00")
	}
	if got := launch(); strings.Contains(got, "--mcp-config") {
		t.Fatalf("not joined, but mcp args passed: %q", got)
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := hubcli.SaveToken(dirs.State, hubcli.Token{URL: "https://hub.example", Member: "quinn", Person: "p", Agent: "a"}); err != nil {
		t.Fatal(err)
	}
	cfgPath := hubMCPPath(dirs)
	if got := launch(); !strings.Contains(got, "--mcp-config\x00"+cfgPath) {
		t.Fatalf("joined, argv %q", got)
	}
	fi, err := os.Stat(cfgPath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mcp config: %v %v", fi, err)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readFile(t, cfgPath)), &cfg); err != nil {
		t.Fatal(err)
	}
	if s := cfg.MCPServers["cairn"]; len(cfg.MCPServers) != 1 || s.Command != agentSelf() || !slices.Equal(s.Args, []string{"mcp"}) {
		t.Fatalf("mcp config %+v", cfg)
	}
}

// cairn mcp serves the handoff tools over stdio with the agent token; handoff_draft leaves a
// local draft in hub.mode's mode, and nothing reaches the hub.
func TestMCPCommand(t *testing.T) {
	hostTestEnv(t)
	jsonHub(t, nil)
	if _, err := runHost(t, "", "settings", "hub.mode", "review"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"hub.mode", "auto"}, {"hub.quiet", "19:00"}, {"hub.digest", "9am"}} {
		if _, err := runHost(t, "", append([]string{"settings"}, bad...)...); err == nil {
			t.Errorf("settings %v accepted", bad)
		}
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		cmd := NewRootCmd()
		cmd.SetIn(inR)
		cmd.SetOut(outW)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"mcp"})
		done <- cmd.ExecuteContext(context.Background())
		_ = outW.Close()
	}()
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	call := func(line string) string {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatal(err)
		}
		if !sc.Scan() {
			t.Fatalf("no reply to %s: %v", line, sc.Err())
		}
		return sc.Text()
	}
	if r := call(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`); !strings.Contains(r, `"protocolVersion":"2025-06-18"`) {
		t.Fatalf("initialize: %s", r)
	}
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	r := call(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	for _, n := range []string{"handoff_draft", "handoff_inbox", "handoff_show", "handoff_reply"} {
		if !strings.Contains(r, `"name":"`+n+`"`) {
			t.Fatalf("tools/list lacks %s: %s", n, r)
		}
	}
	r = call(`{"jsonrpc":"2.0","id":20,"method":"prompts/list"}`)
	for _, n := range []string{"review-handoff", "draft-spec", "verify-fix"} {
		if !strings.Contains(r, `"name":"`+n+`"`) {
			t.Fatalf("prompts/list lacks %s: %s", n, r)
		}
	}
	if r := call(`{"jsonrpc":"2.0","id":21,"method":"prompts/get","params":{"name":"review-handoff","arguments":{"id":"1"}}}`); !strings.Contains(r, "handoff_show (id 1)") {
		t.Fatalf("prompts/get: %s", r)
	}
	if r := call(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"handoff_show","arguments":{"id":"1"}}}`); !strings.Contains(r, `Cart total off by one cent`) || strings.Contains(r, `"isError":true`) {
		t.Fatalf("show: %s", r)
	}
	r = call(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"handoff_draft","arguments":{"to":"backend","title":"Rounded total","spec":"# Context\nx\n"}}}`)
	if strings.Contains(r, `"isError":true`) {
		t.Fatalf("draft: %s", r)
	}
	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatalf("mcp: %v", err)
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := drafts.ForState(dirs.State).List()
	if err != nil || len(ds) != 1 || ds[0].New == nil || ds[0].New.Title != "Rounded total" || ds[0].New.Mode != handoff.ModeReview {
		t.Fatalf("drafts %+v %v", ds, err)
	}
	if out, err := runHost(t, "", "handoff", "ls", "--all"); err != nil || strings.Contains(out, "Rounded total") {
		t.Fatalf("draft reached the hub: %q %v", out, err)
	}
}
