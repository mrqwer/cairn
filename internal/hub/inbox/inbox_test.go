package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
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
	"github.com/mrqwer/cairn/v4/internal/hub/hubtest"
	"github.com/mrqwer/cairn/v4/internal/hub/notifypolicy"
)

var ctx = context.Background()

// serve mounts the inbox the way a host does (prefix stripped).
func serve(t *testing.T, x *Inbox) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("/api/hub/", http.StripPrefix("/api/hub", x))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts.URL + "/api/hub"
}

func do(t *testing.T, method, url string, body any, out any) int {
	t.Helper()
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		r = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		r = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, url, r)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s %s: %d %s", method, url, resp.StatusCode, data)
		}
	}
	return resp.StatusCode
}

type errBody struct{ Error string }

func TestHandlerRoundTrip(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	h.Join("fe1", "frontend")
	api := serve(t, New(Options{Env: be.Env}))

	var st status
	if c := do(t, "GET", api+"/status", nil, &st); c != 200 || !st.Joined || st.Member != "be1" || st.Role != "backend" || st.URL != h.URL {
		t.Fatalf("status %d %+v", c, st)
	}
	var me client.Me
	if c := do(t, "GET", api+"/me", nil, &me); c != 200 || me.Member != "be1" || me.Agent {
		t.Fatalf("me %d %+v (must be the person token)", c, me)
	}
	var ms []client.Member
	if do(t, "GET", api+"/members", nil, &ms); len(ms) != 3 {
		t.Fatalf("members %+v", ms)
	}

	bug, err := qa.Person.Create(ctx, client.NewHandoff{To: "backend", Title: "500 on /cart", Kind: handoff.KindBug, Spec: hubtest.Spec, Ref: "SHOP-42"})
	if err != nil {
		t.Fatal(err)
	}
	var vs []client.View
	if c := do(t, "GET", api+"/handoffs", nil, &vs); c != 200 || len(vs) != 1 || vs[0].ID != bug.ID || vs[0].WaitingOn != "backend" {
		t.Fatalf("inbox %d %+v", c, vs)
	}
	if c := do(t, "GET", api+"/handoffs?filter=all", nil, &vs); c != 200 || len(vs) != 1 {
		t.Fatalf("all %d %+v", c, vs)
	}
	var e errBody
	if c := do(t, "GET", api+"/handoffs?filter=bogus", nil, &e); c != 400 || !strings.Contains(e.Error, "filter") {
		t.Fatalf("bad filter %d %+v", c, e)
	}
	var v client.View
	if c := do(t, "GET", api+"/handoffs/"+bug.ID, nil, &v); c != 200 || v.Ref != "SHOP-42" {
		t.Fatalf("get %d %+v", c, v)
	}
	if c := do(t, "GET", api+"/handoffs/999", nil, &e); c != 404 {
		t.Fatalf("missing %d", c)
	}

	// The person opens a decision point: it goes to the sender's person.
	msg := handoff.Message{Op: "open", PKind: "question", Class: "decision", Text: "Fix in API or UI?", Options: []string{"API", "UI"}}
	if c := do(t, "POST", api+"/handoffs/"+bug.ID+"/messages", msg, &v); c != 200 || len(v.Points) != 1 || v.Points[0].By.Agent || v.Receiver != "be1" || v.Points[0].Status != "needs-person" {
		t.Fatalf("post %d %+v", c, v)
	}
	// The hub's refusals pass through with status and message.
	if c := do(t, "POST", api+"/handoffs/"+bug.ID+"/messages", handoff.Message{Op: "accept"}, &e); c != 409 || e.Error == "" {
		t.Fatalf("accept outside final call %d %+v", c, e)
	}
	if c := do(t, "POST", api+"/handoffs/"+bug.ID+"/messages", `{"op":"note","text":"x","sneaky":1}`, &e); c != 400 {
		t.Fatalf("unknown field %d %+v", c, e)
	}
	if c := do(t, "POST", api+"/handoffs/"+bug.ID+"/messages", `{"op":"note","text":"x"} {}`, &e); c != 400 {
		t.Fatalf("trailing data %d", c)
	}

	// A new handoff from the person.
	nh := client.NewHandoff{To: "frontend", Title: "Cart badge", Kind: handoff.KindSpec, Spec: hubtest.Spec, Parent: bug.ID, VerifyBy: "qa", Direct: true}
	if c := do(t, "POST", api+"/handoffs", nh, &v); c != 200 || v.From != "be1" || v.State != handoff.StateFinalCall {
		t.Fatalf("create %d %+v", c, v)
	}

	// Drafts: list, send (as the person), delete.
	st2 := drafts.ForState(be.State)
	d1, _ := st2.Save(drafts.Draft{Author: "be1", HandoffID: bug.ID, Msg: &handoff.Message{Op: "note", Text: "agent: repro in cart_test.go:12"}, Note: "review mode"})
	d2, _ := st2.Save(drafts.Draft{Author: "be1", New: &client.NewHandoff{To: "qa", Title: "please verify", Kind: handoff.KindVerify, Spec: "check"}})
	var ds []drafts.Draft
	if c := do(t, "GET", api+"/drafts", nil, &ds); c != 200 || len(ds) != 2 {
		t.Fatalf("drafts %d %+v", c, ds)
	}
	if do(t, "GET", api+"/status", nil, &st); st.Drafts != 2 {
		t.Fatalf("status drafts %+v", st)
	}
	if c := do(t, "POST", api+"/drafts/"+d1.ID+"/send", nil, &v); c != 200 || len(v.Msgs) != 2 || v.Msgs[1].By.Agent || v.Msgs[1].Text != "agent: repro in cart_test.go:12" {
		t.Fatalf("send %d %+v", c, v.Msgs)
	}
	if c := do(t, "POST", api+"/drafts/"+d1.ID+"/send", nil, &e); c != 409 {
		t.Fatalf("send twice %d", c)
	}
	if c := do(t, "POST", api+"/drafts/..%2Fx/send", nil, &e); c != 404 {
		t.Fatalf("bad id %d", c)
	}
	if c := do(t, "DELETE", api+"/drafts/"+d2.ID, nil, nil); c != 200 {
		t.Fatalf("delete %d", c)
	}
	if c := do(t, "DELETE", api+"/drafts/"+d2.ID, nil, &e); c != 404 {
		t.Fatalf("delete twice %d", c)
	}
	if c := do(t, "GET", api+"/drafts", nil, &ds); c != 200 || len(ds) != 0 {
		t.Fatalf("drafts after %d %+v", c, ds)
	}
}

func TestHandlerNotJoinedAndHubDown(t *testing.T) {
	state := t.TempDir()
	api := serve(t, New(Options{Env: hubcli.Env{StateDir: func() (string, error) { return state, nil }}}))
	var st status
	if c := do(t, "GET", api+"/status", nil, &st); c != 200 || st.Joined || !strings.Contains(st.Error, "not joined") {
		t.Fatalf("status %d %+v", c, st)
	}
	var e errBody
	if c := do(t, "GET", api+"/handoffs", nil, &e); c != 409 || !strings.Contains(e.Error, "hub join") {
		t.Fatalf("list %d %+v", c, e)
	}
	var ds []drafts.Draft
	if c := do(t, "GET", api+"/drafts", nil, &ds); c != 200 || len(ds) != 0 {
		t.Fatalf("drafts without hub %d", c)
	}

	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL
	dead.Close()
	_ = hubcli.SaveToken(state, hubcli.Token{URL: url, Member: "x", Person: "p", Agent: "a"})
	if c := do(t, "GET", api+"/handoffs", nil, &e); c != 502 {
		t.Fatalf("hub down %d %+v", c, e)
	}
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) set(t time.Time) { c.mu.Lock(); c.now = t; c.mu.Unlock() }

type toasts struct {
	mu  sync.Mutex
	got []string
}

func (s *toasts) add(title, text string) {
	s.mu.Lock()
	s.got = append(s.got, title+" | "+text)
	s.mu.Unlock()
}
func (s *toasts) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.got...)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRunNotifiesByPolicy(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	ck := &clock{now: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}
	ts := &toasts{}
	x := New(Options{Env: be.Env, Toast: ts.add, Now: ck.Now})
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		if err := x.Run(rctx); err != context.Canceled {
			t.Errorf("Run: %v", err)
		}
		close(done)
	}()
	defer func() { cancel(); <-done }()
	waitFor(t, "connected", func() bool { x.mu.Lock(); defer x.mu.Unlock(); return x.connected })

	// Due within a day: immediate.
	soon := ck.Now().Add(20 * time.Hour)
	a, err := qa.Person.Create(ctx, client.NewHandoff{To: "be1", Title: "hotfix\x1b[31m checkout", Kind: handoff.KindBug, Spec: hubtest.Spec, Due: &soon})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "immediate toast", func() bool { return len(ts.list()) == 1 })
	if got := ts.list()[0]; !strings.Contains(got, "due soon") || !strings.Contains(got, "#"+a.ID+" hotfix[31m checkout (from qa1)") {
		t.Fatalf("toast %q", got)
	}
	// No due: digest only.
	if _, err := qa.Person.Create(ctx, client.NewHandoff{To: "backend", Title: "slow search", Kind: handoff.KindBug, Spec: hubtest.Spec}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "unread 2", func() bool { n, _ := x.Unread(); return n == 2 })
	if n, u := x.Unread(); n != 2 || u != 1 || len(ts.list()) != 1 {
		t.Fatalf("unread %d urgent %d toasts %v", n, u, ts.list())
	}

	// Digest at 14:00.
	x.tick(ck.Now()) // schedules the next digest
	x.tick(time.Date(2026, 12, 24, 13, 59, 0, 0, time.UTC))
	if len(ts.list()) != 1 {
		t.Fatalf("digest too early: %v", ts.list())
	}
	x.tick(time.Date(2026, 12, 24, 14, 0, 30, 0, time.UTC))
	if got := ts.list(); len(got) != 2 || !strings.Contains(got[1], "1 update") || !strings.Contains(got[1], "slow search") {
		t.Fatalf("digest %v", got)
	}

	// Quiet hours: an urgent one is held until 09:00.
	ck.set(time.Date(2026, 12, 24, 22, 0, 0, 0, time.UTC))
	due := ck.Now().Add(5 * time.Hour)
	if _, err := qa.Person.Create(ctx, client.NewHandoff{To: "be1", Title: "night pager", Kind: handoff.KindBug, Spec: hubtest.Spec, Due: &due}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "held", func() bool { x.mu.Lock(); defer x.mu.Unlock(); return len(x.held) == 1 })
	x.tick(time.Date(2026, 12, 24, 23, 0, 0, 0, time.UTC))
	x.tick(time.Date(2026, 12, 25, 8, 59, 0, 0, time.UTC))
	if len(ts.list()) != 2 {
		t.Fatalf("toast in quiet hours: %v", ts.list())
	}
	x.tick(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	if got := ts.list(); len(got) != 3 || !strings.Contains(got[2], "1 waiting for you") || !strings.Contains(got[2], "night pager") {
		t.Fatalf("held flush %v", got)
	}

	// Opening the inbox clears the badge.
	api := serve(t, x)
	if c := do(t, "POST", api+"/seen", nil, nil); c != 200 {
		t.Fatal(c)
	}
	if n, u := x.Unread(); n != 0 || u != 0 {
		t.Fatalf("after seen %d %d", n, u)
	}
}

func TestRunWaitsUntilJoined(t *testing.T) {
	old := RetryMin
	RetryMin = 10 * time.Millisecond
	defer func() { RetryMin = old }()
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	state := t.TempDir()
	env := hubcli.Env{StateDir: func() (string, error) { return state, nil }}
	ts := &toasts{}
	x := New(Options{Env: env, Toast: ts.add, Notify: func() notifypolicy.Config { return notifypolicy.Config{} }})
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		if err := x.Run(rctx); err != context.Canceled {
			t.Errorf("Run: %v", err)
		}
		close(done)
	}()
	defer func() { cancel(); <-done }()
	waitFor(t, "error recorded", func() bool { x.mu.Lock(); defer x.mu.Unlock(); return strings.Contains(x.lastErr, "not joined") })
	tok, _ := hubcli.LoadToken(be.State)
	if err := hubcli.SaveToken(state, tok); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { x.mu.Lock(); defer x.mu.Unlock(); return x.connected })
	now := time.Now().Add(time.Hour)
	if _, err := qa.Person.Create(ctx, client.NewHandoff{To: "be1", Title: "t", Kind: handoff.KindBug, Spec: hubtest.Spec, Due: &now}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "toast", func() bool { return len(ts.list()) == 1 })
}

func TestClean(t *testing.T) {
	if got := clean("a\x1b[2J\u202eb\nc\x00", 100); got != "a[2Jb\nc" {
		t.Fatalf("%q", got)
	}
	if got := clean(strings.Repeat("é", 10), 5); got != "éééé…" {
		t.Fatalf("%q", got)
	}
}

// The assets are embedded, self-contained (no external URL: the hosts' CSP and offline use),
// never use innerHTML/eval, and the new-handoff form carries the spec template.
func TestStaticAssets(t *testing.T) {
	js, err := fs.ReadFile(Static(), "inbox.js")
	if err != nil {
		t.Fatal(err)
	}
	css, err := fs.ReadFile(Static(), "inbox.css")
	if err != nil {
		t.Fatal(err)
	}
	ext := regexp.MustCompile(`(?i)(https?:)?//[a-z0-9.-]+\.[a-z]{2,}|@import|url\(`)
	for name, b := range map[string][]byte{"inbox.js": js, "inbox.css": css} {
		if m := ext.Find(b); m != nil {
			t.Errorf("%s references %q", name, m)
		}
	}
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "eval(", "new Function", "document.write", ".style."} {
		if bytes.Contains(js, []byte(bad)) {
			t.Errorf("inbox.js uses %s", bad)
		}
	}
	// accept and decide carry the revision on screen; a person can reopen a settled point.
	for _, want := range []string{"window.cairnInbox", "mount", "createTextNode", "op: 'accept', rev: rev.n", "op: 'decide', point: p.id, text: o, rev: lastRev(v)",
		"op: 'reopen', point: p.id", "Spec changed — re-read", "op: 'claim'"} {
		if !bytes.Contains(js, []byte(want)) {
			t.Errorf("inbox.js lacks %s", want)
		}
	}
	for _, s := range handoff.TemplateSections {
		if !bytes.Contains(js, []byte("# "+s)) {
			t.Errorf("template lacks section %q", s)
		}
	}
	if !bytes.HasPrefix(bytes.TrimSpace(css), []byte("/*")) || !bytes.Contains(css, []byte(".ci{")) {
		t.Error("inbox.css not scoped under .ci")
	}
}

// run starts x.Run and returns its stop.
func run(t *testing.T, x *Inbox) func() {
	t.Helper()
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		if err := x.Run(rctx); err != context.Canceled {
			t.Errorf("Run: %v", err)
		}
		close(done)
	}()
	waitFor(t, "connected", func() bool { x.mu.Lock(); defer x.mu.Unlock(); return x.connected })
	return func() { cancel(); <-done }
}

func TestRestartCatchesUpOnce(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	stateFile := filepath.Join(t.TempDir(), "sub", "inbox.json")
	ck := &clock{now: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}
	ts := &toasts{}
	opts := Options{Env: be.Env, Toast: ts.add, Now: ck.Now, StateFile: stateFile}
	create := func(title string, due *time.Time) {
		t.Helper()
		if _, err := qa.Person.Create(ctx, client.NewHandoff{To: "be1", Title: title, Kind: handoff.KindBug, Spec: hubtest.Spec, Due: due}); err != nil {
			t.Fatal(err)
		}
	}

	// First run: one live event, stored.
	x1 := New(opts)
	stop := run(t, x1)
	create("first", nil)
	waitFor(t, "first event", func() bool { n, _ := x1.Unread(); return n == 1 })
	stop()
	if fi, err := os.Stat(stateFile); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v %v", fi, err)
	}

	// While down: two events, one of them urgent.
	soon := ck.Now().Add(time.Hour)
	create("second", &soon)
	create("third", nil)

	x2 := New(opts)
	stop = run(t, x2)
	waitFor(t, "catch-up toast", func() bool { return len(ts.list()) == 1 })
	got := ts.list()[0]
	if !strings.Contains(got, "2 update(s) while you were away") || !strings.Contains(got, "second") || !strings.Contains(got, "third") || strings.Contains(got, "first") {
		t.Fatalf("catch-up toast %q", got)
	}
	// The badge on start is what waits on me (all three), the urgent one due within a day;
	// the missed events of those handoffs do not count twice.
	if n, u := x2.Unread(); n != 3 || u != 1 {
		t.Fatalf("unread %d urgent %d", n, u)
	}
	// Live events after the catch-up are normal again.
	due := ck.Now().Add(2 * time.Hour)
	create("live", &due)
	waitFor(t, "live toast", func() bool { return len(ts.list()) == 2 })
	if got := ts.list()[1]; !strings.Contains(got, "due soon") || !strings.Contains(got, "live") {
		t.Fatalf("live toast %q", got)
	}
	stop()

	// Third run: nothing missed, nothing toasted again.
	x3 := New(opts)
	stop = run(t, x3)
	time.Sleep(3 * CatchUpQuiet)
	stop()
	if n, _ := x3.Unread(); n != 4 || len(ts.list()) != 2 {
		t.Fatalf("caught up twice: unread %d toasts %v", n, ts.list())
	}
}

func TestCatchUpRespectsQuietHours(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	stateFile := filepath.Join(t.TempDir(), "inbox.json")
	ck := &clock{now: time.Date(2026, 12, 24, 22, 0, 0, 0, time.UTC)}
	ts := &toasts{}
	opts := Options{Env: be.Env, Toast: ts.add, Now: ck.Now, StateFile: stateFile}
	x1 := New(opts)
	stop := run(t, x1)
	_, _ = qa.Person.Create(ctx, client.NewHandoff{To: "be1", Title: "a", Kind: handoff.KindBug, Spec: hubtest.Spec})
	waitFor(t, "event", func() bool { n, _ := x1.Unread(); return n == 1 })
	stop()
	_, _ = qa.Person.Create(ctx, client.NewHandoff{To: "be1", Title: "missed at night", Kind: handoff.KindBug, Spec: hubtest.Spec})

	x2 := New(opts)
	stop = run(t, x2)
	defer stop()
	waitFor(t, "waiting counted", func() bool { n, _ := x2.Unread(); return n == 2 })
	time.Sleep(3 * CatchUpQuiet)
	if len(ts.list()) != 0 {
		t.Fatalf("toast in quiet hours: %v", ts.list())
	}
	x2.tick(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	if got := ts.list(); len(got) != 1 || !strings.Contains(got[0], "while you were away") || !strings.Contains(got[0], "missed at night") {
		t.Fatalf("after quiet: %v", got)
	}
}

// The default mode (hub.mode) is in status for the new-handoff form and fills a handoff posted
// without one; an explicit mode wins.
func TestHandlerDefaultMode(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("quinn", "qa")
	h.Join("bob", "backend")
	env := qa.Env
	env.DefaultMode = func() string { return "review" }
	api := serve(t, New(Options{Env: env}))
	var st struct{ Mode string }
	if do(t, "GET", api+"/status", nil, &st) != 200 || st.Mode != "review" {
		t.Fatalf("status mode %q", st.Mode)
	}
	for body, want := range map[string]handoff.Mode{"": handoff.ModeReview, "manual": handoff.ModeManual} {
		var v client.View
		nh := client.NewHandoff{To: "backend", Title: "t " + body, Kind: handoff.KindSpec, Spec: hubtest.Spec, Mode: handoff.Mode(body)}
		if code := do(t, "POST", api+"/handoffs", nh, &v); code != 201 && code != 200 || v.Mode != want {
			t.Fatalf("mode %q: %d %q", body, code, v.Mode)
		}
	}
}

// Send is bound to the draft the person read (its hash), and a draft file holding a person's
// op or another member's draft is refused (403), never posted.
func TestDraftSendChecks(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	api := serve(t, New(Options{Env: be.Env}))
	bug, err := qa.Person.Create(ctx, client.NewHandoff{To: "backend", Title: "x", Kind: handoff.KindBug, Spec: hubtest.Spec, Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	st := drafts.ForState(be.State)
	d, _ := st.Save(drafts.Draft{Author: "be1", HandoffID: bug.ID, Msg: &handoff.Message{Op: "note", Text: "ok"}})
	var e errBody
	if c := do(t, "POST", api+"/drafts/"+d.ID+"/send", map[string]string{"hash": "0000"}, &e); c != 409 || !strings.Contains(e.Error, "re-read") {
		t.Fatalf("stale hash %d %+v", c, e)
	}
	p := filepath.Join(be.State, "hub", "drafts", d.ID+".json")
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, bytes.Replace(b, []byte(`"note"`), []byte(`"accept"`), 1), 0o600)
	if c := do(t, "POST", api+"/drafts/"+d.ID+"/send", nil, &e); c != 403 {
		t.Fatalf("accept draft %d %+v", c, e)
	}
	_ = os.WriteFile(p, b, 0o600)
	var ds []drafts.Draft
	do(t, "GET", api+"/drafts", nil, &ds)
	var v client.View
	if c := do(t, "POST", api+"/drafts/"+d.ID+"/send", map[string]string{"hash": ds[0].Hash}, &v); c != 200 || v.State != handoff.StateFinalCall {
		t.Fatalf("send %d %+v", c, v.State)
	}
}

// The draft card shows every field Send posts (SEC I4): each json field of a new handoff and
// of a message an agent may draft is read by the card.
func TestDraftCardShowsEveryField(t *testing.T) {
	js, err := fs.ReadFile(Static(), "inbox.js")
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(js, []byte("async function renderDrafts"))
	j := bytes.Index(js, []byte("function renderNew"))
	card := string(js[i:j])
	tags := func(v any, prefix string, skip ...string) {
		rt := reflect.TypeOf(v)
		for k := range rt.NumField() {
			tag, _, _ := strings.Cut(rt.Field(k).Tag.Get("json"), ",")
			if tag == "" || slices.Contains(skip, tag) {
				continue
			}
			if !strings.Contains(card, prefix+tag) {
				t.Errorf("draft card does not show %s%s", prefix, tag)
			}
		}
	}
	tags(client.NewHandoff{}, "n.")
	tags(handoff.Message{}, "m.", "seq", "at", "by", "rev") // the hub sets these
	if !strings.Contains(card, "hash: d.hash") {
		t.Error("send does not carry the hash of the draft the person read")
	}
}

func shortPing(t *testing.T) {
	t.Helper()
	op, oc, or := PingEvery, ConnectedFor, RetryMin
	PingEvery, ConnectedFor, RetryMin = 20*time.Millisecond, 300*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { PingEvery, ConnectedFor, RetryMin = op, oc, or })
}

// status says connected only while /v1/me answers; a removed member is told to join again.
func TestStatusConnectedNeedsTheHub(t *testing.T) {
	shortPing(t)
	h := hubtest.New(t)
	be := h.Join("be1", "backend")
	x := New(Options{Env: be.Env, Notify: func() notifypolicy.Config { return notifypolicy.Config{} }})
	api := serve(t, x)
	stop := run(t, x)
	defer stop()
	var st status
	if do(t, "GET", api+"/status", nil, &st); !st.Connected {
		t.Fatalf("status %+v", st)
	}
	if err := hub.Remove(h.Dir, "be1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "removed", func() bool {
		do(t, "GET", api+"/status", nil, &st)
		return !st.Connected && strings.Contains(st.Error, "removed from hub") && strings.Contains(st.Error, "join again")
	})
}

func TestStatusNotConnectedWhenHubDown(t *testing.T) {
	shortPing(t)
	// A hub of our own we can stop.
	data := t.TempDir()
	hh, closeFn, err := hub.NewHandler(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	srv := httptest.NewServer(hh)
	code, err := hub.Invite(data, "be1", "backend", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	m, r, pt, at, err := (&client.Client{URL: srv.URL}).Join(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	_ = hubcli.SaveToken(state, hubcli.Token{URL: srv.URL, Member: m, Role: r, Person: pt, Agent: at})
	x := New(Options{Env: hubcli.Env{StateDir: func() (string, error) { return state, nil }}, Notify: func() notifypolicy.Config { return notifypolicy.Config{} }})
	api := serve(t, x)
	stop := run(t, x)
	defer stop()
	var st status
	if do(t, "GET", api+"/status", nil, &st); !st.Connected {
		t.Fatalf("status %+v", st)
	}
	srv.CloseClientConnections()
	srv.Close()
	waitFor(t, "not connected", func() bool { do(t, "GET", api+"/status", nil, &st); return !st.Connected && st.Error != "" })
}

// A running app follows `hub join` to another hub: new cursor, new counts, its events.
func TestFollowsHubSwitch(t *testing.T) {
	shortPing(t)
	h1, h2 := hubtest.New(t), hubtest.New(t)
	be := h1.Join("be1", "backend")
	qa1 := h1.Join("qa1", "qa")
	if _, err := qa1.Person.Create(ctx, client.NewHandoff{To: "be1", Title: "old hub", Kind: handoff.KindBug, Spec: hubtest.Spec}); err != nil {
		t.Fatal(err)
	}
	ts := &toasts{}
	x := New(Options{Env: be.Env, Toast: ts.add, StateFile: filepath.Join(t.TempDir(), "inbox.json"),
		Notify: func() notifypolicy.Config { return notifypolicy.Config{} }})
	stop := run(t, x)
	defer stop()
	waitFor(t, "badge on start", func() bool { n, _ := x.Unread(); return n == 1 })

	be2 := h2.Join("be2", "backend")
	qa2 := h2.Join("qa2", "qa")
	tok2, _ := hubcli.LoadToken(be2.State)
	if err := hubcli.SaveToken(be.State, tok2); err != nil { // hub join to h2 in the same state dir
		t.Fatal(err)
	}
	waitFor(t, "switched", func() bool { x.mu.Lock(); defer x.mu.Unlock(); return strings.HasPrefix(x.hub, h2.URL) && x.connected })
	if n, _ := x.Unread(); n != 0 {
		t.Fatalf("old hub's count kept: %d", n)
	}
	due := time.Now().Add(time.Hour)
	if _, err := qa2.Person.Create(ctx, client.NewHandoff{To: "be2", Title: "new hub", Kind: handoff.KindBug, Spec: hubtest.Spec, Due: &due}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "new hub's toast", func() bool { l := ts.list(); return len(l) == 1 && strings.Contains(l[0], "new hub") })
}

// A role handoff nobody took counts on start and is in filter=waiting ("Needs you"); with no
// digest times nothing is queued (the badge counts it).
func TestWaitingFilterAndNoDigest(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	for _, nh := range []client.NewHandoff{
		{To: "backend", Title: "role, direct", Kind: handoff.KindSpec, Spec: hubtest.Spec, Direct: true},
		{To: "backend", Title: "role", Kind: handoff.KindSpec, Spec: hubtest.Spec},
	} {
		if _, err := qa.Person.Create(ctx, nh); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := be.Person.Create(ctx, client.NewHandoff{To: "qa", Title: "mine, waits on qa", Kind: handoff.KindVerify, Spec: hubtest.Spec}); err != nil {
		t.Fatal(err)
	}
	x := New(Options{Env: be.Env, Notify: func() notifypolicy.Config { return notifypolicy.Config{} }})
	api := serve(t, x)
	var vs []client.View
	if c := do(t, "GET", api+"/handoffs?filter=waiting", nil, &vs); c != 200 || len(vs) != 2 {
		t.Fatalf("waiting %d %d", c, len(vs))
	}
	stop := run(t, x)
	defer stop()
	waitFor(t, "badge", func() bool { n, _ := x.Unread(); return n == 2 })
	for i := range 5 {
		if _, err := qa.Person.Create(ctx, client.NewHandoff{To: "be1", Title: fmt.Sprint("later ", i), Kind: handoff.KindSpec, Spec: hubtest.Spec}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "counted", func() bool { n, _ := x.Unread(); return n == 7 })
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.pending) != 0 {
		t.Fatalf("queued for a digest that never comes: %d", len(x.pending))
	}
}
