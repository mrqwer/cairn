package web

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/viewtest"
	"github.com/mrqwer/cairn/internal/workspace"
)

// fakeTicks is the broker's ticker on a clock the test moves: each
// tick(d) is a channel the test fires by hand.
type fakeTicks struct {
	mu      sync.Mutex
	live    map[time.Duration][]chan time.Time
	made    map[time.Duration]int
	stopped map[time.Duration]int
}

func newFakeTicks() *fakeTicks {
	return &fakeTicks{live: map[time.Duration][]chan time.Time{}, made: map[time.Duration]int{}, stopped: map[time.Duration]int{}}
}

func (f *fakeTicks) tick(d time.Duration) (<-chan time.Time, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := make(chan time.Time)
	f.live[d] = append(f.live[d], c)
	f.made[d]++
	var once sync.Once
	return c, func() {
		once.Do(func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.stopped[d]++
			for i, x := range f.live[d] {
				if x == c {
					f.live[d] = append(f.live[d][:i], f.live[d][i+1:]...)
					break
				}
			}
		})
	}
}

// fire delivers one tick to every running ticker of period d and reports
// how many took it. A ticker that does not take it within a second
// (its owner is gone) is skipped.
func (f *fakeTicks) fire(d time.Duration) int {
	f.mu.Lock()
	cs := append([]chan time.Time(nil), f.live[d]...)
	f.mu.Unlock()
	n := 0
	for _, c := range cs {
		select {
		case c <- time.Time{}:
			n++
		case <-time.After(time.Second):
		}
	}
	return n
}

func (f *fakeTicks) madeOf(d time.Duration) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.made[d]
}

func (f *fakeTicks) running(d time.Duration) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.live[d])
}

// waitUntil polls cond for up to 5 s.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// sseHome is a temp home with a watcher on a clock the test moves, and a
// broker over it on fake tickers that counts its polls.
type sseHome struct {
	h     *viewtest.Home
	clk   *atomic.Int64 // unix nanoseconds
	ticks *fakeTicks
	b     *broker
	polls *atomic.Int64
}

func newSSEHome(t *testing.T) *sseHome {
	t.Helper()
	h := viewtest.NewHome(t)
	clk := &atomic.Int64{}
	clk.Store(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC).UnixNano())
	now := func() time.Time { return time.Unix(0, clk.Load()) }
	ft := newFakeTicks()
	b := newBroker(view.NewWatcher(h.Env, now), now, ft.tick)
	polls := &atomic.Int64{}
	inner := b.poll
	b.poll = func(ctx context.Context, active view.ScreenID, detail bool) []view.ScreenID {
		polls.Add(1)
		return inner(ctx, active, detail)
	}
	return &sseHome{h: h, clk: clk, ticks: ft, b: b, polls: polls}
}

// second moves the clock a second and fires the poller's ticker.
func (s *sseHome) second() int {
	s.clk.Add(int64(time.Second))
	return s.ticks.fire(pollEvery)
}

// stream is one open /events response.
type stream struct {
	resp *http.Response
	r    *bufio.Reader
}

func openEvents(t *testing.T, l *live, query string) *stream {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+l.addr+"/events"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range l.cookie() {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("/events: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	checkHeaders(t, "/events", resp.Header)
	return &stream{resp: resp, r: bufio.NewReader(resp.Body)}
}

// next is the next message of s (its lines up to the blank line).
func (s *stream) next(t *testing.T) string {
	t.Helper()
	type res struct {
		msg string
		err error
	}
	c := make(chan res, 1)
	go func() {
		var b strings.Builder
		for {
			line, err := s.r.ReadString('\n')
			b.WriteString(line)
			if err != nil {
				c <- res{b.String(), err}
				return
			}
			if line == "\n" {
				c <- res{b.String(), nil}
				return
			}
		}
	}()
	select {
	case r := <-c:
		if r.err != nil {
			t.Fatalf("stream ended (%v) after %q", r.err, r.msg)
		}
		return r.msg
	case <-time.After(5 * time.Second):
		t.Fatal("no message within 5 s")
		return ""
	}
}

// ended reports whether s ends (EOF) within 5 s, skipping what is left.
func (s *stream) ended() bool {
	c := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, s.r); close(c) }()
	select {
	case <-c:
		return true
	case <-time.After(5 * time.Second):
		return false
	}
}

func startSSE(t *testing.T, sh *sseHome) *live {
	t.Helper()
	return startWith(t, Options{}, sh.h.Source(), func(s *Server) { s.events = sh.b })
}

func TestSSEChangedEvent(t *testing.T) {
	sh := newSSEHome(t)
	l := startSSE(t, sh)
	st := openEvents(t, l, "?screen=tasks")
	waitUntil(t, "the poller", func() bool { return sh.ticks.running(pollEvery) == 1 })
	sh.second() // the baseline
	sh.second()
	sh.h.AddProject(workspace.Project{ID: "api", Session: "api", Root: "/src/api", Status: workspace.StatusActive,
		Windows: []workspace.Window{{Key: "main", Panes: []workspace.Pane{{Title: "shell", Restart: "never"}}}}})
	sh.second()
	got := st.next(t)
	if !strings.HasPrefix(got, "event: changed\ndata: [") || !strings.Contains(got, `"workspaces"`) || !strings.HasSuffix(got, "]\n\n") {
		t.Fatalf("message %q, want event: changed naming workspaces", got)
	}
	// Only screen ids, never data: the project's id is not in it.
	if strings.Contains(got, "api") {
		t.Fatalf("event carries data: %q", got)
	}
	if want := "event: changed\ndata: [\"workspaces\",\"history\"]\n\n"; got != want {
		t.Fatalf("message %q, want %q", got, want)
	}
}

func TestNoPollsWithoutClients(t *testing.T) {
	sh := newSSEHome(t)
	l := startSSE(t, sh)
	for range 60 {
		sh.second()
	}
	if n := sh.polls.Load(); n != 0 || sh.ticks.madeOf(pollEvery) != 0 {
		t.Fatalf("no client, 60 s: %d polls, %d tickers", n, sh.ticks.madeOf(pollEvery))
	}
	st := openEvents(t, l, "")
	waitUntil(t, "the poller", func() bool { return sh.ticks.running(pollEvery) == 1 })
	for range 3 {
		sh.second()
	}
	waitUntil(t, "3 polls", func() bool { return sh.polls.Load() == 3 })
	// A second client shares the poller.
	st2 := openEvents(t, l, "")
	for range 2 {
		sh.second()
	}
	waitUntil(t, "5 polls", func() bool { return sh.polls.Load() == 5 })
	if sh.ticks.madeOf(pollEvery) != 1 {
		t.Fatalf("two clients: %d pollers, want 1", sh.ticks.madeOf(pollEvery))
	}
	_ = st.resp.Body.Close()
	_ = st2.resp.Body.Close()
	waitUntil(t, "the poller to stop", func() bool { return sh.ticks.running(pollEvery) == 0 })
	for range 60 {
		sh.second()
	}
	if n := sh.polls.Load(); n != 5 {
		t.Fatalf("after the last client left: %d polls, want 5", n)
	}
}

func TestNinthClientClosesOldest(t *testing.T) {
	sh := newSSEHome(t)
	l := startSSE(t, sh)
	var streams []*stream
	for i := range maxSSEClients {
		streams = append(streams, openEvents(t, l, ""))
		waitUntil(t, "client "+strconv.Itoa(i+1), func() bool { return sh.b.clients() == i+1 })
	}
	ninth := openEvents(t, l, "")
	waitUntil(t, "the ninth client", func() bool { return sh.ticks.running(heartbeatEvery) == maxSSEClients })
	if n := sh.b.clients(); n != maxSSEClients {
		t.Fatalf("%d clients, want %d", n, maxSSEClients)
	}
	// The oldest is told why it closes (its page then polls instead of
	// reconnecting and closing the next oldest), then ends.
	if got := streams[0].next(t); got != "event: closed\ndata: []\n\n" {
		t.Fatalf("oldest got %q", got)
	}
	if !streams[0].ended() {
		t.Fatal("the oldest stream stays open")
	}
	// The others go on: a heartbeat reaches the ninth and the second.
	sh.ticks.fire(heartbeatEvery)
	for _, st := range []*stream{streams[1], ninth} {
		if got := st.next(t); got != ": hb\n\n" {
			t.Fatalf("got %q, want a heartbeat", got)
		}
	}
}

func TestHeartbeat25s(t *testing.T) {
	if heartbeatEvery != 25*time.Second {
		t.Fatalf("heartbeat every %v, want 25 s", heartbeatEvery)
	}
	sh := newSSEHome(t)
	l := startSSE(t, sh)
	st := openEvents(t, l, "")
	waitUntil(t, "the heartbeat ticker", func() bool { return sh.ticks.running(heartbeatEvery) == 1 })
	for range 2 {
		if n := sh.ticks.fire(heartbeatEvery); n != 1 {
			t.Fatalf("heartbeat taken by %d", n)
		}
		if got := st.next(t); got != ": hb\n\n" {
			t.Fatalf("got %q, want %q", got, ": hb\n\n")
		}
	}
	_ = st.resp.Body.Close()
	waitUntil(t, "the heartbeat to stop", func() bool { return sh.ticks.running(heartbeatEvery) == 0 })
}

func TestSSENeedsToken(t *testing.T) {
	sh := newSSEHome(t)
	l := startSSE(t, sh)
	for _, hdr := range []map[string]string{nil, {"Cookie": "cairn_" + strconv.Itoa(l.port) + "=nope"}, {"Authorization": "Bearer nope"}} {
		resp, body := l.do(t, http.MethodGet, "/events", "", hdr, nil)
		if resp.StatusCode != http.StatusUnauthorized || body != unauthorizedPage {
			t.Errorf("%v: %d %q", hdr, resp.StatusCode, body)
		}
		checkHeaders(t, "/events 401", resp.Header)
	}
	if sh.b.clients() != 0 || sh.ticks.madeOf(pollEvery) != 0 {
		t.Fatalf("a refused client subscribed: %d clients", sh.b.clients())
	}
	resp, _ := l.do(t, http.MethodGet, "/events", "evil.example:"+strconv.Itoa(l.port), l.cookie(), nil)
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("wrong Host: %d", resp.StatusCode)
	}
	// HEAD answers the headers and holds nothing open.
	if resp, _ := l.do(t, http.MethodHead, "/events", "", l.cookie(), nil); resp.StatusCode != http.StatusOK || sh.b.clients() != 0 {
		t.Fatalf("HEAD: %d, %d clients", resp.StatusCode, sh.b.clients())
	}
	// With the token, by cookie or Bearer, it streams.
	st := openEvents(t, l, "")
	_ = st.resp.Body.Close()
}

// TestSSENoDeadlineCutsStream: a stream outlives every server timeout
// (ReadHeaderTimeout, IdleTimeout, the body deadline) while heartbeats go
// out; the test shortens the body deadline to make it bite fast.
func TestSSENoDeadlineCutsStream(t *testing.T) {
	sh := newSSEHome(t)
	l := startWith(t, Options{}, sh.h.Source(), func(s *Server) { s.events = sh.b; s.bodyTimeout = 50 * time.Millisecond })
	st := openEvents(t, l, "")
	waitUntil(t, "the heartbeat ticker", func() bool { return sh.ticks.running(heartbeatEvery) == 1 })
	time.Sleep(200 * time.Millisecond)
	sh.ticks.fire(heartbeatEvery)
	if got := st.next(t); got != ": hb\n\n" {
		t.Fatalf("got %q", got)
	}
}

// TestShutdownClosesStreams: Serve's end closes every stream at once
// (not after the shutdown timeout) and stops the poller and heartbeats.
func TestShutdownClosesStreams(t *testing.T) {
	sh := newSSEHome(t)
	s, _ := newServer(t, Options{}, sh.h.Source())
	s.events = sh.b
	ln, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ln) }()
	l := &live{s: s, port: s.Port(), addr: "127.0.0.1:" + strconv.Itoa(s.Port())}
	var streams []*stream
	for range 3 {
		streams = append(streams, openEvents(t, l, ""))
	}
	waitUntil(t, "3 clients", func() bool { return sh.ticks.running(heartbeatEvery) == 3 })
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(shutdownTimeout + time.Second):
		t.Fatal("Serve did not return")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("shutdown took %v: streams held it", d)
	}
	for i, st := range streams {
		if !st.ended() {
			t.Fatalf("stream %d still open", i)
		}
	}
	if sh.ticks.running(pollEvery) != 0 || sh.ticks.running(heartbeatEvery) != 0 || sh.b.clients() != 0 {
		t.Fatalf("after shutdown: %d pollers, %d heartbeats, %d clients", sh.ticks.running(pollEvery),
			sh.ticks.running(heartbeatEvery), sh.b.clients())
	}
	// A broker that is closed refuses new clients at once.
	c, stop := sh.b.Subscribe(context.Background())
	defer stop()
	if _, ok := <-c; ok {
		t.Fatal("a closed broker took a client")
	}
}

// TestBrokerFocusReadsTmuxOnlyForWorkspacesOrTaskDetail: the shared
// poller reads tmux only while a client shows Workspaces or a task detail,
// as the TUI does for its one screen.
func TestBrokerFocusReadsTmuxOnlyForWorkspacesOrTaskDetail(t *testing.T) {
	sh := newSSEHome(t)
	type call struct {
		active view.ScreenID
		detail bool
	}
	var mu sync.Mutex
	var calls []call
	sh.b.poll = func(_ context.Context, active view.ScreenID, detail bool) []view.ScreenID {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, call{active, detail})
		return nil
	}
	last := func() call {
		mu.Lock()
		defer mu.Unlock()
		return calls[len(calls)-1]
	}
	ctx := context.Background()
	_, stopK := sh.b.SubscribeOn(ctx, view.ScreenKnowledge, false)
	waitUntil(t, "the poller", func() bool { return sh.ticks.running(pollEvery) == 1 })
	sh.second()
	sh.second()
	if c := last(); c.active == view.ScreenWorkspaces || c.detail {
		t.Fatalf("Knowledge only: polled as %+v", c)
	}
	_, stopW := sh.b.SubscribeOn(ctx, view.ScreenWorkspaces, false)
	sh.second()
	sh.second()
	if c := last(); c != (call{view.ScreenWorkspaces, false}) {
		t.Fatalf("with Workspaces: polled as %+v", c)
	}
	_, stopT := sh.b.SubscribeOn(ctx, view.ScreenTasks, true)
	sh.second()
	sh.second()
	if c := last(); c != (call{view.ScreenTasks, true}) {
		t.Fatalf("with a task detail: polled as %+v", c)
	}
	stopT()
	stopW()
	sh.second()
	sh.second()
	if c := last(); c.active == view.ScreenWorkspaces || c.detail {
		t.Fatalf("back to Knowledge only: polled as %+v", c)
	}
	stopK()
	waitUntil(t, "the poller to stop", func() bool { return sh.ticks.running(pollEvery) == 0 })
}

// TestBrokerSlowClientCoalesces: a client that does not read gets the
// union of what changed, never blocks the poller.
func TestBrokerSlowClientCoalesces(t *testing.T) {
	sh := newSSEHome(t)
	n := 0
	sh.b.poll = func(context.Context, view.ScreenID, bool) []view.ScreenID {
		n++
		if n%2 == 1 {
			return []view.ScreenID{view.ScreenTasks}
		}
		return []view.ScreenID{view.ScreenWorkspaces, view.ScreenTasks}
	}
	c, stop := sh.b.Subscribe(context.Background())
	defer stop()
	waitUntil(t, "the poller", func() bool { return sh.ticks.running(pollEvery) == 1 })
	for range 5 {
		if sh.second() != 1 {
			t.Fatal("the poller is blocked by a client that does not read")
		}
	}
	sh.second() // the fifth poll has published once this tick is taken
	got := <-c
	if len(got) != 2 || got[0] != view.ScreenTasks || got[1] != view.ScreenWorkspaces {
		t.Fatalf("coalesced %v, want [tasks workspaces]", got)
	}
}

// TestSubscribeEndsWithContext: a subscription ends with its context.
func TestSubscribeEndsWithContext(t *testing.T) {
	sh := newSSEHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	c, stop := sh.b.Subscribe(ctx)
	defer stop()
	cancel()
	select {
	case _, ok := <-c:
		if ok {
			t.Fatal("got an event")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("subscription outlived its context")
	}
	waitUntil(t, "the poller to stop", func() bool { return sh.ticks.running(pollEvery) == 0 })
}

// TestLiveSwapSkipsStaleness: knowledge staleness runs on entry and r
// only (spec §9). A swap an event or the fallback poll asks for (live=1)
// loads the list without it and keeps the last check's pills; r's swap
// (no live) checks again.
func TestLiveSwapSkipsStaleness(t *testing.T) {
	f := dataFake()
	l := start(t, Options{}, f)
	pill := `<span class="pill warn">` + esc(view.StaleMark) + `</span>`
	if _, body := l.get(t, "/knowledge"); f.Calls("Staleness") != 1 || strings.Count(body, pill) != 1 {
		t.Fatalf("entry: %d staleness loads, %d pills", f.Calls("Staleness"), strings.Count(body, pill))
	}
	for range 2 {
		resp, body := l.get(t, "/knowledge?frag=main&live=1")
		if resp.StatusCode != http.StatusOK || f.Calls("Staleness") != 1 {
			t.Fatalf("live swap: %d, %d staleness loads", resp.StatusCode, f.Calls("Staleness"))
		}
		if strings.Count(body, pill) != 1 || !strings.Contains(body, esc("Retry budget")) {
			t.Fatalf("live swap lost the kept pill or the list:\n%s", body)
		}
	}
	// The Now line's stale count is the check's, not the live swap's zero.
	if _, body := l.get(t, "/workspaces"); !strings.Contains(body, "1 stale") {
		t.Errorf("Now line lost the stale count:\n%s", body)
	}
	if _, body := l.get(t, "/knowledge?frag=main"); f.Calls("Staleness") != 2 || strings.Count(body, pill) != 1 {
		t.Fatalf("r: %d staleness loads, %d pills", f.Calls("Staleness"), strings.Count(body, pill))
	}
}

// TestLiveSwapWithoutCheckHasNoPills: a live swap before any check shows
// the list without pills and runs no check.
func TestLiveSwapWithoutCheckHasNoPills(t *testing.T) {
	f := dataFake()
	l := start(t, Options{}, f)
	resp, body := l.get(t, "/knowledge?frag=main&live=1")
	if resp.StatusCode != http.StatusOK || f.Calls("Staleness") != 0 || strings.Contains(body, `>`+esc(view.StaleMark)+`<`) {
		t.Fatalf("%d, %d staleness loads\n%s", resp.StatusCode, f.Calls("Staleness"), body)
	}
}

// TestJSListensToEvents: cairn.js opens /events with its screen, reads the
// JSON list of screen ids, swaps <main> with live=1 when its screen is
// named, and polls every 10 s instead when the stream fails, never opens
// or is closed for a newer tab.
func TestJSListensToEvents(t *testing.T) {
	js := string(mustStatic("cairn.js"))
	for _, need := range []string{
		"new EventSource(eventsURL())",
		"'/events?'",
		"q.set('screen', m.dataset.screen)",
		"addEventListener('changed'",
		"JSON.parse(ev.data)",
		"screens.indexOf(m.dataset.screen) >= 0) { swap(false, true); }",
		"addEventListener('closed', fallBack)",
		"var pollEvery = 10000;",
		"u.searchParams.set('live', '1')",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("cairn.js lacks %q", need)
		}
	}
	// r and a page's own loading are not live: they check staleness.
	if !strings.Contains(js, "swap(true); }") || !strings.Contains(js, "{ swap(false); } } }") {
		t.Error("cairn.js: r or the loading swap asks for a live load")
	}
}
