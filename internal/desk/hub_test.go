package desk

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/webui"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/drafts"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/hub/hubtest"
	"github.com/mrqwer/cairn/v4/internal/hub/inbox"
)

// noQuiet writes settings without quiet hours or digest, so an immediate
// notification is immediate whatever the time of day the test runs.
func noQuiet(t *testing.T, state string) {
	t.Helper()
	b, _ := json.Marshal(Settings{Hub: HubSettings{Mode: "facts-auto"}})
	if err := os.WriteFile(settingsPath(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// sendHandoff is bob sending alice a spec (due today: notified at once).
func sendHandoff(t *testing.T, from *hubtest.Member, to string) client.View {
	t.Helper()
	due := time.Now().Add(2 * time.Hour)
	v, err := from.Person.Create(context.Background(), client.NewHandoff{To: to, Title: "Totals in the cart", Kind: handoff.KindSpec, Spec: hubtest.Spec, Due: &due})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestHubRoutesSecurity(t *testing.T) {
	ts := newServer(t)
	do := func(method, path, host string, hdr map[string]string, cookie bool) int {
		req, _ := http.NewRequest(method, ts.base+path, strings.NewReader("{}"))
		if host != "" {
			req.Host = host
		}
		if cookie {
			req.AddCookie(ts.cookie())
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := ts.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	page := map[string]string{"Origin": ts.base, "X-Cairn-Csrf": ts.csrf, "Content-Type": "application/json"}
	without := func(k string) map[string]string {
		m := map[string]string{}
		for kk, v := range page {
			if kk != k {
				m[kk] = v
			}
		}
		return m
	}
	cases := []struct {
		name, method, path, host string
		hdr                      map[string]string
		cookie                   bool
		want                     int
	}{
		{"status without cookie", "GET", "/api/hub/status", "", nil, false, 401},
		{"inbox js without cookie", "GET", "/static/hub/inbox.js", "", nil, false, 401},
		{"status foreign host", "GET", "/api/hub/status", "evil.example:80", nil, true, 421},
		{"seen without csrf", "POST", "/api/hub/seen", "", without("X-Cairn-Csrf"), true, 403},
		{"seen foreign origin", "POST", "/api/hub/seen", "", map[string]string{"Origin": "http://evil.example", "X-Cairn-Csrf": ts.csrf, "Content-Type": "application/json"}, true, 403},
		{"seen cross-site fetch", "POST", "/api/hub/seen", "", map[string]string{"Origin": ts.base, "X-Cairn-Csrf": ts.csrf, "Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"}, true, 403},
		{"join without csrf", "POST", "/api/hub/join", "", without("X-Cairn-Csrf"), true, 403},
		{"join without origin", "POST", "/api/hub/join", "", without("Origin"), true, 403},
		{"draft send without csrf", "POST", "/api/hub/drafts/d-000000000000/send", "", without("X-Cairn-Csrf"), true, 403},
		{"settings without csrf", "PUT", "/api/settings", "", without("X-Cairn-Csrf"), true, 403},
		{"review without csrf", "POST", "/api/projects/x/review", "", without("X-Cairn-Csrf"), true, 403},
		{"work without csrf", "POST", "/api/projects/x/work", "", without("X-Cairn-Csrf"), true, 403},
		{"seen from the page", "POST", "/api/hub/seen", "", page, true, 200},
		{"status from the page", "GET", "/api/hub/status", "", nil, true, 200},
		{"inbox js from the page", "GET", webui.Path("hub/inbox.js"), "", nil, true, 200},
		{"inbox css from the page", "GET", webui.Path("hub/inbox.css"), "", nil, true, 200},
		{"inbox js without the cookie", "GET", webui.Path("hub/inbox.js"), "", nil, false, 401},
	}
	for _, c := range cases {
		if got := do(c.method, c.path, c.host, c.hdr, c.cookie); got != c.want {
			t.Errorf("%s: %s %s = %d, want %d", c.name, c.method, c.path, got, c.want)
		}
	}
	// Not joined: status says so, hub calls answer 409 with the join hint.
	var st struct {
		Joined bool   `json:"joined"`
		Error  string `json:"error"`
	}
	ts.must(200, "GET", "/api/hub/status", nil, &st)
	if st.Joined || !strings.Contains(st.Error, "cairn-desk hub join") {
		t.Errorf("status = %+v", st)
	}
	code, b := ts.call("GET", "/api/hub/handoffs", nil)
	if code != 409 || !strings.Contains(string(b), "cairn-desk hub join") {
		t.Errorf("handoffs not joined = %d %s", code, b)
	}
	// The page (the shared app) loads the inbox assets.
	_, page2 := ts.call("GET", "/", nil)
	for _, want := range []string{`src="` + webui.Path("hub/inbox.js") + `"`, `href="` + webui.Path("hub/inbox.css") + `"`, `src="` + webui.Path("app.js") + `"`} {
		if !strings.Contains(string(page2), want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
}

func TestHubJoinForm(t *testing.T) {
	// A long not-joined backoff: only the restart on join connects in time.
	old := inbox.RetryMin
	inbox.RetryMin = time.Hour
	t.Cleanup(func() { inbox.RetryMin = old })
	h := hubtest.New(t)
	ts := newServer(t)
	code, err := hub.Invite(h.Dir, "alice", "backend", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		body any
		want int
	}{
		{"bad url", map[string]string{"url": "ftp://x", "code": code}, 400},
		{"url with credentials", map[string]string{"url": "https://u:p@hub.example", "code": code}, 400},
		{"no code", map[string]string{"url": h.URL, "code": " "}, 400},
		{"unknown field", map[string]string{"url": h.URL, "code": code, "x": "1"}, 400},
		{"wrong code", map[string]string{"url": h.URL, "code": "AAAAA-BBBBB"}, 403},
		{"hub down", map[string]string{"url": "http://127.0.0.1:1", "code": code}, 502},
	} {
		if got, b := ts.call("POST", "/api/hub/join", c.body); got != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, got, b, c.want)
		}
	}
	if _, err := os.Stat(hubcli.TokenPath(ts.o.State)); !os.IsNotExist(err) {
		t.Fatalf("a failed join left a token: %v", err)
	}
	var out map[string]string
	ts.must(200, "POST", "/api/hub/join", map[string]string{"url": h.URL + "/", "code": code}, &out)
	if out["member"] != "alice" || out["role"] != "backend" || out["url"] != h.URL || out["warning"] == "" {
		t.Errorf("join = %v", out)
	}
	fi, err := os.Stat(hubcli.TokenPath(ts.o.State))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Errorf("token file mode %v", fi.Mode())
	}
	var st struct {
		Joined bool   `json:"joined"`
		Member string `json:"member"`
	}
	ts.must(200, "GET", "/api/hub/status", nil, &st)
	if !st.Joined || st.Member != "alice" {
		t.Errorf("status after join = %+v", st)
	}
	var list []client.View
	ts.must(200, "GET", "/api/hub/handoffs?filter=all", nil, &list)
	deadline := time.Now().Add(10 * time.Second)
	for {
		var cs struct{ Connected bool }
		ts.must(200, "GET", "/api/hub/status", nil, &cs)
		if cs.Connected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the hub follower did not restart after the join")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// A second join would drop the tokens: the form refuses it.
	if got, b := ts.call("POST", "/api/hub/join", map[string]string{"url": h.URL, "code": code}); got != 409 {
		t.Errorf("second join = %d %s", got, b)
	}
}

func TestSettingsPanel(t *testing.T) {
	ts := newServer(t)
	var s Settings
	ts.must(200, "GET", "/api/settings", nil, &s)
	if s != defaultSettings() {
		t.Errorf("defaults = %+v", s)
	}
	for name, body := range map[string]any{
		"bad digest":    map[string]any{"hub": map[string]string{"digest": "25:00", "quiet": "", "mode": "review"}},
		"bad quiet":     map[string]any{"hub": map[string]string{"digest": "", "quiet": "19:00", "mode": "review"}},
		"bad mode":      map[string]any{"hub": map[string]string{"digest": "", "quiet": "", "mode": "auto"}},
		"unknown field": map[string]any{"hub": map[string]string{"digest": "", "quiet": "", "mode": "review", "x": "y"}},
	} {
		if code, b := ts.call("PUT", "/api/settings", body); code != 400 {
			t.Errorf("%s: %d %s", name, code, b)
		}
	}
	if _, err := os.Stat(settingsPath(ts.o.State)); !os.IsNotExist(err) {
		t.Fatal("a refused save wrote the file")
	}
	want := Settings{Hub: HubSettings{Digest: "08:30", Quiet: "20:00-08:00", Mode: "review"}}
	ts.must(200, "PUT", "/api/settings", map[string]any{"hub": map[string]string{"digest": " 08:30 ", "quiet": "20:00-08:00", "mode": "review"}}, &s)
	if s != want {
		t.Errorf("saved = %+v", s)
	}
	if cfg := ts.settings.notify(); len(cfg.Digest) != 1 || cfg.Digest[0] != "08:30" || cfg.Quiet != "20:00-08:00" {
		t.Errorf("live policy = %+v", cfg)
	}
	again, err := loadSettings(ts.o.State)
	if err != nil || again != want {
		t.Errorf("reloaded = %+v %v", again, err)
	}
	// A broken file: defaults, and the error says which file.
	if err := os.WriteFile(settingsPath(ts.o.State), []byte(`{"hub":{"digest":"nope"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := openSettings(ts.o.State)
	if err == nil || st.get() != defaultSettings() {
		t.Errorf("broken file: %+v %v", st.get(), err)
	}
}

func TestHubInboxNotifiesAndCounts(t *testing.T) {
	h := hubtest.New(t)
	alice, bob := h.Join("alice", "backend"), h.Join("bob", "frontend")
	noQuiet(t, alice.State)
	toasts := make(chan string, 10)
	ts := newServerWith(t, Options{State: alice.State, Toast: func(title, body string) error {
		toasts <- title + ": " + body
		return nil
	}})
	// Wait for the follower to connect (events are taken from then on).
	deadline := time.Now().Add(10 * time.Second)
	for {
		var st struct{ Live bool }
		ts.must(200, "GET", "/api/hub/status", nil, &st)
		if st.Live { // the event stream is open, not only /v1/me answered
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("inbox never connected to the hub")
		}
		time.Sleep(50 * time.Millisecond)
	}
	v := sendHandoff(t, bob, "alice")
	select {
	case got := <-toasts:
		if !strings.Contains(got, v.Title) && !strings.Contains(got, "#"+v.ID) {
			t.Errorf("toast = %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no OS notification for a handoff due today")
	}
	var st struct{ Unread int }
	ts.must(200, "GET", "/api/hub/status", nil, &st)
	if st.Unread < 1 {
		t.Errorf("unread = %d", st.Unread)
	}
	ts.must(200, "POST", "/api/hub/seen", nil, nil)
	ts.must(200, "GET", "/api/hub/status", nil, &st)
	if st.Unread != 0 {
		t.Errorf("unread after seen = %d", st.Unread)
	}
}

func TestDraftSendUsesDefaultMode(t *testing.T) {
	h := hubtest.New(t)
	alice := h.Join("alice", "backend")
	h.Join("bob", "frontend")
	ts := newServerWith(t, Options{State: alice.State})
	ts.must(200, "PUT", "/api/settings", map[string]any{"hub": map[string]string{"digest": "", "quiet": "", "mode": "review"}}, nil)
	st := drafts.ForState(alice.State)
	d, err := st.Save(drafts.Draft{Author: "alice", New: &client.NewHandoff{To: "bob", Title: "Agent's draft", Kind: handoff.KindSpec, Spec: hubtest.Spec}})
	if err != nil {
		t.Fatal(err)
	}
	explicit, err := st.Save(drafts.Draft{Author: "alice", New: &client.NewHandoff{To: "bob", Title: "Chosen mode", Kind: handoff.KindSpec, Spec: hubtest.Spec, Mode: handoff.ModeManual}})
	if err != nil {
		t.Fatal(err)
	}
	var v client.View
	ts.must(200, "POST", "/api/hub/drafts/"+d.ID+"/send", nil, &v)
	if v.Mode != handoff.ModeReview {
		t.Errorf("sent mode = %q, want the setting (review)", v.Mode)
	}
	if code, _ := ts.call("POST", "/api/hub/drafts/"+d.ID+"/send", nil); code != 409 {
		t.Errorf("second send = %d, want 409 (no double post)", code)
	}
	ts.must(200, "POST", "/api/hub/drafts/"+explicit.ID+"/send", nil, &v)
	if v.Mode != handoff.ModeManual {
		t.Errorf("explicit mode overridden: %q", v.Mode)
	}
	var all []client.View
	ts.must(200, "GET", "/api/hub/handoffs?filter=all", nil, &all)
	if len(all) != 2 {
		t.Errorf("hub has %d handoffs, want 2", len(all))
	}
}

func TestStartReview(t *testing.T) {
	h := hubtest.New(t)
	alice, bob := h.Join("alice", "backend"), h.Join("bob", "frontend")
	ts := newServerWith(t, Options{State: alice.State})
	ts.fake("claude")
	p := ts.addProject()
	v := sendHandoff(t, bob, "alice")

	for name, c := range map[string]struct {
		body any
		want int
	}{
		"bad id":       {map[string]string{"tool": "claude", "handoff": "12; rm"}, 400},
		"unknown id":   {map[string]string{"tool": "claude", "handoff": "999"}, 404},
		"bad tool":     {map[string]string{"tool": "agy", "handoff": v.ID}, 400},
		"unknown proj": {nil, 404},
	} {
		path := "/api/projects/" + p.ID + "/review"
		if c.body == nil {
			path = "/api/projects/nope/review"
			c.body = map[string]string{"tool": "claude", "handoff": v.ID}
		}
		if code, b := ts.call("POST", path, c.body); code != c.want {
			t.Errorf("%s: %d %s, want %d", name, code, b, c.want)
		}
	}
	var info sessionInfo
	ts.must(201, "POST", "/api/projects/"+p.ID+"/review", map[string]string{"tool": "claude", "handoff": "#" + v.ID}, &info)
	// Start review on a role handoff nobody took takes it for the person.
	role := sendHandoff(t, bob, "backend")
	ts.must(201, "POST", "/api/projects/"+p.ID+"/review", map[string]string{"tool": "claude", "handoff": role.ID}, nil)
	if got, err := bob.Person.Get(context.Background(), role.ID); err != nil || got.Receiver != "alice" {
		t.Fatalf("role handoff not taken: %q %v", got.Receiver, err)
	}
	want := reviewPrompt(v.ID)
	if info.Draft != want || !strings.Contains(want, "handoff #"+v.ID) || !strings.Contains(want, "handoff_show") ||
		strings.Contains(want, v.Title) {
		t.Fatalf("draft = %q", info.Draft)
	}
	// Nothing is sent until the person sends it.
	ss, _ := ts.sess.get(info.Key)
	if es, _, _ := ss.since(0); len(es) != 0 {
		t.Errorf("entries before the person sent anything: %+v", es)
	}
	// The session's MCP server is this desk's, with its state dir.
	cfg, err := os.ReadFile(ss.mcpFile)
	if err != nil || !strings.Contains(string(cfg), `"--state"`) || !strings.Contains(string(cfg), jsonString(alice.State)) {
		t.Errorf("mcp config = %s %v", cfg, err)
	}
	ch := ts.stream(info.Key)
	ts.must(204, "POST", "/api/sessions/"+info.Key+"/send", map[string]string{"prompt": info.Draft}, nil)
	got := collect(t, ch, "turn-end")
	if got[0].Kind != "user" || got[0].Text != want || !strings.Contains(got[1].Text, "echo: Do a first pass on hub handoff #"+v.ID) {
		t.Errorf("events = %+v", got)
	}
	var after sessionInfo
	ts.must(200, "GET", "/api/sessions/"+info.Key, nil, &after)
	if after.Draft != "" {
		t.Errorf("draft kept after send: %q", after.Draft)
	}
	// Not joined: 409 with the join hint.
	other := newServer(t)
	op := other.addProject()
	if code, b := other.call("POST", "/api/projects/"+op.ID+"/review", map[string]string{"tool": "claude", "handoff": "1"}); code != 409 || !strings.Contains(string(b), "hub join") {
		t.Errorf("not joined: %d %s", code, b)
	}
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

// collect reads events until one of kind last arrives.
func collect(t *testing.T, ch <-chan entry, last string) []entry {
	t.Helper()
	var got []entry
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed after %+v", got)
			}
			got = append(got, e)
			if e.Kind == last {
				return got
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("timeout; got %+v", got)
		}
	}
}

func toolNames(ts []string) string { slices.Sort(ts); return strings.Join(ts, ",") }

func TestMCPToolsWhenJoined(t *testing.T) {
	h := hubtest.New(t)
	alice := h.Join("alice", "backend")
	names := func(state string, approve bool) string {
		var n []string
		for _, tl := range mcpTools(func(string) string { return "" }, nil, state, approve) {
			n = append(n, tl.Name)
		}
		return toolNames(n)
	}
	const hubTools = "handoff_draft,handoff_inbox,handoff_reply,handoff_show"
	for _, c := range []struct {
		state   string
		approve bool
		want    string
	}{
		{t.TempDir(), true, "approve"},
		{"", true, "approve"},
		{alice.State, true, "approve," + hubTools},
		{alice.State, false, hubTools},
		{t.TempDir(), false, ""},
	} {
		if got := names(c.state, c.approve); got != c.want {
			t.Errorf("state %q approve %v: %s, want %s", c.state, c.approve, got, c.want)
		}
	}
	// Through the binary as claude/codex start it, flags included.
	if got := listTools(t, "--state", alice.State, "--no-approve"); got != hubTools {
		t.Errorf("mcp --state --no-approve lists %s", got)
	}
	if got := listTools(t, "--state", t.TempDir()); got != "approve" {
		t.Errorf("mcp not joined lists %s", got)
	}
}

// listTools starts the test binary as `mcp args...` and asks tools/list.
func listTools(t *testing.T, args ...string) string {
	t.Helper()
	exe, _ := os.Executable()
	cmd := exec.Command(exe, append([]string{"mcp"}, args...)...)
	cmd.Env = append(os.Environ(), "DESK_FAKE=")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	_, _ = fmt.Fprintln(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	_, _ = fmt.Fprintln(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	_, _ = fmt.Fprintln(in, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var m struct {
			ID     int `json:"id"`
			Result struct {
				Tools []struct{ Name string } `json:"tools"`
			} `json:"result"`
		}
		if json.Unmarshal(sc.Bytes(), &m) == nil && m.ID == 2 {
			var n []string
			for _, tl := range m.Result.Tools {
				n = append(n, tl.Name)
			}
			return toolNames(n)
		}
	}
	t.Fatal("no tools/list answer")
	return ""
}

func TestCodexGetsHandoffToolsOnlyWhenJoined(t *testing.T) {
	h := hubtest.New(t)
	alice := h.Join("alice", "backend")
	for _, joined := range []bool{true, false} {
		state := t.TempDir()
		if joined {
			state = alice.State
		}
		ts := newServerWith(t, Options{State: state})
		argsFile := filepath.Join(t.TempDir(), "args.json")
		ts.o.ChildEnv = []string{"DESK_FAKE=codex", "DESK_CODEX_ARGS=" + argsFile}
		p := ts.addProject()
		var info sessionInfo
		ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "codex"}, &info)
		b, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		var args []string
		_ = json.Unmarshal(b, &args)
		all := strings.Join(args, " ")
		if !joined {
			if strings.Contains(all, "mcp_servers") {
				t.Errorf("not joined, codex got MCP servers: %v", args)
			}
			continue
		}
		i := slices.Index(args, "-c")
		if i < 0 || !strings.Contains(all, "mcp_servers.cairn.command=") || !strings.Contains(all, "mcp_servers.cairn.args=") ||
			!strings.Contains(all, `"--no-approve"`) || !strings.Contains(all, jsonString(alice.State)) || args[len(args)-1] != "app-server" {
			t.Errorf("codex args = %v", args)
		}
		ss, _ := ts.sess.get(info.Key)
		ts.must(204, "POST", "/api/sessions/"+info.Key+"/stop", nil, nil)
		if _, err := os.Stat(ss.mcpFile); !os.IsNotExist(err) {
			t.Errorf("codex MCP config kept after stop: %v", err)
		}
	}
}

// Start review and Start work keep the session limit's 429, and a start that fails does not
// take a role handoff for the person.
func TestHubStartsFailCleanly(t *testing.T) {
	h := hubtest.New(t)
	alice, bob := h.Join("alice", "backend"), h.Join("bob", "frontend")
	ts := newServerWith(t, Options{State: alice.State})
	ts.fake("claude")
	p := ts.addProject()
	role := sendHandoff(t, bob, "backend")
	review := "/api/projects/" + p.ID + "/review"
	if code, b := ts.call("POST", review, map[string]string{"tool": "agy", "handoff": role.ID}); code != 400 {
		t.Fatalf("bad tool: %d %s", code, b)
	}
	if got, err := bob.Person.Get(context.Background(), role.ID); err != nil || got.Receiver != "" {
		t.Fatalf("taken by a failed start: %q %v", got.Receiver, err)
	}

	oldR := maxRunning
	maxRunning = 1
	t.Cleanup(func() { maxRunning = oldR })
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}, nil)
	defer ts.sess.stopAll()
	if code, b := ts.call("POST", review, map[string]string{"tool": "claude", "handoff": role.ID}); code != 429 {
		t.Fatalf("review at the limit: %d %s", code, b)
	}
	if got, _ := bob.Person.Get(context.Background(), role.ID); got.Receiver != "" {
		t.Fatalf("taken by a refused start: %q", got.Receiver)
	}
	v := sendHandoff(t, bob, "alice")
	ctx := context.Background()
	if _, err := alice.Person.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := bob.Person.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 1}); err != nil {
		t.Fatal(err)
	}
	if code, b := ts.call("POST", "/api/projects/"+p.ID+"/work", map[string]string{"tool": "claude", "handoff": v.ID}); code != 429 {
		t.Fatalf("work at the limit: %d %s", code, b)
	}
}
