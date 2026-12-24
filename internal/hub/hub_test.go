package hub

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

var t0 = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

type testHub struct {
	t   *testing.T
	dir string
	s   *server
	ts  *httptest.Server

	mu  sync.Mutex
	now time.Time
}

func newTestHub(t *testing.T) *testHub {
	t.Helper()
	h := &testHub{t: t, dir: t.TempDir(), now: t0}
	h.start()
	return h
}

func (h *testHub) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *testHub) advance(d time.Duration) {
	h.mu.Lock()
	h.now = h.now.Add(d)
	h.mu.Unlock()
}

// start serves a fresh server on the data dir; the URL stays the same across restarts.
func (h *testHub) start() {
	h.t.Helper()
	s, err := newServer(h.dir, h.clock, log.New(io.Discard, "", 0))
	if err != nil {
		h.t.Fatal(err)
	}
	h.mu.Lock()
	h.s = s
	h.mu.Unlock()
	if h.ts == nil {
		h.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.mu.Lock()
			cur := h.s
			h.mu.Unlock()
			cur.handler().ServeHTTP(w, r)
		}))
		h.t.Cleanup(h.stop)
	}
}

func (h *testHub) stop() {
	h.s.close()
	h.ts.Close()
}

// restart is a process restart: the in-memory state goes, the files stay.
func (h *testHub) restart() {
	h.s.close()
	h.start()
}

// member invites and joins name; it returns the person and agent clients.
func (h *testHub) member(name, role string) (person, agent *client.Client) {
	h.t.Helper()
	code, err := Invite(h.dir, name, role, h.clock())
	if err != nil {
		h.t.Fatal(err)
	}
	c := &client.Client{URL: h.ts.URL}
	m, r, pt, at, err := c.Join(context.Background(), code)
	if err != nil {
		h.t.Fatal(err)
	}
	if m != name || r != role {
		h.t.Fatalf("joined as %s/%s", m, r)
	}
	return &client.Client{URL: h.ts.URL, Token: pt}, &client.Client{URL: h.ts.URL, Token: at}
}

// raw does one request and returns status and body.
func (h *testHub) raw(token, method, path string, body []byte) (int, string) {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.ts.URL+path, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func status(err error) int {
	var ae *client.APIError
	if errors.As(err, &ae) {
		return ae.Status
	}
	if err == nil {
		return 200
	}
	return -1
}

var ctx = context.Background()

const goodSpec = "# Context\nx\n# What is needed\nx\n# Contract\nx\n# Acceptance criteria\nx\n# Out of scope\nx\n"

func TestConfigCheck(t *testing.T) {
	d := t.TempDir()
	for _, c := range []struct {
		name string
		c    Config
		want string
	}{
		{"no data", Config{Listen: ":1", InsecureHTTP: true}, "--data is required"},
		{"plain refused", Config{Listen: ":1", Data: d}, "needs TLS"},
		{"cert without key", Config{Listen: ":1", Data: d, Cert: "c"}, "both --cert and --key"},
		{"cert and insecure", Config{Listen: ":1", Data: d, Cert: "c", Key: "k", InsecureHTTP: true}, "cannot be combined"},
		{"both plain modes", Config{Listen: "127.0.0.1:1", Data: d, InsecureHTTP: true, BehindProxy: true}, "choose one"},
		{"proxy on all interfaces", Config{Listen: ":8740", Data: d, BehindProxy: true}, "loopback only"},
		{"proxy on lan ip", Config{Listen: "192.168.1.5:8740", Data: d, BehindProxy: true}, "loopback only"},
		{"bad cert files", Config{Listen: ":1", Data: d, Cert: filepath.Join(d, "c"), Key: filepath.Join(d, "k")}, "no such file"},
		{"proxy loopback ok", Config{Listen: "127.0.0.1:8740", Data: d, BehindProxy: true}, ""},
		{"proxy localhost ok", Config{Listen: "localhost:8740", Data: d, BehindProxy: true}, ""},
		{"insecure ok", Config{Listen: ":8740", Data: d, InsecureHTTP: true}, ""},
	} {
		err := c.c.check()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: err %v, want %q", c.name, err, c.want)
		}
	}
	if err := Serve(ctx, Config{Listen: ":0", Data: d}); err == nil {
		t.Error("Serve started without TLS or a flag")
	}
}

func TestServeRunsAndStops(t *testing.T) {
	c, cancel := context.WithCancel(ctx)
	var logBuf syncBuf
	done := make(chan error, 1)
	go func() {
		done <- Serve(c, Config{Listen: "127.0.0.1:0", Data: t.TempDir(), InsecureHTTP: true, Log: &logBuf})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logBuf.String(), "serving http://127.0.0.1:") {
		if time.Now().After(deadline) {
			t.Fatalf("not serving: %q", logBuf.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not stop")
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestAuth(t *testing.T) {
	h := newTestHub(t)
	p, a := h.member("ann", "backend")
	for _, tok := range []string{"", "nope", "cairn_p_xxxxxxxx"} {
		if st, body := h.raw(tok, "GET", "/v1/me", nil); st != 401 || !strings.Contains(body, "token") {
			t.Errorf("token %q: %d %s", tok, st, body)
		}
	}
	me, err := p.Me(ctx)
	if err != nil || me != (client.Me{Member: "ann", Role: "backend"}) {
		t.Fatalf("person me %+v %v", me, err)
	}
	me, err = a.Me(ctx)
	if err != nil || me != (client.Me{Member: "ann", Role: "backend", Agent: true}) {
		t.Fatalf("agent me %+v %v", me, err)
	}
	ms, err := p.Members(ctx)
	if err != nil || len(ms) != 1 || ms[0].Name != "ann" {
		t.Fatalf("members %+v %v", ms, err)
	}
	// Token hashes only on disk.
	b, _ := os.ReadFile(filepath.Join(h.dir, membersFile))
	if strings.Contains(string(b), p.Token) || strings.Contains(string(b), a.Token) {
		t.Fatal("token stored in clear")
	}
	if fi, _ := os.Stat(filepath.Join(h.dir, membersFile)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("members.json mode %v", fi.Mode())
	}
	if err := Remove(h.dir, "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Me(ctx); status(err) != 401 {
		t.Fatalf("removed member: %v", err)
	}
	if err := Remove(h.dir, "ann"); err == nil {
		t.Fatal("removed twice")
	}
}

func TestAgentTokenForbidden(t *testing.T) {
	h := newTestHub(t)
	qa, qaAgent := h.member("quinn", "qa")
	be, beAgent := h.member("bob", "backend")
	if _, err := qaAgent.Create(ctx, client.NewHandoff{To: "backend", Title: "t", Kind: "bug", Spec: goodSpec}); status(err) != 403 {
		t.Fatalf("agent create: %v", err)
	}
	v, err := qa.Create(ctx, client.NewHandoff{To: "backend", Title: "t", Kind: "bug", Spec: goodSpec, Ref: "SHOP-42"})
	if err != nil {
		t.Fatal(err)
	}
	// No agent posts before a person of the role took the handoff.
	if _, err := beAgent.Post(ctx, v.ID, handoff.Message{Op: "note", Text: "x"}); status(err) != 409 {
		t.Fatalf("agent on an unclaimed role handoff: %v", err)
	}
	if _, err := be.Post(ctx, v.ID, handoff.Message{Op: "note", Text: "mine"}); err != nil {
		t.Fatal(err)
	}
	// The agent opens a decision point (allowed), then tries every person-only op.
	v, err = beAgent.Post(ctx, v.ID, handoff.Message{Op: "open", PKind: "question", Class: "decision", Text: "which?",
		Options: []string{"a", "b"}, Evidence: []handoff.Evidence{{Ref: "api/x.go:3"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []handoff.Message{
		{Op: "decide", Point: 1, Text: "a"}, {Op: "accept"}, {Op: "reject"}, {Op: "cancel"},
		{Op: "reopen", Point: 1}, {Op: "call", Point: 1},
	} {
		if _, err := beAgent.Post(ctx, v.ID, m); status(err) != 403 {
			t.Errorf("agent %s: %v", m.Op, err)
		}
		if _, err := qaAgent.Post(ctx, v.ID, m); status(err) != 403 {
			t.Errorf("sender agent %s: %v", m.Op, err)
		}
	}
	// A forged author in the body is ignored: the token decides.
	v, err = beAgent.Post(ctx, v.ID, handoff.Message{Op: "note", Text: "hi", By: handoff.Actor{Member: "bob"}})
	if err != nil || !v.Msgs[len(v.Msgs)-1].By.Agent {
		t.Fatalf("forged author: %+v %v", v.Msgs, err)
	}
	if _, err := be.Post(ctx, v.ID, handoff.Message{Op: "decide", Point: 1, Text: "a", Rev: 1}); err != nil {
		t.Fatalf("person decide: %v", err)
	}
	// A member not on either side cannot post.
	fe, _ := h.member("fay", "frontend")
	if _, err := fe.Post(ctx, v.ID, handoff.Message{Op: "note", Text: "x"}); status(err) != 403 {
		t.Fatalf("outsider: %v", err)
	}
}

func TestJoinCodes(t *testing.T) {
	h := newTestHub(t)
	anon := &client.Client{URL: h.ts.URL}
	code, err := Invite(h.dir, "ann", "backend", h.clock())
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 11 || code[5] != '-' {
		t.Fatalf("code %q", code)
	}
	// Typed in lowercase without the dash still works; a second use does not.
	if _, _, _, _, err := anon.Join(ctx, strings.ToLower(strings.ReplaceAll(code, "-", ""))); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := anon.Join(ctx, code); status(err) != 401 {
		t.Fatalf("reuse: %v", err)
	}
	// Expired after 24 h, and gone after that answer.
	code, _ = Invite(h.dir, "bob", "frontend", h.clock())
	h.advance(24*time.Hour + time.Second)
	if _, _, _, _, err := anon.Join(ctx, code); status(err) != 401 || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired: %v", err)
	}
	if m, _ := readMembers(h.dir); len(m.Invites) != 0 {
		t.Fatalf("expired invite kept: %+v", m.Invites)
	}
	// Rate limit: 5 attempts a minute per address.
	h.advance(time.Minute)
	for i := range 5 {
		if _, _, _, _, err := anon.Join(ctx, "AAAAA-AAAAA"); status(err) != 401 {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	code, _ = Invite(h.dir, "cy", "qa", h.clock())
	if _, _, _, _, err := anon.Join(ctx, code); status(err) != 429 {
		t.Fatalf("6th try: %v", err)
	}
	h.advance(time.Minute)
	if _, _, _, _, err := anon.Join(ctx, code); err != nil {
		t.Fatalf("after a minute: %v", err)
	}
}

func TestInviteNames(t *testing.T) {
	dir := t.TempDir()
	if _, err := Invite(dir, "ann", "design", t0); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, role, want string }{
		{"backend", "backend", "is a role name"},
		{"qa", "other", "is a role name"},
		{"design", "other", "is a role name"}, // a custom role in use
		{"bob", "ann", "is the name of invited member"},
		{"Bob", "qa", "lowercase"},
		{"bob", "Q A", "lowercase"},
		{"", "qa", "lowercase"},
	} {
		if _, err := Invite(dir, c.name, c.role, t0); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("invite %q/%q: %v, want %q", c.name, c.role, err, c.want)
		}
	}
	// Re-inviting a pending name replaces the invite.
	if _, err := Invite(dir, "ann", "design", t0); err != nil {
		t.Fatal(err)
	}
	if m, _ := readMembers(dir); len(m.Invites) != 1 {
		t.Fatalf("invites %+v", m.Invites)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 && fi.Mode().Perm() != 0o755 {
		t.Fatal(err)
	}
}

func TestSizeCapsAndMalformed(t *testing.T) {
	h := newTestHub(t)
	qa, _ := h.member("quinn", "qa")
	_, beAgent := h.member("bob", "backend")
	big := strings.Repeat("x", handoff.MaxSpec+1)
	if _, err := qa.Create(ctx, client.NewHandoff{To: "backend", Title: "t", Kind: "bug", Spec: big}); status(err) != 400 || !strings.Contains(err.Error(), "spec") {
		t.Fatalf("big spec: %v", err)
	}
	if _, err := qa.Create(ctx, client.NewHandoff{To: "backend", Title: "t", Kind: "task", Spec: "s"}); status(err) != 400 || !strings.Contains(err.Error(), "unknown kind") {
		t.Fatalf("unknown kind: %v", err)
	}
	if _, err := qa.Create(ctx, client.NewHandoff{To: "nobody", Title: "t", Kind: "bug", Spec: "s"}); status(err) != 400 || !strings.Contains(err.Error(), "neither a member nor a role") {
		t.Fatalf("unknown recipient: %v", err)
	}
	if _, err := qa.Create(ctx, client.NewHandoff{To: "backend", Title: "t", Kind: "bug", Spec: "s", VerifyBy: "x"}); status(err) != 400 {
		t.Fatalf("unknown verify_by: %v", err)
	}
	if _, err := qa.Create(ctx, client.NewHandoff{To: "backend", Title: "t", Kind: "bug", Spec: "s", Parent: "99"}); status(err) != 400 {
		t.Fatalf("unknown parent: %v", err)
	}
	if st, body := h.raw(qa.Token, "POST", "/v1/handoffs", []byte(`{"to":"backend","title":"t","kind":"bug","spec":"s","colour":1}`)); st != 400 || !strings.Contains(body, "unknown field") {
		t.Fatalf("unknown field: %d %s", st, body)
	}
	if st, body := h.raw(qa.Token, "POST", "/v1/handoffs", []byte(`{"to":`)); st != 400 || !strings.Contains(body, "bad JSON") {
		t.Fatalf("broken JSON: %d %s", st, body)
	}
	huge, _ := json.Marshal(client.NewHandoff{To: "backend", Title: "t", Kind: "bug", Spec: strings.Repeat("y", 2<<20)})
	if st, body := h.raw(qa.Token, "POST", "/v1/handoffs", huge); st != 413 {
		t.Fatalf("huge body: %d %s", st, body)
	}
	if vs, _ := qa.List(ctx, "all"); len(vs) != 0 {
		t.Fatalf("stored after refusals: %d", len(vs))
	}
	v, err := qa.Create(ctx, client.NewHandoff{To: "bob", Title: "t", Kind: "bug", Spec: goodSpec})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		m    handoff.Message
		want string
	}{
		{handoff.Message{Op: "open", PKind: "question", Class: "fact", Text: "q", Evidence: []handoff.Evidence{{Ref: "a.go", Note: strings.Repeat("n", 1025)}}}, "never file content"},
		{handoff.Message{Op: "shout", Text: "x"}, "unknown op"},
		{handoff.Message{Op: "open", PKind: "rant", Class: "fact", Text: "q", Evidence: []handoff.Evidence{{Ref: "a"}}}, "unknown point kind"},
		{handoff.Message{Op: "open", PKind: "question", Class: "fact", Text: "no evidence"}, "evidence"},
	} {
		if _, err := beAgent.Post(ctx, v.ID, c.m); status(err)/100 != 4 || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.m.Op, err, c.want)
		}
	}
	if got, _ := qa.Get(ctx, v.ID); len(got.Msgs) != 0 || len(got.Points) != 0 {
		t.Fatalf("stored after refusals: %+v", got.Msgs)
	}
	if _, err := qa.Get(ctx, "77"); status(err) != 404 {
		t.Fatalf("missing: %v", err)
	}
	if _, err := qa.Post(ctx, "77", handoff.Message{Op: "note", Text: "x"}); status(err) != 404 {
		t.Fatalf("missing post: %v", err)
	}
	if _, err := qa.List(ctx, "everything"); status(err) != 400 {
		t.Fatalf("bad filter: %v", err)
	}
}

// Review Focus 1: two members of a role answer the same handoff at once.
func TestRoleReceiverRace(t *testing.T) {
	for range 20 {
		h := newTestHub(t)
		qa, _ := h.member("quinn", "qa")
		b1, _ := h.member("bob", "backend")
		b2, _ := h.member("bea", "backend")
		v, err := qa.Create(ctx, client.NewHandoff{To: "backend", Title: "t", Kind: "bug", Spec: goodSpec})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, c := range []*client.Client{b1, b2} {
			wg.Go(func() {
				_, errs[i] = c.Post(ctx, v.ID, handoff.Message{Op: "open", PKind: "question", Class: "fact", Text: "mine?",
					Evidence: []handoff.Evidence{{Ref: "x.go"}}})
			})
		}
		wg.Wait()
		ok, conflict := -1, 0
		for i, err := range errs {
			switch status(err) {
			case 200:
				ok = i
			case 409:
				conflict++
			default:
				t.Fatalf("unexpected %v", err)
			}
		}
		if ok < 0 || conflict != 1 {
			t.Fatalf("errs %v", errs)
		}
		h.restart()
		got, _ := qa.Get(ctx, v.ID)
		if want := []string{"bob", "bea"}[ok]; got.Receiver != want || len(got.Msgs) != 1 || got.Msgs[0].By.Member != want {
			t.Fatalf("receiver %q msgs %+v, want %s", got.Receiver, got.Msgs, want)
		}
		h.stop()
	}
}

// sse reads one event stream into a channel of events.
type sse struct {
	resp  *http.Response
	ch    chan client.Event
	ids   chan string
	pings chan struct{}
}

func openSSE(t *testing.T, url, token, last string) *sse {
	t.Helper()
	req, _ := http.NewRequest("GET", url+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if last != "" {
		req.Header.Set("Last-Event-ID", last)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("events: %d", resp.StatusCode)
	}
	s := &sse{resp: resp, ch: make(chan client.Event, 100), ids: make(chan string, 100), pings: make(chan struct{}, 100)}
	t.Cleanup(func() { _ = resp.Body.Close() })
	go func() {
		sc := bufio.NewScanner(resp.Body)
		var id string
		for sc.Scan() {
			l := sc.Text()
			switch {
			case strings.HasPrefix(l, "id: "):
				id = l[4:]
			case strings.HasPrefix(l, ": ping"):
				s.pings <- struct{}{}
			case strings.HasPrefix(l, "data: "):
				var e client.Event
				if err := json.Unmarshal([]byte(l[6:]), &e); err == nil {
					s.ch <- e
					s.ids <- id
				}
			}
		}
		close(s.ch)
	}()
	return s
}

func (s *sse) next(t *testing.T) client.Event {
	t.Helper()
	select {
	case e := <-s.ch:
		<-s.ids
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return client.Event{}
}

func (s *sse) none(t *testing.T) {
	t.Helper()
	select {
	case e := <-s.ch:
		t.Fatalf("unexpected event %+v", e)
	case <-time.After(150 * time.Millisecond):
	}
}

// Review Focus 2: restart mid-discussion keeps everything; SSE resumes without duplicates.
func TestRestartAndResume(t *testing.T) {
	h := newTestHub(t)
	qa, qaAgent := h.member("quinn", "qa")
	be, beAgent := h.member("bob", "backend")
	ev := openSSE(t, h.ts.URL, qa.Token, "")
	v, err := qa.Create(ctx, client.NewHandoff{To: "bob", Title: "SHOP-42 cart total", Kind: "bug", Spec: goodSpec, Ref: "SHOP-42"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := beAgent.Post(ctx, v.ID, handoff.Message{Op: "open", PKind: "question", Class: "decision", Text: "round or floor?",
		Options: []string{"round", "floor"}, Evidence: []handoff.Evidence{{Ref: "cart/total.go:42"}}}); err != nil {
		t.Fatal(err)
	}
	e1 := ev.next(t) // needs-person to both persons
	if e1.Kind != "needs-person" || e1.Handoff != v.ID {
		t.Fatalf("event %+v", e1)
	}
	h.restart()
	ev2 := openSSE(t, h.ts.URL, qa.Token, "")
	ev2.none(t) // no replay without Last-Event-ID
	got, err := qa.Get(ctx, v.ID)
	if err != nil || len(got.Points) != 1 || got.Points[0].Status != "needs-person" || got.Ref != "SHOP-42" {
		t.Fatalf("after restart %+v %v", got, err)
	}
	if _, err := qaAgent.Me(ctx); err != nil {
		t.Fatalf("agent token after restart: %v", err)
	}
	if _, err := be.Post(ctx, v.ID, handoff.Message{Op: "decide", Point: 1, Text: "round", Rev: 1}); err != nil {
		t.Fatal(err)
	}
	// The decision closes the last point: final call to both.
	fc := ev2.next(t)
	if fc.Kind != "final-call" {
		t.Fatalf("event %+v", fc)
	}
	// A client that last saw e1 gets exactly the final call, once.
	ev3 := openSSE(t, h.ts.URL, qa.Token, itoa64(e1.ID))
	if e := ev3.next(t); e.ID != fc.ID {
		t.Fatalf("resume got %+v, want %d", e, fc.ID)
	}
	ev3.none(t)
	// New handoff ids continue after a restart.
	v2, err := qa.Create(ctx, client.NewHandoff{To: "bob", Title: "second", Kind: "bug", Spec: goodSpec})
	if err != nil || v2.ID != "2" {
		t.Fatalf("second id %q %v", v2.ID, err)
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

func TestEventsAddressingAndHeartbeat(t *testing.T) {
	old := Heartbeat
	Heartbeat = 50 * time.Millisecond
	t.Cleanup(func() { Heartbeat = old })
	h := newTestHub(t)
	qa, _ := h.member("quinn", "qa")
	b1, _ := h.member("bob", "backend")
	b2, _ := h.member("bea", "backend")
	fe, _ := h.member("fay", "frontend")
	streams := map[string]*sse{}
	for n, c := range map[string]*client.Client{"quinn": qa, "bob": b1, "bea": b2, "fay": fe} {
		streams[n] = openSSE(t, h.ts.URL, c.Token, "")
	}
	v, err := qa.Create(ctx, client.NewHandoff{To: "backend", Title: "t", Kind: "bug", Spec: goodSpec})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"bob", "bea"} {
		if e := streams[n].next(t); e.Kind != "new" || e.Handoff != v.ID || e.Title != "t" {
			t.Fatalf("%s got %+v", n, e)
		}
	}
	streams["quinn"].none(t)
	streams["fay"].none(t)
	// A fact point is not a notification.
	if _, err := b1.Post(ctx, v.ID, handoff.Message{Op: "open", PKind: "question", Class: "fact", Text: "which page?",
		Evidence: []handoff.Evidence{{Ref: "web/cart.tsx"}}}); err != nil {
		t.Fatal(err)
	}
	streams["quinn"].none(t)
	// Heartbeats arrive on an idle stream.
	select {
	case <-streams["fay"].pings:
	case <-time.After(2 * time.Second):
		t.Fatal("no heartbeat")
	}
	// A removed member's stream ends at the next heartbeat.
	if err := Remove(h.dir, "fay"); err != nil {
		t.Fatal(err)
	}
	select {
	case _, open := <-streams["fay"].ch:
		for open {
			_, open = <-streams["fay"].ch
		}
	case <-time.After(2 * time.Second):
		t.Fatal("removed member's stream still open")
	}
}

func TestBadLastEventID(t *testing.T) {
	h := newTestHub(t)
	qa, _ := h.member("quinn", "qa")
	req, _ := http.NewRequest("GET", h.ts.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+qa.Token)
	req.Header.Set("Last-Event-ID", "abc")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

// The team chain: backend → frontend direct spec with verify_by qa; "yes, if" accept
// completes it and the hub creates the verify child to qa.
func TestVerifyChild(t *testing.T) {
	h := newTestHub(t)
	qa, _ := h.member("quinn", "qa")
	be, _ := h.member("bob", "backend")
	fe, _ := h.member("fay", "frontend")
	qaEv := openSSE(t, h.ts.URL, qa.Token, "")
	beEv := openSSE(t, h.ts.URL, be.Token, "")
	bug, err := qa.Create(ctx, client.NewHandoff{To: "backend", Title: "cart total", Kind: "bug", Spec: goodSpec, Ref: "SHOP-42"})
	if err != nil {
		t.Fatal(err)
	}
	beEv.next(t) // new
	v, err := be.Create(ctx, client.NewHandoff{To: "fay", Title: "show rounded total", Kind: "spec", Spec: goodSpec,
		Contract: "openapi: 3.1.0", Parent: bug.ID, VerifyBy: "qa", Direct: true, Ref: "SHOP-42"})
	if err != nil {
		t.Fatal(err)
	}
	if v.State != handoff.StateFinalCall || v.WaitingOn != "fay" {
		t.Fatalf("direct: %s waiting on %q", v.State, v.WaitingOn)
	}
	h.advance(90 * time.Second)
	if got, _ := be.Get(ctx, v.ID); got.WaitingForSeconds != 90 {
		t.Fatalf("waiting %d", got.WaitingForSeconds)
	}
	done, err := fe.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 1, Text: "total shown with 2 decimals"})
	if err != nil {
		t.Fatal(err)
	}
	if done.State != handoff.StateCompleted || done.WaitingOn != "" || done.WaitingForSeconds != 0 {
		t.Fatalf("not completed: %+v", done.State)
	}
	if e := beEv.next(t); e.Kind != "closed" || e.Handoff != v.ID {
		t.Fatalf("backend got %+v", e)
	}
	e := qaEv.next(t)
	if e.Kind != "new" || e.Role != "qa" {
		t.Fatalf("qa got %+v", e)
	}
	child, err := qa.Get(ctx, e.Handoff)
	if err != nil {
		t.Fatal(err)
	}
	if child.Kind != handoff.KindVerify || child.Parent != v.ID || child.To != "qa" || child.From != "fay" || !child.Direct ||
		child.Revs[0].Contract != "openapi: 3.1.0" || len(child.Conditions) != 1 || child.Ref != "SHOP-42" ||
		!strings.Contains(child.Revs[0].Spec, "- [ ] total shown with 2 decimals") {
		t.Fatalf("child %+v", child)
	}
	inbox, _ := qa.List(ctx, "inbox")
	if len(inbox) != 1 || inbox[0].ID != child.ID {
		t.Fatalf("qa inbox %+v", inbox)
	}
	if _, err := qa.Post(ctx, child.ID, handoff.Message{Op: "accept", Rev: 1}); err != nil {
		t.Fatal(err)
	}
	if got, _ := qa.Get(ctx, child.ID); got.State != handoff.StateCompleted || got.Receiver != "quinn" {
		t.Fatalf("verify %s %q", got.State, got.Receiver)
	}
}

func TestViewAndLists(t *testing.T) {
	h := newTestHub(t)
	qa, _ := h.member("quinn", "qa")
	be, _ := h.member("bob", "backend")
	fe, _ := h.member("fay", "frontend")
	due := t0.Add(48 * time.Hour)
	a, _ := qa.Create(ctx, client.NewHandoff{To: "backend", Title: "a", Kind: "bug", Spec: "no sections"})
	h.advance(time.Minute)
	b, _ := qa.Create(ctx, client.NewHandoff{To: "bob", Title: "b", Kind: "bug", Spec: goodSpec, Due: &due})
	c, _ := fe.Create(ctx, client.NewHandoff{To: "qa", Title: "c", Kind: "verify", Spec: "check"})
	if len(a.Warnings) != 5 || len(b.Warnings) != 0 || a.WaitingOn != "backend" || b.WaitingOn != "bob" {
		t.Fatalf("warnings %v %v waiting %q %q", a.Warnings, b.Warnings, a.WaitingOn, b.WaitingOn)
	}
	ids := func(vs []client.View, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, v := range vs {
			out = append(out, v.ID)
		}
		return strings.Join(out, ",")
	}
	// Due first, then the longest waiting.
	if got := ids(be.List(ctx, "inbox")); got != b.ID+","+a.ID {
		t.Fatalf("bob inbox %s", got)
	}
	if got := ids(qa.List(ctx, "mine")); got != b.ID+","+a.ID+","+c.ID {
		t.Fatalf("quinn mine %s", got)
	}
	if got := ids(fe.List(ctx, "inbox")); got != "" {
		t.Fatalf("fay inbox %s", got)
	}
	if got := ids(fe.List(ctx, "all")); got != b.ID+","+a.ID+","+c.ID {
		t.Fatalf("all %s", got)
	}
	// A call point shows in the agenda.
	if _, err := be.Post(ctx, a.ID, handoff.Message{Op: "open", PKind: "objection", Class: "decision", Text: "scope?"}); err != nil {
		t.Fatal(err)
	}
	v, err := qa.Post(ctx, a.ID, handoff.Message{Op: "call", Point: 1})
	if err != nil || len(v.Agenda) != 1 || v.Agenda[0].Text != "scope?" {
		t.Fatalf("agenda %+v %v", v.Agenda, err)
	}
	// Once claimed by bob, the role handoff is not in another backend member's inbox.
	b2, _ := h.member("bea", "backend")
	if got := ids(b2.List(ctx, "inbox")); got != "" {
		t.Fatalf("bea inbox %s", got)
	}
}

func TestEventLogTrim(t *testing.T) {
	h := newTestHub(t)
	qa, _ := h.member("quinn", "qa")
	h.s.mu.Lock()
	for range keepEvents + keepEvents/10 + 5 {
		h.s.record(t0, client.Event{Event: handoff.Event{Kind: "closed", Handoff: "1", To: []string{"quinn"}}})
	}
	h.s.mu.Unlock()
	evs, err := loadEvents(h.dir)
	if err != nil || len(evs) > keepEvents+5 || evs[len(evs)-1].ID != int64(keepEvents+keepEvents/10+5) {
		t.Fatalf("log %d %v", len(evs), err)
	}
	h.restart()
	if h.s.lastEvent != int64(keepEvents+keepEvents/10+5) {
		t.Fatalf("last %d", h.s.lastEvent)
	}
	_ = qa
}

// members.json rewrites take an OS lock on members.lock: a file left by a crash does not
// block, a held lock does until it is released.
func TestMembersLock(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, lockFile)
	if err := os.WriteFile(p, []byte("123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Invite(dir, "ann", "qa", t0); err != nil {
		t.Fatalf("leftover lock file blocked: %v", err)
	}
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := fsx.Flock(f, fsx.LockEx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := Invite(dir, "bob", "qa", t0); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("invite ran under a held lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	_ = fsx.Flock(f, fsx.LockUn)
	_ = f.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if m, _ := readMembers(dir); len(m.Invites) != 2 {
		t.Fatalf("invites %+v", m.Invites)
	}
}

// One hub process per data dir: a second one refuses to start until the first is gone.
func TestOneHubPerDataDir(t *testing.T) {
	dir := t.TempDir()
	s1, err := newServer(dir, time.Now, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newServer(dir, time.Now, log.New(io.Discard, "", 0)); err == nil || !strings.Contains(err.Error(), "another hub") {
		t.Fatalf("second hub on the same data: %v", err)
	}
	err = Serve(ctx, Config{Listen: "127.0.0.1:0", Data: dir, InsecureHTTP: true, Log: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "another hub") {
		t.Fatalf("Serve on a served data dir: %v", err)
	}
	s1.close()
	s2, err := newServer(dir, time.Now, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("after the first stopped: %v", err)
	}
	s2.close()
}

func TestRenameRetry(t *testing.T) {
	busy := errors.New("sharing violation")
	calls := 0
	flaky := func(_, _ string) error {
		if calls++; calls < 3 {
			return busy
		}
		return nil
	}
	if err := renameRetry(flaky, func(err error) bool { return err == busy }, "a", "b"); err != nil || calls != 3 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
	calls = 0
	always := func(_, _ string) error { calls++; return busy }
	if err := renameRetry(always, func(err error) bool { return err == busy }, "a", "b"); err != busy || calls != 6 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
	calls = 0
	if err := renameRetry(always, func(error) bool { return false }, "a", "b"); err != busy || calls != 1 {
		t.Fatalf("non-retryable: %v after %d calls", err, calls)
	}
	if sharingViolation(busy) {
		t.Fatal("a plain error counted as a sharing violation")
	}
}

// Behind a proxy the join limit keys on the proxy-appended X-Forwarded-For entry; without
// --behind-proxy the header is ignored.
func TestJoinRateForwardedFor(t *testing.T) {
	for _, proxy := range []bool{false, true} {
		h := newTestHub(t)
		h.s.behindProxy = proxy
		try := func(xff string) int {
			req, _ := http.NewRequest("POST", h.ts.URL+"/v1/join", strings.NewReader(`{"code":"AAAAA-AAAAA"}`))
			req.Header.Set("X-Forwarded-For", xff)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		for i := range 5 {
			if st := try("6.6.6.6, 10.0.0." + strconv.Itoa(i%2+1)); st != 401 {
				t.Fatalf("proxy=%v try %d: %d", proxy, i, st)
			}
		}
		// Client .1 made 3 tries and .2 made 2: behind a proxy each still has room; without one
		// every try came from 127.0.0.1, so the 6th is refused whatever the header says.
		want := http.StatusTooManyRequests
		if proxy {
			want = http.StatusUnauthorized
		}
		if st := try("10.0.0.2"); st != want {
			t.Fatalf("proxy=%v: %d, want %d", proxy, st, want)
		}
		if proxy {
			for range 2 {
				try("10.0.0.2")
			}
			if st := try("10.0.0.2"); st != http.StatusTooManyRequests {
				t.Fatalf("proxy: 6th try of one client: %d", st)
			}
		}
		h.stop()
	}
}
