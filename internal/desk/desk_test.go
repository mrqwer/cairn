package desk

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type tserver struct {
	*Server
	t      *testing.T
	base   string
	client *http.Client
}

func newServer(t *testing.T) *tserver { return newServerWith(t, Options{State: t.TempDir()}) }

// newServerWith fills in the test binary as claude, codex and MCP server
// (and a silent toast) where o leaves them empty.
func newServerWith(t *testing.T, o Options) *tserver {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	o.Claude, o.Codex, o.MCPCommand, o.Log = exe, exe, []string{exe, "mcp"}, io.Discard
	if o.Toast == nil {
		o.Toast = func(string, string) error { return nil }
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s.Serve(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &tserver{Server: s, t: t, base: s.baseURL(), client: &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// fakeEnv makes the next sessions run the fake agent.
func (ts *tserver) fake(tool string) { ts.o.ChildEnv = []string{"DESK_FAKE=" + tool} }

func (ts *tserver) cookie() *http.Cookie { return &http.Cookie{Name: ts.cookieName(), Value: ts.token} }

// call makes a request as the page would (cookie, Origin, CSRF header).
func (ts *tserver) call(method, path string, body any) (int, []byte) {
	ts.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, ts.base+path, rd)
	req.AddCookie(ts.cookie())
	if method != http.MethodGet {
		req.Header.Set("Origin", ts.base)
		req.Header.Set("X-Cairn-Csrf", ts.csrf)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	resp, err := ts.client.Do(req)
	if err != nil {
		ts.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (ts *tserver) must(code int, method, path string, body any, out any) {
	ts.t.Helper()
	got, b := ts.call(method, path, body)
	if got != code {
		ts.t.Fatalf("%s %s = %d %s, want %d", method, path, got, b, code)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			ts.t.Fatalf("%s %s: %v in %s", method, path, err, b)
		}
	}
}

func (ts *tserver) addProject() Project {
	var p Project
	ts.must(http.StatusCreated, "POST", "/api/projects", map[string]string{"path": ts.t.TempDir()}, &p)
	return p
}

// stream reads a session's SSE events into a channel.
func (ts *tserver) stream(key string) <-chan entry {
	ts.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ts.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.base+"/api/sessions/"+key+"/events", nil)
	req.AddCookie(ts.cookie())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		ts.t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		ts.t.Fatalf("events: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	ch := make(chan entry, 100)
	go func() {
		defer func() { _ = resp.Body.Close(); close(ch) }()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok && d != "{}" {
				var e entry
				if json.Unmarshal([]byte(d), &e) == nil {
					ch <- e
				}
			}
		}
	}()
	return ch
}

// until collects events up to and including the first of kind.
func until(t *testing.T, ch <-chan entry, kind string) []entry {
	t.Helper()
	var got []entry
	timeout := time.After(15 * time.Second)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("stream ended before %q; got %+v", kind, got)
			}
			got = append(got, e)
			if e.Kind == kind {
				return got
			}
		case <-timeout:
			t.Fatalf("timeout waiting for %q; got %+v", kind, got)
		}
	}
}

func kinds(es []entry) string {
	var k []string
	for _, e := range es {
		k = append(k, e.Kind)
	}
	return strings.Join(k, ",")
}

// ---- security ----

func TestSecurityAuth(t *testing.T) {
	ts := newServer(t)
	get := func(path string, mod func(*http.Request)) *http.Response {
		req, _ := http.NewRequest("GET", ts.base+path, nil)
		if mod != nil {
			mod(req)
		}
		resp, err := ts.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	if r := get("/api/projects", nil); r.StatusCode != 401 {
		t.Errorf("no cookie: %d", r.StatusCode)
	}
	if r := get("/", nil); r.StatusCode != 401 || r.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("no cookie page: %d csp=%q", r.StatusCode, r.Header.Get("Content-Security-Policy"))
	}
	if r := get("/api/projects", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: ts.cookieName(), Value: "nope"}) }); r.StatusCode != 401 {
		t.Errorf("bad cookie: %d", r.StatusCode)
	}
	if r := get("/?t=nope", nil); r.StatusCode != 401 {
		t.Errorf("bad token: %d", r.StatusCode)
	}
	r := get("/?t="+ts.token, nil)
	if r.StatusCode != 303 || r.Header.Get("Location") != "/" {
		t.Fatalf("token login: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	ck := r.Cookies()
	if len(ck) != 1 || ck[0].Value != ts.token || !ck[0].HttpOnly || ck[0].SameSite != http.SameSiteStrictMode ||
		ck[0].Name != "cairn_desk_"+strconv.Itoa(ts.Port()) || ck[0].Path != "/" {
		t.Errorf("cookie = %+v", ck)
	}
	u, _ := url.Parse(ts.LaunchURL())
	if r := get("/?"+u.RawQuery, nil); r.StatusCode != 303 || len(r.Cookies()) != 1 {
		t.Errorf("launch code: %d", r.StatusCode)
	}
	if r := get("/?"+u.RawQuery, nil); r.StatusCode != 401 {
		t.Errorf("launch code reused: %d", r.StatusCode)
	}
	// DNS rebinding: right port, foreign name.
	if r := get("/api/projects", func(r *http.Request) { r.Host = "evil.example:" + u.Port(); r.AddCookie(ts.cookie()) }); r.StatusCode != 421 {
		t.Errorf("foreign host: %d", r.StatusCode)
	}
	if r := get("/api/projects", func(r *http.Request) { r.AddCookie(ts.cookie()) }); r.StatusCode != 200 {
		t.Errorf("cookie: %d", r.StatusCode)
	}
	if r := get("/", func(r *http.Request) { r.AddCookie(ts.cookie()) }); r.StatusCode != 200 {
		t.Errorf("page: %d", r.StatusCode)
	}
}

func TestSecurityWrites(t *testing.T) {
	ts := newServer(t)
	dir := t.TempDir()
	body := `{"path":` + strconvQuote(dir) + `}`
	post := func(mod func(*http.Request)) int {
		req, _ := http.NewRequest("POST", ts.base+"/api/projects", strings.NewReader(body))
		req.AddCookie(ts.cookie())
		req.Header.Set("Origin", ts.base)
		req.Header.Set("X-Cairn-Csrf", ts.csrf)
		req.Header.Set("Content-Type", "application/json")
		mod(req)
		resp, err := ts.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	cases := map[string]func(*http.Request){
		"no origin":         func(r *http.Request) { r.Header.Del("Origin") },
		"foreign origin":    func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") },
		"two origins":       func(r *http.Request) { r.Header.Add("Origin", ts.base) },
		"no csrf":           func(r *http.Request) { r.Header.Del("X-Cairn-Csrf") },
		"wrong csrf":        func(r *http.Request) { r.Header.Set("X-Cairn-Csrf", randHex(32)) },
		"token as csrf":     func(r *http.Request) { r.Header.Set("X-Cairn-Csrf", ts.token) },
		"cross-site fetch":  func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"form content type": func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") },
		"text/plain":        func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		"no cookie":         func(r *http.Request) { r.Header.Del("Cookie") },
	}
	for name, mod := range cases {
		want := 403
		if name == "no cookie" {
			want = 401
		}
		if got := post(mod); got != want {
			t.Errorf("%s: %d, want %d", name, got, want)
		}
	}
	if len(ts.store.projects()) != 0 {
		t.Fatal("a refused write was stored")
	}
	if got := post(func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin") }); got != 201 {
		t.Errorf("good write: %d", got)
	}
}

func TestSecurityApproveChannel(t *testing.T) {
	ts := newServer(t)
	ts.fake("claude")
	p := ts.addProject()
	var a, b sessionInfo
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}, &a)
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}, &b)
	secretOf := func(key string) string {
		var cfg struct {
			MCPServers map[string]struct{ Env map[string]string } `json:"mcpServers"`
		}
		raw, err := os.ReadFile(filepath.Join(ts.o.State, "run", key+".mcp.json"))
		if err != nil || json.Unmarshal(raw, &cfg) != nil {
			t.Fatalf("mcp config of %s: %v", key, err)
		}
		return cfg.MCPServers["cairn"].Env[envSecret]
	}
	sa, sb := secretOf(a.Key), secretOf(b.Key)
	if sa == "" || sa == sb {
		t.Fatalf("approve secrets must be per session: %q %q", sa, sb)
	}
	post := func(session string, mod func(*http.Request)) int {
		req, _ := http.NewRequest("POST", ts.base+"/internal/approve", strings.NewReader(`{"session":"`+session+`","tool_name":"Bash"}`))
		req.Header.Set("Content-Type", "application/json")
		mod(req)
		resp, err := ts.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	for name, mod := range map[string]func(*http.Request){
		"none":                   func(*http.Request) {},
		"cookie only":            func(r *http.Request) { r.AddCookie(ts.cookie()) },
		"page token":             func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+ts.token) },
		"other session's secret": func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+sb) },
		"from browser": func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+sa)
			r.Header.Set("Origin", ts.base)
		},
	} {
		if got := post(a.Key, mod); got != 401 {
			t.Errorf("%s: %d", name, got)
		}
	}
	if got := post("x", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+sa) }); got != 401 {
		t.Errorf("secret, unknown session: %d", got)
	}
}

func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

// ---- projects ----

func TestProjectsCRUD(t *testing.T) {
	ts := newServer(t)
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "relative/dir", filepath.Join(t.TempDir(), "missing"), file} {
		if code, b := ts.call("POST", "/api/projects", map[string]string{"path": bad}); code != 400 {
			t.Errorf("add %q: %d %s", bad, code, b)
		}
	}
	if code, _ := ts.call("POST", "/api/projects", map[string]any{"path": "/", "extra": 1}); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	dir := t.TempDir()
	var p Project
	ts.must(201, "POST", "/api/projects", map[string]string{"path": dir + string(filepath.Separator)}, &p)
	if p.Path != dir || p.Name != filepath.Base(dir) || p.ID == "" {
		t.Errorf("project = %+v", p)
	}
	ts.must(409, "POST", "/api/projects", map[string]string{"path": dir}, nil)
	var ps []Project
	ts.must(200, "GET", "/api/projects", nil, &ps)
	if len(ps) != 1 || ps[0].ID != p.ID {
		t.Fatalf("list = %+v", ps)
	}
	fi, err := os.Stat(filepath.Join(ts.o.State, stateFile))
	if err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("state file: %v %v", fi, err)
	}
	st, err := openStore(ts.o.State) // survives a restart
	if err != nil || len(st.projects()) != 1 {
		t.Fatalf("reload: %v %+v", err, st.projects())
	}
	ts.must(204, "DELETE", "/api/projects/"+p.ID, nil, nil)
	ts.must(404, "DELETE", "/api/projects/"+p.ID, nil, nil)
	ts.must(200, "GET", "/api/projects", nil, &ps)
	if len(ps) != 0 {
		t.Errorf("after remove: %+v", ps)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the folder itself must stay: %v", err)
	}
}

func TestStateDir(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		goos string
		env  map[string]string
		want string
	}{
		{"linux", nil, filepath.Join("/h", ".local", "state", "cairn-desk")},
		{"linux", map[string]string{"XDG_STATE_HOME": "/x"}, filepath.Join("/x", "cairn-desk")},
		{"linux", map[string]string{"XDG_STATE_HOME": "rel"}, filepath.Join("/h", ".local", "state", "cairn-desk")},
		{"darwin", nil, filepath.Join("/h", "Library", "Application Support", "cairn-desk")},
		{"windows", nil, filepath.Join("/h", "AppData", "Local", "cairn-desk")},
	}
	for _, c := range cases {
		got, err := StateDir(c.goos, env(c.env), "/h")
		if err != nil || got != c.want {
			t.Errorf("%s %v: %q %v, want %q", c.goos, c.env, got, err, c.want)
		}
	}
	if _, err := StateDir("linux", env(nil), ""); err == nil {
		t.Error("no home: want error")
	}
}

// ---- chat ----

func TestChatFlowWithFakeClaude(t *testing.T) {
	ts := newServer(t)
	ts.fake("claude")
	p := ts.addProject()
	var si sessionInfo
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}, &si)
	if !si.Running || si.Tool != "claude" {
		t.Fatalf("session = %+v", si)
	}
	ev := ts.stream(si.Key)
	ts.must(204, "POST", "/api/sessions/"+si.Key+"/send", map[string]string{"prompt": "hello"}, nil)
	got := until(t, ev, "turn-end")
	if kinds(got) != "user,text,tool,turn-end" || got[1].Text != "echo: hello" || got[2].Tool != "Bash" || got[1].SessionID != "sess-new" {
		t.Fatalf("events = %+v", got)
	}
	ts.must(400, "POST", "/api/sessions/"+si.Key+"/send", map[string]string{"prompt": ""}, nil)

	// The conversation is remembered for resume, titled by its first prompt.
	var ss struct {
		Running []sessionInfo
		Recent  []Recent
	}
	ts.must(200, "GET", "/api/projects/"+p.ID+"/sessions", nil, &ss)
	if len(ss.Running) != 1 || ss.Running[0].ID != "sess-new" || len(ss.Recent) != 1 ||
		ss.Recent[0].ID != "sess-new" || ss.Recent[0].Title != "hello" {
		t.Fatalf("sessions = %+v", ss)
	}
	ts.must(409, "DELETE", "/api/projects/"+p.ID, nil, nil) // still running

	// A page opened later replays the log; Last-Event-ID resumes after it.
	again := until(t, ts.stream(si.Key), "turn-end")
	if kinds(again) != kinds(got) {
		t.Errorf("replay = %s", kinds(again))
	}

	ts.must(204, "POST", "/api/sessions/"+si.Key+"/stop", nil, nil)
	ts.must(404, "GET", "/api/sessions/"+si.Key, nil, nil)
	if _, err := os.Stat(filepath.Join(ts.o.State, "run", si.Key+".mcp.json")); !os.IsNotExist(err) {
		t.Errorf("mcp config left after stop: %v", err)
	}

	// Resume passes the id.
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude", "resume": "sess-old"}, &si)
	ev = ts.stream(si.Key)
	ts.must(204, "POST", "/api/sessions/"+si.Key+"/send", map[string]string{"prompt": "again"}, nil)
	if got := until(t, ev, "turn-end"); got[1].SessionID != "sess-old" {
		t.Errorf("resumed events = %+v", got)
	}
	ts.must(400, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "agy"}, nil)
}

func TestApprovalRoundTripThroughMCP(t *testing.T) {
	for _, allow := range []bool{true, false} {
		ts := newServer(t)
		ts.fake("claude")
		p := ts.addProject()
		var si sessionInfo
		ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}, &si)

		cfgPath := filepath.Join(ts.o.State, "run", si.Key+".mcp.json")
		fi, err := os.Stat(cfgPath)
		if err != nil || fi.Mode().Perm()&0o077 != 0 {
			t.Fatalf("mcp config: %v %v", fi, err)
		}
		cfg, _ := os.ReadFile(cfgPath)
		if !strings.Contains(string(cfg), `"`+envSecret+`"`) || strings.Contains(string(cfg), ts.token) {
			t.Errorf("mcp config must carry the approve secret in env and never the page token: %s", cfg)
		}

		ev := ts.stream(si.Key)
		ts.must(204, "POST", "/api/sessions/"+si.Key+"/send", map[string]string{"prompt": "approve-me"}, nil)
		got := until(t, ev, "approval")
		a := got[len(got)-1]
		if a.Tool != "Bash" || string(a.Input) != `{"command":"ls"}` || a.ApprovalID == "" {
			t.Fatalf("approval = %+v", a)
		}
		var info sessionInfo
		ts.must(200, "GET", "/api/sessions/"+si.Key, nil, &info)
		if info.Pending != 1 {
			t.Errorf("pending = %d", info.Pending)
		}
		ts.must(409, "POST", "/api/sessions/"+si.Key+"/approve", map[string]any{"id": "a99", "allow": true}, nil)
		ts.must(204, "POST", "/api/sessions/"+si.Key+"/approve", map[string]any{"id": a.ApprovalID, "allow": allow}, nil)
		ts.must(409, "POST", "/api/sessions/"+si.Key+"/approve", map[string]any{"id": a.ApprovalID, "allow": allow}, nil)
		got = until(t, ev, "turn-end")
		want := `approve result: {"behavior":"deny","message":"The person denied this in cairn-desk."}`
		if allow {
			want = `approve result: {"behavior":"allow","updatedInput":{"command":"ls"}}`
		}
		if got[0].Kind != "approval-done" || (got[0].Text == "allowed") != allow || got[1].Text != want {
			t.Fatalf("after answer: %+v\nwant text %s", got, want)
		}
	}
}

func TestApprovalDeniedWhenSessionStops(t *testing.T) {
	ts := newServer(t)
	ts.fake("claude")
	p := ts.addProject()
	var si sessionInfo
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}, &si)
	ev := ts.stream(si.Key)
	ts.must(204, "POST", "/api/sessions/"+si.Key+"/send", map[string]string{"prompt": "approve-me"}, nil)
	until(t, ev, "approval")
	ts.must(204, "POST", "/api/sessions/"+si.Key+"/stop", nil, nil)
	got := until(t, ev, "exit")
	for _, e := range got {
		if e.Kind == "text" && strings.Contains(e.Text, "allow") {
			t.Fatalf("an unanswered approval was allowed: %+v", got)
		}
	}
}

func TestCodexApprovalThroughDesk(t *testing.T) {
	ts := newServer(t)
	ts.fake("codex")
	p := ts.addProject()
	var si sessionInfo
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "codex"}, &si)
	if si.ID != "thr-1" {
		t.Errorf("thread id = %q", si.ID)
	}
	ev := ts.stream(si.Key)
	ts.must(204, "POST", "/api/sessions/"+si.Key+"/send", map[string]string{"prompt": "run ls"}, nil)
	a := until(t, ev, "approval")
	ts.must(204, "POST", "/api/sessions/"+si.Key+"/approve", map[string]any{"id": a[len(a)-1].ApprovalID, "allow": true}, nil)
	got := until(t, ev, "turn-end")
	if kinds(got) != "approval-done,text,turn-end" || got[1].Text != "decision: accept" {
		t.Fatalf("events = %+v", got)
	}
}

// ---- MCP tool without a desk ----

func TestMCPApproveDeniesWithoutDesk(t *testing.T) {
	c := approveClient{http: http.DefaultClient}
	out, err := c.call(context.Background(), json.RawMessage(`{"tool_name":"Bash","input":{}}`))
	if err != nil || !strings.Contains(out, `"behavior":"deny"`) {
		t.Errorf("no env: %s %v", out, err)
	}
	c = approveClient{url: "http://127.0.0.1:1", secret: "s", session: "x", http: http.DefaultClient}
	out, _ = c.call(context.Background(), json.RawMessage(`{"tool_name":"Bash","input":{}}`))
	if !strings.Contains(out, `"behavior":"deny"`) {
		t.Errorf("desk down: %s", out)
	}
	c = approveClient{url: "http://evil.example", secret: "s", session: "x", http: http.DefaultClient}
	out, _ = c.call(context.Background(), json.RawMessage(`{"tool_name":"Bash","input":{}}`))
	if !strings.Contains(out, "loopback") {
		t.Errorf("non-loopback: %s", out)
	}
	out, _ = c.call(context.Background(), json.RawMessage(`{}`))
	if !strings.Contains(out, `"behavior":"deny"`) {
		t.Errorf("no tool_name: %s", out)
	}
}

func TestMCPApproveArgumentShapes(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, string(b))
		_, _ = w.Write([]byte(`{"allow":true}`))
	}))
	defer srv.Close()
	var logb bytes.Buffer
	c := approveClient{url: srv.URL, secret: "s", session: "k", http: srv.Client(), log: &logb}
	if !strings.HasPrefix(c.url, "http://127.0.0.1:") {
		t.Skip("httptest not on 127.0.0.1")
	}
	ok := map[string]string{
		"no tool_use_id": `{"tool_name":"Bash","input":{"command":"ls"}}`,
		"tool_use_id":    `{"tool_name":"Bash","input":{"command":"ls"},"tool_use_id":"tu1"}`,
		"extra fields":   `{"tool_name":"Bash","input":{"command":"ls"},"tool_use_id":"tu1","permission_suggestions":[],"x":1}`,
	}
	for name, args := range ok {
		out, err := c.call(context.Background(), json.RawMessage(args))
		if err != nil || out != `{"behavior":"allow","updatedInput":{"command":"ls"}}` {
			t.Errorf("%s: %s %v", name, out, err)
		}
	}
	n := len(got)
	for name, args := range map[string]string{
		"no tool_name":     `{"input":{"command":"ls"}}`,
		"no input":         `{"tool_name":"Bash"}`,
		"null input":       `{"tool_name":"Bash","input":null}`,
		"non-object input": `{"tool_name":"Bash","input":"ls"}`,
		"not an object":    `[]`,
	} {
		out, _ := c.call(context.Background(), json.RawMessage(args))
		if !strings.Contains(out, `"behavior":"deny"`) {
			t.Errorf("%s: %s", name, out)
		}
	}
	if len(got) != n {
		t.Errorf("a malformed call reached the desk: %v", got[n:])
	}
	if !strings.Contains(logb.String(), "without tool_name or input") {
		t.Errorf("malformed calls not logged: %q", logb.String())
	}
	big := `{"tool_name":"Write","input":{"content":"` + strings.Repeat("x", 40<<10) + `"}}`
	if out, _ := c.call(context.Background(), json.RawMessage(big)); out != `{"behavior":"allow"}` {
		t.Errorf("large input must not be echoed: %.80s", out)
	}
}

// TestShutdownWithBlockedChild: a child that stops reading stdin while a
// large prompt is being sent must not hold up the desk's exit.
func TestShutdownWithBlockedChild(t *testing.T) {
	exe, _ := os.Executable()
	s, err := New(Options{State: t.TempDir(), Claude: exe, Codex: exe, MCPCommand: []string{exe, "mcp"},
		Log: io.Discard, ChildEnv: []string{"DESK_FAKE=deaf"}, Toast: func(string, string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { _ = s.Serve(ctx); close(done) }()
	ts := &tserver{Server: s, t: t, base: s.baseURL(), client: &http.Client{Timeout: 20 * time.Second}}
	p := ts.addProject()
	var si sessionInfo
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}, &si)
	ss, _ := s.sess.get(si.Key)
	go func() { _ = s.sess.send(context.Background(), ss, strings.Repeat("x", maxPrompt)) }()
	time.Sleep(300 * time.Millisecond) // the write is blocked now
	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("desk shutdown hung behind a blocked child")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("shutdown took %v", d)
	}
}

// TestSessionLimits: concurrent starts never pass the running limit (the
// rest get 429 with a clear error), and ended sessions are pruned to the
// newest maxEnded.
func TestSessionLimits(t *testing.T) {
	oldR, oldE := maxRunning, maxEnded
	maxRunning, maxEnded = 3, 2
	t.Cleanup(func() { maxRunning, maxEnded = oldR, oldE })

	ts := newServer(t)
	ts.fake("claude")
	p := ts.addProject()
	type res struct {
		code int
		body string
	}
	results := make(chan res, 10)
	for range 10 {
		go func() {
			b, _ := json.Marshal(map[string]string{"tool": "claude"})
			req, _ := http.NewRequest("POST", ts.base+"/api/projects/"+p.ID+"/sessions", bytes.NewReader(b))
			req.AddCookie(ts.cookie())
			req.Header.Set("Origin", ts.base)
			req.Header.Set("X-Cairn-Csrf", ts.csrf)
			req.Header.Set("Content-Type", "application/json")
			resp, err := ts.client.Do(req)
			if err != nil {
				results <- res{0, err.Error()}
				return
			}
			rb, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			results <- res{resp.StatusCode, string(rb)}
		}()
	}
	n := map[int]int{}
	for range 10 {
		r := <-results
		c, b := r.code, r.body
		n[c]++
		if c == 429 && !strings.Contains(b, "at most 3 conversations") {
			t.Errorf("429 body = %s", b)
		}
	}
	if n[201] != 3 || n[429] != 7 {
		t.Fatalf("starts = %v, want 3×201 and 7×429", n)
	}
	ts.sess.stopAll()

	ts.fake("exit")
	for range 5 {
		var si sessionInfo
		ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}, &si)
		ss, _ := ts.sess.get(si.Key)
		<-ss.pumped
	}
	if got := len(ts.sess.list("")); got != 2 {
		t.Errorf("sessions kept after 5 ended = %d, want 2", got)
	}
}

// TestCSRFTokenIsIndependent: the CSRF value is its own random per-run
// secret, not something computable from the cookie token.
func TestCSRFTokenIsIndependent(t *testing.T) {
	ts := newServer(t)
	m := hmac.New(sha256.New, []byte(ts.token))
	m.Write([]byte("csrf"))
	derived := hex.EncodeToString(m.Sum(nil))
	if ts.csrf == derived || len(ts.csrf) != 64 || ts.csrf == ts.token {
		t.Fatalf("csrf %q is derived from the token", ts.csrf)
	}
	if other := newServer(t); other.csrf == ts.csrf {
		t.Fatal("csrf repeats across runs")
	}
	req, _ := http.NewRequest("POST", ts.base+"/api/projects", strings.NewReader(`{"path":"/"}`))
	req.AddCookie(ts.cookie())
	req.Header.Set("Origin", ts.base)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cairn-Csrf", derived)
	resp, err := ts.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("write with HMAC(token) as CSRF = %d, want 403", resp.StatusCode)
	}
}

// TestMCPApproveTimesOut: a desk that never answers denies after
// approveTimeout instead of holding the agent forever.
func TestMCPApproveTimesOut(t *testing.T) {
	old := approveTimeout
	approveTimeout = 200 * time.Millisecond
	t.Cleanup(func() { approveTimeout = old })
	block := make(chan struct{})
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(block); hs.Close() })
	c := approveClient{url: hs.URL, secret: "s", session: "x", http: http.DefaultClient}
	start := time.Now()
	out, err := c.call(context.Background(), json.RawMessage(`{"tool_name":"Bash","input":{}}`))
	if err != nil || !strings.Contains(out, `"behavior":"deny"`) || !strings.Contains(out, "nobody answered") || time.Since(start) > 5*time.Second {
		t.Errorf("hung desk: %s %v after %v", out, err, time.Since(start))
	}
}
