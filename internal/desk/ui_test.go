package desk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/desk/host"
	"github.com/mrqwer/cairn/v4/internal/webui"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// post makes a /ui write as the shared app does: a urlencoded form with
// the csrf field, from the page's origin.
func (ts *tserver) post(path string, fields map[string]string) (int, []byte) {
	ts.t.Helper()
	f := url.Values{"csrf": {ts.csrf}}
	for k, v := range fields {
		f.Set(k, v)
	}
	req, _ := http.NewRequest("POST", ts.base+path, strings.NewReader(f.Encode()))
	req.AddCookie(ts.cookie())
	req.Header.Set("Origin", ts.base)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := ts.client.Do(req)
	if err != nil {
		ts.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

// job posts and decodes a job, failing unless it is 200.
func (ts *tserver) job(path string, fields map[string]string) uiJob {
	ts.t.Helper()
	code, b := ts.post(path, fields)
	var j uiJob
	if code != 200 || json.Unmarshal(b, &j) != nil {
		ts.t.Fatalf("POST %s %v = %d %s", path, fields, code, b)
	}
	return j
}

func (ts *tserver) state() uiStateJSON {
	ts.t.Helper()
	var st uiStateJSON
	ts.must(200, "GET", "/ui/state", nil, &st)
	return st
}

func convIn(st uiStateJSON, id string) (uiConv, bool) {
	i := slices.IndexFunc(st.Convs, func(c uiConv) bool { return c.ID == id })
	if i < 0 {
		return uiConv{}, false
	}
	return st.Convs[i], true
}

// waitConv polls the state until conversation id satisfies ok.
func (ts *tserver) waitConv(id string, ok func(uiConv) bool) uiConv {
	ts.t.Helper()
	for range 200 {
		if c, found := convIn(ts.state(), id); found && ok(c) {
			return c
		}
		time.Sleep(25 * time.Millisecond)
	}
	ts.t.Fatalf("conversation %s never got there: %+v", id, ts.state().Convs)
	return uiConv{}
}

func (ts *tserver) mustSess(key string) *session {
	ts.t.Helper()
	ss, ok := ts.sess.get(key)
	if !ok {
		ts.t.Fatalf("no session %s", key)
	}
	return ss
}

func (ts *tserver) chat(id string) uiChatJSON {
	ts.t.Helper()
	var c uiChatJSON
	ts.must(200, "GET", "/ui/chat?conv="+url.QueryEscape(id), nil, &c)
	return c
}

// addUIProject adds dir from the page and returns its page id.
func (ts *tserver) addUIProject(dir string) string {
	ts.t.Helper()
	if j := ts.job("/ui/action/project.add", map[string]string{"path": dir}); j.Code != 0 {
		ts.t.Fatalf("project.add = %+v", j)
	}
	for _, p := range ts.state().Projects {
		if p.Root == dir {
			return p.ID
		}
	}
	ts.t.Fatalf("project %s not in the state", dir)
	return ""
}

func TestUIPageAndFiles(t *testing.T) {
	ts := newServer(t)
	code, page := ts.call("GET", "/", nil)
	for _, want := range []string{`src="` + webui.Path("app.js") + `"`, `<meta name="cairn-csrf" content="` + ts.csrf + `">`} {
		if code != 200 || !strings.Contains(string(page), want) {
			t.Errorf("page %d lacks %s", code, want)
		}
	}
	if strings.Contains(string(page), "/workspaces") {
		t.Error("the desk's page links cairn's classic pages")
	}
	for _, name := range []string{"app.js", "app.css", "js/core.js", "js/chat.js", "js/safe.js", "hub/inbox.js", "cairn.svg"} {
		p := webui.Path(name)
		req, _ := http.NewRequest("GET", ts.base+p, nil)
		req.AddCookie(ts.cookie())
		resp, err := ts.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || string(b) != string(webui.ByHash[strings.TrimPrefix(p, "/static/")].Body) {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
	ts.must(404, "GET", "/static/js/core.0000000000.js", nil, nil)
	ts.must(200, "GET", "/sw.js", nil, nil)
	// No cookie, no app.
	resp, err := http.Get(ts.base + webui.Path("app.js"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("app.js without the cookie = %d", resp.StatusCode)
	}
	var st uiStateJSON
	ts.must(200, "GET", "/ui/state", nil, &st)
	b, _ := json.Marshal(st.Caps)
	for _, want := range []string{`"screen":false`, `"tmux":false`, `"approvals_cards":true`, `"queue":true`, `"desk":true`, `"agents.new"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("caps %s lack %s", b, want)
		}
	}
	// What needs tmux is not served.
	ts.must(404, "GET", "/ui/screen?conv=x", nil, nil)
}

func TestUIWritesNeedTheForm(t *testing.T) {
	ts := newServer(t)
	send := func(ct, body, origin string) int {
		req, _ := http.NewRequest("POST", ts.base+"/ui/seen", strings.NewReader(body))
		req.AddCookie(ts.cookie())
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.Header.Set("Content-Type", ct)
		req.Header.Set("X-Cairn-Csrf", ts.csrf) // the header alone is not enough here
		resp, err := ts.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	form := "application/x-www-form-urlencoded"
	for _, c := range []struct {
		name, ct, body, origin string
		want                   int
	}{
		{"form", form, "csrf=" + ts.csrf + "&conv=x", ts.base, 200},
		{"no csrf field", form, "conv=x", ts.base, 403},
		{"wrong csrf", form, "csrf=nope", ts.base, 403},
		{"two csrf", form, "csrf=" + ts.csrf + "&csrf=" + ts.csrf, ts.base, 403},
		{"json", "application/json", `{"csrf":"` + ts.csrf + `"}`, ts.base, 403},
		{"multipart", "multipart/form-data; boundary=x", "", ts.base, 403},
		{"foreign origin", form, "csrf=" + ts.csrf, "http://evil.example", 403},
		{"no origin", form, "csrf=" + ts.csrf, "", 403},
	} {
		if got := send(c.ct, c.body, c.origin); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestUIConversationWithFakeClaude(t *testing.T) {
	ts := newServer(t)
	ts.fake("claude")
	dir := t.TempDir()
	pid := ts.addUIProject(dir)
	if pid != strings.ToLower(filepath.Base(dir)) && !strings.HasPrefix(pid, "p") {
		t.Errorf("page id %q of %s", pid, dir)
	}
	if j := ts.job("/ui/action/project.add", map[string]string{"path": dir}); j.Code == 0 {
		t.Error("the same folder added twice")
	}
	// The preview says what will run; an unknown action or tool is refused.
	var pv uiPreviewDoc
	ts.must(200, "GET", "/ui/action/agents.new?project="+pid+"&tool=claude", nil, &pv)
	if !strings.Contains(pv.Command, "start claude") || !strings.Contains(pv.Command, dir) {
		t.Errorf("preview = %+v", pv)
	}
	ts.must(400, "GET", "/ui/action/agents.new?project="+pid+"&tool=agy", nil, nil)
	ts.must(400, "GET", "/ui/action/ws.open?project="+pid, nil, nil)
	if code, _ := ts.post("/ui/action/agents.new?project="+pid, map[string]string{"tool": "claude"}); code != 400 {
		t.Errorf("parameters in the query of a run = %d", code)
	}

	j := ts.job("/ui/action/agents.new", map[string]string{"project": pid, "tool": "claude"})
	if j.Code != 0 || !j.Done || j.Open == "" {
		t.Fatalf("agents.new = %+v", j)
	}
	key := j.Open
	c := ts.waitConv(key, func(c uiConv) bool { return c.State == "idle" })
	if c.Project != pid || c.Tool != "claude" || !c.Live {
		t.Errorf("conv = %+v", c)
	}
	if j := ts.job("/ui/send", map[string]string{"conv": key, "text": "hello\r\nthere"}); j.Code != 0 {
		t.Fatalf("send = %+v", j)
	}
	var got uiChatJSON
	for range 200 {
		if got = ts.chat(key); len(got.Msgs) >= 3 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(got.Msgs) < 3 || got.Msgs[0].Role != "user" || got.Msgs[0].Text != "hello\nthere" || got.Msgs[1].Text != "echo: hello\nthere" || got.Msgs[2].Kind != "tool_use" {
		t.Fatalf("chat = %+v", got.Msgs)
	}
	// Paging: the older page ends where the newer starts.
	var page uiChatJSON
	ts.must(200, "GET", "/ui/chat?conv="+key+"&n=1", nil, &page)
	if len(page.Msgs) != 1 || page.Prev == 0 {
		t.Fatalf("page = %+v", page)
	}
	ts.must(200, "GET", "/ui/chat?conv="+key+"&n=1&before="+strconv.FormatInt(page.Prev, 10), nil, &page)
	if len(page.Msgs) != 1 {
		t.Fatalf("older page = %+v", page)
	}
	ts.must(400, "GET", "/ui/chat?conv="+key+"&n=0", nil, nil)
	ts.must(404, "GET", "/ui/chat?conv=nope", nil, nil)
	ts.must(404, "GET", "/ui/chat?conv=../x", nil, nil)
	var tail struct {
		Lines []struct{ Role, Text string }
	}
	ts.must(200, "GET", "/ui/tail?conv="+key, nil, &tail)
	if len(tail.Lines) == 0 || tail.Lines[len(tail.Lines)-1].Text != "echo: hello there" {
		t.Errorf("tail = %+v", tail)
	}
	if c := ts.waitConv(key, func(c uiConv) bool { return c.State == "idle" }); c.Label != "hello there" {
		t.Errorf("label = %q", c.Label)
	}
	// Jobs list what ran.
	var jobs []uiJob
	ts.must(200, "GET", "/ui/jobs", nil, &jobs)
	if len(jobs) < 3 {
		t.Errorf("jobs = %+v", jobs)
	}

	// Stop: the session ends; its transcript-less row goes; a removed project
	// is refused while a conversation runs.
	if j := ts.job("/ui/action/project.remove", map[string]string{"project": pid}); j.Code == 0 {
		t.Error("project removed while a conversation runs")
	}
	if j := ts.job("/ui/action/agents.stop", map[string]string{"conv": key}); j.Code != 0 {
		t.Fatalf("stop = %+v", j)
	}
	if j := ts.job("/ui/send", map[string]string{"conv": key, "text": "x"}); j.Code == 0 {
		t.Error("sent to a stopped conversation")
	}
	// Ended, it stays listed and readable; resuming it replaces it.
	ts.waitConv(key, func(c uiConv) bool { return c.State == "stopped" })
	if ch := ts.chat(key); len(ch.Msgs) < 3 {
		t.Errorf("ended chat = %+v", ch.Msgs)
	}
	// Remembered too: once the desk forgets the ended session, the saved
	// row (claude-sess-new) is resumable.
	_ = ts.sess.stop(ts.mustSess(key))
	c = ts.waitConv("claude-sess-new", func(c uiConv) bool { return c.State == "stopped" })
	if j := ts.job("/ui/send", map[string]string{"conv": c.ID, "text": "x"}); j.Code == 0 || !strings.Contains(strings.Join(j.Lines, " "), "no live pane") {
		t.Errorf("send to a saved one = %+v", j)
	}
	j = ts.job("/ui/action/agents.resume", map[string]string{"conv": c.ID})
	if j.Code != 0 || j.Open == "" || j.Open == key {
		t.Fatalf("resume = %+v", j)
	}
	// While it runs again, the saved row is the running one.
	ts.waitConv(j.Open, func(c uiConv) bool { return c.Live })
	ts.job("/ui/send", map[string]string{"conv": j.Open, "text": "again"})
	ts.waitConv(j.Open, func(c uiConv) bool { return c.State == "idle" && strings.Contains(c.Label, "") })
	if _, ok := convIn(ts.state(), "claude-sess-new"); ok {
		t.Error("the saved row is listed next to the running one")
	}
	ts.must(200, "GET", "/ui/chat?conv=claude-sess-new", nil, nil) // the old id still opens it
}

func TestUIApprovalCard(t *testing.T) {
	ts := newServer(t)
	ts.fake("claude")
	pid := ts.addUIProject(t.TempDir())
	key := ts.job("/ui/action/agents.new", map[string]string{"project": pid, "tool": "claude"}).Open
	ts.job("/ui/send", map[string]string{"conv": key, "text": "approve-me"})
	c := ts.waitConv(key, func(c uiConv) bool { return c.State == "waiting" })
	if !slices.Contains(c.Answers, "agents.approve") || c.Waiting != "permission" {
		t.Errorf("waiting conv = %+v", c)
	}
	if st := ts.state(); !slices.Contains(st.Needs, key) {
		t.Errorf("needs = %v", st.Needs)
	}
	ch := ts.chat(key)
	if len(ch.Approvals) != 1 || ch.Approvals[0].Tool != "Bash" || ch.Approvals[0].Command != "ls" {
		t.Fatalf("approvals = %+v", ch.Approvals)
	}
	code, b := ts.post("/ui/prompt", map[string]string{"conv": key, "verb": "approve"})
	var doc uiPromptDoc
	if code != 200 || json.Unmarshal(b, &doc) != nil || doc.Prompt != ch.Approvals[0].ID || doc.Command != "ls" {
		t.Fatalf("prompt = %d %s", code, b)
	}
	if code, _ := ts.post("/ui/prompt", map[string]string{"conv": key, "verb": "always"}); code != 400 {
		t.Errorf("verb always = %d", code)
	}
	if j := ts.job("/ui/answer", map[string]string{"conv": key, "verb": "approve", "prompt": doc.Prompt}); j.Code != 0 {
		t.Fatalf("answer = %+v", j)
	}
	if j := ts.job("/ui/answer", map[string]string{"conv": key, "verb": "deny", "prompt": doc.Prompt}); j.Code == 0 {
		t.Error("a second answer was taken")
	}
	ts.waitConv(key, func(c uiConv) bool { return c.State == "idle" })
	if ch := ts.chat(key); len(ch.Approvals) != 0 {
		t.Errorf("approvals after the answer = %+v", ch.Approvals)
	}
}

func TestShownText(t *testing.T) {
	if got := shownText("ls \u202egnp.\u200b\tx\n"); got != `ls \u202egnp.\u200b`+"\tx\n" {
		t.Errorf("shownText = %q", got)
	}
}

func TestUISavedConversationsAndAccounts(t *testing.T) {
	home := t.TempDir()
	cfg, data := filepath.Join(home, "cfg"), filepath.Join(home, "data")
	ts := newServerWith(t, Options{State: t.TempDir(), Home: home, Dirs: xdg.Dirs{Config: cfg, Data: data, Home: home}})
	ts.fake("claude")
	if err := os.MkdirAll(filepath.Join(cfg, "accounts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "accounts", "accounts.json"), []byte(`{"claude":["work"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// One transcript under the tool's own folder, one under the account's.
	writeLines(t, filepath.Join(home, ".claude", "projects", claudeDirName(dir), "c-1.jsonl"),
		claudeLine("c-1", dir, "fix the orders 500"),
		map[string]any{"type": "assistant", "sessionId": "c-1", "cwd": dir, "timestamp": "2026-12-01T09:00:01.000Z",
			"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "done: token=supersecretvalue123"}}}})
	writeLines(t, filepath.Join(data, "accounts", "claude", "work", "projects", claudeDirName(dir), "c-2.jsonl"), claudeLine("c-2", dir, "on work"))
	pid := ts.addUIProject(dir)

	var as struct{ Accounts []uiAccount }
	ts.must(200, "GET", "/ui/accounts", nil, &as)
	if len(as.Accounts) < 2 || as.Accounts[0].Name != "main" || as.Accounts[1].Name != "work" || as.Accounts[1].Tool != "claude" {
		t.Fatalf("accounts = %+v", as.Accounts)
	}
	st := ts.state()
	c1, ok1 := convIn(st, "claude-c-1")
	c2, ok2 := convIn(st, "claude-c-2")
	if !ok1 || !ok2 || c1.State != "stopped" || c1.Label != "fix the orders 500" || c1.Project != pid || c2.Account != "work" || !c1.Accounts {
		t.Fatalf("saved = %+v / %+v", c1, c2)
	}
	ch := ts.chat("claude-c-1")
	if len(ch.Msgs) != 2 || ch.Msgs[0].Text != "fix the orders 500" || strings.Contains(ch.Msgs[1].Text, "supersecretvalue123") {
		t.Fatalf("saved chat = %+v", ch.Msgs)
	}
	// Resume on its account; an unknown account is refused.
	if j := ts.job("/ui/action/agents.new", map[string]string{"project": pid, "tool": "claude", "account": "nope"}); j.Code == 0 {
		t.Error("unknown account taken")
	}
	j := ts.job("/ui/action/agents.resume", map[string]string{"conv": "claude-c-2"})
	if j.Code != 0 {
		t.Fatalf("resume = %+v", j)
	}
	if ss, ok := ts.sess.get(j.Open); !ok || ss.Account != "work" {
		t.Errorf("resumed on %+v", ss)
	} // A new conversation on a picked account.
	j = ts.job("/ui/action/agents.new", map[string]string{"project": pid, "tool": "claude", "account": "work"})
	if ss, ok := ts.sess.get(j.Open); j.Code != 0 || !ok || ss.Account != "work" {
		t.Errorf("new on work: %+v", j)
	}
}

func TestUIBoardAndNotes(t *testing.T) {
	ts := newServer(t)
	pid := ts.addUIProject(t.TempDir())
	if j := ts.job("/ui/action/todo.add", map[string]string{"project": pid, "title": "write the tests"}); j.Code != 0 {
		t.Fatalf("todo.add = %+v", j)
	}
	b := ts.state().Projects[0].Board
	if b == nil || len(b.Next) != 1 || b.Next[0].Title != "write the tests" {
		t.Fatalf("board = %+v", b)
	}
	id := b.Next[0].ID
	ts.job("/ui/action/todo.start", map[string]string{"project": pid, "id": id})
	if b := ts.state().Projects[0].Board; len(b.Doing) != 1 {
		t.Fatalf("after start = %+v", b)
	}
	if code, _ := ts.post("/ui/action/todo.add", map[string]string{"project": pid, "title": ""}); code != 400 {
		t.Errorf("empty title = %d", code)
	}
	rev := ts.state().Projects[0].Board.NotesRev
	if j := ts.job("/ui/note", map[string]string{"project": pid, "base": rev, "text": "# notes\r\nhi"}); j.Code != 0 {
		t.Fatalf("note = %+v", j)
	}
	if b := ts.state().Projects[0].Board; b.Notes != "# notes\nhi" {
		t.Errorf("notes = %q", b.Notes)
	}
	if j := ts.job("/ui/note", map[string]string{"project": pid, "base": rev, "text": "stale"}); j.Code != 3 {
		t.Errorf("stale note = %+v", j)
	}
}

func TestUIChangesOfAFolder(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	ts := newServer(t)
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command(git, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pid := ts.addUIProject(dir)
	var c struct {
		Trees []struct {
			Files []struct{ Path, Status string }
		}
	}
	ts.must(200, "GET", "/ui/changes?project="+pid, nil, &c)
	if len(c.Trees) != 1 || len(c.Trees[0].Files) != 1 || c.Trees[0].Files[0].Path != "a.txt" {
		t.Fatalf("changes = %+v", c)
	}
	ts.must(404, "GET", "/ui/changes?project=nope", nil, nil)
}

func TestUIEventsOnChange(t *testing.T) {
	ts := newServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.base+"/events?screen=home", nil)
	req.AddCookie(ts.cookie())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %s", resp.Header.Get("Content-Type"))
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		ts.addUIProject(t.TempDir())
	}()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if sc.Text() == "event: changed" {
			return
		}
	}
	t.Fatal("no changed event")
}

// fakeHost is a terminal session host: one session, its queue and
// approvals in memory.
type fakeHost struct {
	mu        sync.Mutex
	info      HostInfo
	state     string
	queue     []HostItem
	approvals []HostApproval
	answered  map[string]bool
	n         int
	held      string
}

func (f *fakeHost) List() ([]HostInfo, error)         { return []HostInfo{f.info}, nil }
func (f *fakeHost) Dial(HostInfo) (hostClient, error) { return f, nil }
func (f *fakeHost) Send(_ context.Context, text, from string) (HostItem, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	it := HostItem{ID: "q" + strconv.Itoa(f.n), Text: text, From: from, At: time.Now()}
	f.queue = append(f.queue, it)
	return it, len(f.queue), nil
}
func (f *fakeHost) Queue(context.Context) ([]HostItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.queue), nil
}
func (f *fakeHost) Drop(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.queue, func(x HostItem) bool { return x.ID == id })
	if i < 0 {
		return errors.New("no such item")
	}
	f.queue = slices.Delete(f.queue, i, i+1)
	return nil
}
func (f *fakeHost) Move(_ context.Context, id string, pos int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.queue, func(x HostItem) bool { return x.ID == id })
	if i < 0 || pos >= len(f.queue) {
		return errors.New("no such item")
	}
	it := f.queue[i]
	f.queue = slices.Insert(slices.Delete(f.queue, i, i+1), pos, it)
	return nil
}
func (f *fakeHost) Status(context.Context) (HostStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return HostStatus{State: f.state, Conversation: "h-conv", QueueLen: len(f.queue), Held: f.held}, nil
}
func (f *fakeHost) Release(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) == 0 {
		return errors.New("host: nothing queued")
	}
	f.held, f.queue = "", f.queue[1:]
	return nil
}
func (f *fakeHost) Approvals(context.Context) ([]HostApproval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.approvals), nil
}
func (f *fakeHost) Answer(_ context.Context, id string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id == "early" {
		return errors.New("host: answer the earlier permission prompt first")
	}
	if f.answered[id] || !slices.ContainsFunc(f.approvals, func(a HostApproval) bool { return a.ID == id }) {
		return host.ErrAnswered
	}
	f.answered[id] = true
	f.approvals = nil
	f.state = "working"
	return nil
}

func TestUIHostedSessionQueueAndApproval(t *testing.T) {
	dir := t.TempDir()
	fh := &fakeHost{info: HostInfo{ID: "h1", Tool: "claude", Dir: dir, Started: time.Now()}, state: "working", answered: map[string]bool{}}
	ts := newServerWith(t, Options{State: t.TempDir(), Host: fh})
	pid := ts.addUIProject(dir)
	c := ts.waitConv("t-h1", func(c uiConv) bool { return c.State == "working" })
	if c.Project != pid || !c.Hosted || !c.Live {
		t.Fatalf("hosted = %+v", c)
	}
	if st := ts.state(); !slices.Contains(st.Working, "t-h1") {
		t.Errorf("working = %v", st.Working)
	}
	// UI messages queue up in order; the queue shows, moves and drops.
	for _, m := range []string{"first", "second", "third"} {
		j := ts.job("/ui/send", map[string]string{"conv": "t-h1", "text": m})
		if j.Code != 0 || !strings.Contains(strings.Join(j.Lines, " "), "queued") {
			t.Fatalf("send %s = %+v", m, j)
		}
	}
	q := ts.chat("t-h1").Queue
	if len(q) != 3 || q[0].Text != "first" || q[0].From != "ui" {
		t.Fatalf("queue = %+v", q)
	}
	ts.job("/ui/queue/move", map[string]string{"conv": "t-h1", "item": q[2].ID, "pos": "0"})
	ts.job("/ui/queue/drop", map[string]string{"conv": "t-h1", "item": q[1].ID})
	q = ts.chat("t-h1").Queue
	if len(q) != 2 || q[0].Text != "third" || q[1].Text != "first" {
		t.Fatalf("after move and drop = %+v", q)
	}
	if j := ts.job("/ui/queue/move", map[string]string{"conv": "t-h1", "item": q[0].ID, "pos": "-1"}); j.Code == 0 {
		t.Error("negative position taken")
	}
	// A draft in the terminal holds the queue: the note and the chat say so.
	fh.mu.Lock()
	fh.held = "unsent text in the terminal (3 characters typed at 14:02:31)"
	fh.mu.Unlock()
	j := ts.job("/ui/send", map[string]string{"conv": "t-h1", "text": "fourth"})
	if l := strings.Join(j.Lines, " "); j.Code != 0 || !strings.Contains(l, "queued at 3, held: unsent text in the terminal (3 characters typed at 14:02:31); send or clear it there, or Type anyway") {
		t.Fatalf("held send = %+v", j)
	}
	if h := ts.chat("t-h1").Held; h != "unsent text in the terminal (3 characters typed at 14:02:31)" {
		t.Fatalf("chat held = %q", h)
	}
	if j := ts.job("/ui/queue/release", map[string]string{"conv": "t-h1"}); j.Code != 0 {
		t.Fatalf("release = %+v", j)
	}
	if d := ts.chat("t-h1"); d.Held != "" || len(d.Queue) != 2 {
		t.Fatalf("after release: held %q queue %+v", d.Held, d.Queue)
	}
	// A permission request: a card; the first answer wins.
	fh.mu.Lock()
	fh.state, fh.approvals = "waits", []HostApproval{{ID: "a1", Tool: "Bash", Input: json.RawMessage(`{"command":"rm -rf \u202e/tmp/x"}`)}}
	fh.mu.Unlock()
	c = ts.waitConv("t-h1", func(c uiConv) bool { return c.State == "waiting" })
	if !slices.Contains(c.Answers, "agents.approve") {
		t.Errorf("waiting = %+v", c)
	}
	code, b := ts.post("/ui/prompt", map[string]string{"conv": "t-h1", "verb": "approve"})
	if code != 200 || !strings.Contains(string(b), `\\u202e`) {
		t.Errorf("prompt hides the bidi override: %d %s", code, b)
	}
	if j := ts.job("/ui/answer", map[string]string{"conv": "t-h1", "verb": "approve", "prompt": "a1"}); j.Code != 0 {
		t.Fatalf("answer = %+v", j)
	}
	if j := ts.job("/ui/answer", map[string]string{"conv": "t-h1", "verb": "approve", "prompt": "a1"}); j.Code == 0 || !strings.Contains(strings.Join(j.Lines, " "), "already answered") {
		t.Errorf("second answer = %+v", j)
	}
	if j := ts.job("/ui/answer", map[string]string{"conv": "t-h1", "verb": "approve", "prompt": "early"}); j.Code == 0 || strings.Contains(strings.Join(j.Lines, " "), "already answered") || !strings.Contains(strings.Join(j.Lines, " "), "earlier permission prompt") {
		t.Errorf("other answer error = %+v", j)
	}
	// Not the desk's: no stop from here.
	if code, _ := ts.post("/ui/action/agents.stop", map[string]string{"conv": "t-h1"}); code != 400 {
		t.Errorf("stop a hosted session = %d", code)
	}
	if code, _ := ts.post("/ui/queue/drop", map[string]string{"conv": "nope", "item": "q1"}); code != 200 {
		t.Errorf("drop on an unknown conv = %d", code)
	}
}
