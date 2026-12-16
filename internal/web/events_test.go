package web

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
	"github.com/mrqwer/cairn/v3/internal/workspace"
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

// TestSSEIdleStreamOutlivesWriteDeadline: a stream idle for longer than
// its write deadline (shortened here) and every other server timeout
// still takes the next heartbeat: the deadline is set per write.
func TestSSEIdleStreamOutlivesWriteDeadline(t *testing.T) {
	sh := newSSEHome(t)
	l := startWith(t, Options{}, sh.h.Source(), func(s *Server) {
		s.events = sh.b
		s.bodyTimeout = 50 * time.Millisecond
		s.sseWrite = 100 * time.Millisecond
	})
	st := openEvents(t, l, "")
	waitUntil(t, "the heartbeat ticker", func() bool { return sh.ticks.running(heartbeatEvery) == 1 })
	for range 2 {
		time.Sleep(400 * time.Millisecond) // 4 write deadlines, idle
		sh.ticks.fire(heartbeatEvery)
		if got := st.next(t); got != ": hb\n\n" {
			t.Fatalf("got %q", got)
		}
	}
}

// TestSSEStalledReaderIsCut: a client that stops reading is cut once a
// write blocks past the write deadline, and its slot is freed.
func TestSSEStalledReaderIsCut(t *testing.T) {
	sh := newSSEHome(t)
	l := startWith(t, Options{}, sh.h.Source(), func(s *Server) { s.events = sh.b; s.sseWrite = 200 * time.Millisecond })
	c, err := net.DialTimeout("tcp", l.addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.(*net.TCPConn).SetReadBuffer(1024)
	req := "GET /events HTTP/1.1\r\nHost: " + l.addr + "\r\nCookie: cairn_" + strconv.Itoa(l.port) + "=" + l.s.token + "\r\n\r\n"
	if _, err := io.WriteString(c, req); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the client", func() bool { return sh.b.clients() == 1 })
	// Never read: big events fill the socket buffers until a write blocks.
	deadline := time.Now().Add(20 * time.Second)
	for i := 0; sh.b.clients() == 1; i++ {
		if time.Now().After(deadline) {
			t.Fatal("a reader that never reads was not cut")
		}
		sh.b.publish([]view.ScreenID{view.ScreenID(strconv.Itoa(i) + strings.Repeat("x", 16<<10))})
		time.Sleep(2 * time.Millisecond)
	}
	waitUntil(t, "the heartbeat to stop", func() bool { return sh.ticks.running(heartbeatEvery) == 0 })
}

// TestSSENoGoroutineGrowth: 200 connects and disconnects leave no
// goroutine, ticker or client behind.
func TestSSENoGoroutineGrowth(t *testing.T) {
	sh := newSSEHome(t)
	l := startSSE(t, sh)
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}
	cycle := func() {
		req, err := http.NewRequest(http.MethodGet, "http://"+l.addr+"/events?screen=workspaces", nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range l.cookie() {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("/events: %d", resp.StatusCode)
		}
		_ = resp.Body.Close()
	}
	cycle()
	waitUntil(t, "the first client to leave", func() bool { return sh.b.clients() == 0 && sh.ticks.running(pollEvery) == 0 })
	before := runtime.NumGoroutine()
	for range 200 {
		cycle()
	}
	waitUntil(t, "every client to leave", func() bool {
		return sh.b.clients() == 0 && sh.ticks.running(pollEvery) == 0 && sh.ticks.running(heartbeatEvery) == 0
	})
	var n int
	deadline := time.Now().Add(5 * time.Second)
	for {
		n = runtime.NumGoroutine()
		if n <= before+2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n > before+2 {
		t.Fatalf("goroutines %d before, %d after 200 cycles", before, n)
	}
}

// TestSSEForeignOriginRefused: a page of another origin (another port of
// this host shares the cookie) cannot hold a stream: 403 when Origin is
// not ours or Sec-Fetch-Site is not same-origin, and nothing subscribes.
func TestSSEForeignOriginRefused(t *testing.T) {
	sh := newSSEHome(t)
	l := startSSE(t, sh)
	for _, hdr := range []map[string]string{
		{"Origin": "http://127.0.0.1:1"},
		{"Origin": "http://evil.example"},
		{"Origin": "null"},
		{"Sec-Fetch-Site": "same-site"},
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "none"},
		{"Origin": "http://" + l.addr, "Sec-Fetch-Site": "same-site"},
	} {
		resp, body := l.do(t, http.MethodGet, "/events?screen=workspaces", "", merge(l.cookie(), hdr), nil)
		if resp.StatusCode != http.StatusForbidden || body != view.WebForbidden+"\n" {
			t.Errorf("%v: %d %q", hdr, resp.StatusCode, body)
		}
		checkHeaders(t, "/events 403", resp.Header)
	}
	if sh.b.clients() != 0 || sh.ticks.madeOf(pollEvery) != 0 {
		t.Fatalf("a foreign page subscribed: %d clients", sh.b.clients())
	}
	// Our own page (Origin ours, same-origin) and clients that send
	// neither header stream.
	for _, hdr := range []map[string]string{{"Origin": "http://" + l.addr, "Sec-Fetch-Site": "same-origin"}, {"Sec-Fetch-Site": "same-origin"}, {}} {
		req, err := http.NewRequest(http.MethodGet, "http://"+l.addr+"/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range merge(l.cookie(), hdr) {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%v: %d", hdr, resp.StatusCode)
		}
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

// TestJSLiveRefresh runs testdata/live_refresh.js, a behaviour test of
// cairn.js's live refresh over a fake document, EventSource, fetch and
// clock: the poll starts within ~10 s of the stream not being open
// (CONNECTING or CLOSED) and stops when it opens; an event mid-swap or
// under a focused field is kept and swapped once; a hidden tab keeps
// changes pending, drops its screen interest and swaps once when shown;
// "closed" polls for good. It needs node, which is no dependency of the
// build: without it the test skips.
func TestJSLiveRefresh(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	js := filepath.Join(t.TempDir(), "cairn.js")
	if err := os.WriteFile(js, mustStatic("cairn.js"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, filepath.Join("testdata", "live_refresh.js"), js)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cairn.js live refresh: %v\n%s", err, out)
	}
}

// A change another cairn command announces on the bus reaches the stream
// without waiting for a poll, with the bus's seq as the event's id.
func TestSSEBusChange(t *testing.T) {
	sh := newSSEHome(t)
	if _, err := events.Bump(sh.h.Env.Dirs.Runtime, events.ChangeConv); err != nil { // the bus exists
		t.Fatal(err)
	}
	l := startSSE(t, sh)
	st := openEvents(t, l, "?screen=settings")
	waitUntil(t, "the poller", func() bool { return sh.ticks.running(pollEvery) == 1 })
	// Bump until the follower, started with the stream, has seen one.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(stop)
	wg.Go(func() {
		for {
			if _, err := events.Bump(sh.h.Env.Dirs.Runtime, events.ChangeSettings); err != nil {
				t.Error(err)
			}
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	})
	got := st.next(t)
	if !regexp.MustCompile(`^id: [1-9][0-9]*\nevent: changed\ndata: \["settings","config","home"\]\n\n$`).MatchString(got) {
		t.Fatalf("message %q", got)
	}
}
