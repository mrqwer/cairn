//go:build e2e && linux

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuf is the terminal's output, read while the host writes it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// deskClient is the page's side of a desk: its cookie and CSRF token.
type deskClient struct {
	t          *testing.T
	base, csrf string
	c          *http.Client
}

func dialDesk(t *testing.T, printed string) *deskClient {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 15 * time.Second}
	resp, err := c.Get(printed)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	m := regexp.MustCompile(`name="cairn-csrf" content="([^"]+)"`).FindSubmatch(b)
	if m == nil {
		t.Fatalf("no csrf in the page: %d %.300s", resp.StatusCode, b)
	}
	u, _ := url.Parse(printed)
	return &deskClient{t: t, base: u.Scheme + "://" + u.Host, csrf: string(m[1]), c: c}
}

func (d *deskClient) get(path string, v any) {
	d.t.Helper()
	resp, err := d.c.Get(d.base + path)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || json.Unmarshal(b, v) != nil {
		d.t.Fatalf("GET %s = %d %s", path, resp.StatusCode, b)
	}
}

// job posts the form as the page does and returns the job's exit code.
func (d *deskClient) job(path string, fields map[string]string) (int, string) {
	d.t.Helper()
	f := url.Values{"csrf": {d.csrf}}
	for k, v := range fields {
		f.Set(k, v)
	}
	req, _ := http.NewRequest("POST", d.base+path, strings.NewReader(f.Encode()))
	req.Header.Set("Origin", d.base)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := d.c.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	var j struct {
		Code  int      `json:"code"`
		Lines []string `json:"lines"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(b, &j) != nil {
		d.t.Fatalf("POST %s %v = %d %s", path, fields, resp.StatusCode, b)
	}
	return j.Code, strings.Join(j.Lines, "\n")
}

type hostedConv struct {
	ID, State, Project, Label string
	Hosted                    bool
}

type hostedChat struct {
	Msgs []struct {
		Role, Text string
	}
	Approvals []struct{ ID, Command string }
	Queue     []struct{ ID, Text, From string }
}

// TestDeskHostedSession: claude (a fake) runs under `cairn-desk run` on a
// pty in its project folder. The desk lists it in the shared conversation
// list with its state; a message from the UI and one from `cairn-desk
// send` are queued in order and typed one turn after the other; the
// conversation's log is its chat; while a permission prompt is open the
// queue waits, can be reordered and trimmed from the UI, and the prompt is
// answered from the UI (a second answer is refused).
func TestDeskHostedSession(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fakehost")
	if out, err := exec.Command("go", "build", "-o", fake, "./testdata/fakehost").CombinedOutput(); err != nil {
		t.Fatalf("build the fake: %v\n%s", err, out)
	}
	d := startDesk(t, fake)
	ui := dialDesk(t, d.url)
	if code, out := ui.job("/ui/action/project.add", map[string]string{"path": d.proj}); code != 0 {
		t.Fatalf("project.add: %s", out)
	}

	term := &syncBuf{}
	run := exec.Command(deskPath, "run", "claude")
	run.Env, run.Dir, run.Stdout, run.Stderr = d.env, d.proj, term, term
	stdin, err := run.StdinPipe() // kept open: the terminal stays
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = run.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = run.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = run.Process.Kill()
		}
	})

	conv := func(want func(hostedConv) bool) hostedConv {
		t.Helper()
		var got hostedConv
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			var st struct{ Convs []hostedConv }
			ui.get("/ui/state", &st)
			for _, c := range st.Convs {
				if c.Hosted {
					got = c
					if want(c) {
						return c
					}
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("hosted conversation: last %+v; terminal:\n%s", got, term.String())
		return got
	}
	chat := func(id string) hostedChat {
		t.Helper()
		var c hostedChat
		ui.get("/ui/chat?conv="+url.QueryEscape(id), &c)
		return c
	}
	waitTerm := func(what string) {
		t.Helper()
		waitFor(t, what+" in the terminal", func() bool { return strings.Contains(term.String(), what) })
	}

	c := conv(func(c hostedConv) bool { return c.State == "idle" })
	if c.Project != "shop-api" || !strings.HasPrefix(c.ID, "t-") {
		t.Errorf("hosted row %+v: want project shop-api, id t-…", c)
	}
	// One from the page, one from the CLI: both queued, typed in that order.
	if code, out := ui.job("/ui/send", map[string]string{"conv": c.ID, "text": "first from ui"}); code != 0 || !strings.Contains(out, "queued") {
		t.Fatalf("send from the UI: %d %s", code, out)
	}
	send := exec.Command(deskPath, "send", ".", "second from cli")
	send.Env, send.Dir = d.env, d.proj
	if out, err := send.CombinedOutput(); err != nil {
		t.Fatalf("cairn-desk send: %v %s", err, out)
	}
	waitTerm("answer to second from cli")
	out := term.String()
	if i, j, k := strings.Index(out, `got: "first from ui"`), strings.Index(out, "answer to first from ui"), strings.Index(out, `got: "second from cli"`); i < 0 || i > j || j > k {
		t.Errorf("not one after the other (ui %d, its answer %d, cli %d):\n%s", i, j, k, out)
	}
	conv(func(c hostedConv) bool { return c.State == "idle" })
	// The conversation's log is its chat.
	waitFor(t, "the chat from the log", func() bool {
		var texts []string
		for _, m := range chat(c.ID).Msgs {
			texts = append(texts, m.Role+":"+m.Text)
		}
		j := strings.Join(texts, "|")
		return strings.Contains(j, "user:first from ui") && strings.Contains(j, "assistant:answer to second from cli")
	})

	// A permission prompt: the queue waits behind it.
	if code, out := ui.job("/ui/send", map[string]string{"conv": c.ID, "text": "perm rm -rf /tmp/x"}); code != 0 {
		t.Fatalf("send perm: %s", out)
	}
	conv(func(c hostedConv) bool { return c.State == "waiting" })
	for _, m := range []string{"q1", "q2"} {
		if code, out := ui.job("/ui/send", map[string]string{"conv": c.ID, "text": m}); code != 0 {
			t.Fatalf("send %s: %s", m, out)
		}
	}
	ch := chat(c.ID)
	if len(ch.Approvals) != 1 || ch.Approvals[0].Command != "rm -rf /tmp/x" || len(ch.Queue) != 2 || ch.Queue[0].Text != "q1" {
		t.Fatalf("chat while waiting: %+v", ch)
	}
	if code, out := ui.job("/ui/queue/move", map[string]string{"conv": c.ID, "item": ch.Queue[1].ID, "pos": "0"}); code != 0 {
		t.Fatalf("move: %s", out)
	}
	if code, out := ui.job("/ui/queue/drop", map[string]string{"conv": c.ID, "item": ch.Queue[0].ID}); code != 0 {
		t.Fatalf("drop: %s", out)
	}
	if q := chat(c.ID).Queue; len(q) != 1 || q[0].Text != "q2" {
		t.Fatalf("queue after move and drop: %+v", q)
	}
	time.Sleep(time.Second)
	if strings.Contains(term.String(), `got: "q2"`) {
		t.Fatal("typed while the permission prompt was open")
	}
	ap := ch.Approvals[0].ID
	if code, out := ui.job("/ui/answer", map[string]string{"conv": c.ID, "verb": "approve", "prompt": ap}); code != 0 {
		t.Fatalf("approve: %s", out)
	}
	waitTerm("ran it")
	if code, _ := ui.job("/ui/answer", map[string]string{"conv": c.ID, "verb": "deny", "prompt": ap}); code == 0 {
		t.Error("a second answer was taken")
	}
	waitTerm("answer to q2")
	if strings.Contains(term.String(), `got: "q1"`) {
		t.Error("the dropped message was typed")
	}
}
