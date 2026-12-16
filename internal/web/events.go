package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
)

// Live updates (spec §8.4, §9).
const (
	// pollEvery is the shared poller's period: view.Watcher's ticker,
	// as the terminal UI runs it.
	pollEvery = time.Second
	// heartbeatEvery is how often an idle stream gets a comment line.
	heartbeatEvery = 25 * time.Second
	// maxSSEClients bounds the open streams; one more closes the oldest.
	maxSSEClients = 8
	// sseWriteTimeout bounds one write to a stream that blocks: a client
	// whose socket buffers are full is cut. It is set before each write,
	// so it never ends a healthy, idle stream. A stalled reader of
	// heartbeats alone takes long to fill the buffers; the client cap and
	// eviction are what bound those.
	sseWriteTimeout = 10 * time.Second
)

// realTick is a time.Ticker of period d.
func realTick(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

// broker runs one poller (view.Watcher) for every SSE client and fans
// what changed out to them. The poller starts with the first subscriber
// and stops with the last, so the server polls nothing while no page
// listens (spec §9); with it a follower of the change bus (spec v3 §5)
// hands on what other cairn commands announce. Events name screens only, never data: a page
// refetches its fragment through the authenticated routes.
type broker struct {
	now  func() time.Time
	tick func(time.Duration) (<-chan time.Time, func())
	// poll is one watcher tick (the screen to watch tmux for, and whether
	// a task detail is open); nil polls nothing.
	poll func(ctx context.Context, active view.ScreenID, detail bool) []view.ScreenID
	// bus follows the change bus while a client listens (nil: none); seq
	// is the last seq it reported, sent as each changed event's id.
	bus func(ctx context.Context) <-chan view.BusUpdate
	seq atomic.Uint64

	tickMu sync.Mutex // one poll at a time, across poller restarts
	wg     sync.WaitGroup

	mu     sync.Mutex
	subs   []*subscriber // oldest first
	stop   context.CancelFunc
	run    *sync.WaitGroup // the poller and bus reader started with stop
	closed bool
}

// subscriber is one client.
type subscriber struct {
	ch     chan []view.ScreenID
	screen view.ScreenID
	detail bool
	joined time.Time
	done   bool
	// stopped is the run (poller, bus reader) its end stopped: its
	// unsubscribe waits for those goroutines, so none still writes below
	// the runtime dir once it returns.
	stopped *sync.WaitGroup
}

// newBroker is a broker over w (nil: streams carry heartbeats only) on the
// clock now, with tick making the poller's and heartbeats' tickers.
func newBroker(w *view.Watcher, now func() time.Time, tick func(time.Duration) (<-chan time.Time, func())) *broker {
	if now == nil {
		now = time.Now
	}
	if tick == nil {
		tick = realTick
	}
	b := &broker{now: now, tick: tick}
	if w != nil {
		b.poll, b.bus = w.Tick, w.Bus
	}
	return b
}

// Subscribe adds a client that shows no particular screen.
func (b *broker) Subscribe(ctx context.Context) (<-chan []view.ScreenID, func()) {
	return b.SubscribeOn(ctx, "", false)
}

// SubscribeOn adds a client showing screen (with a detail open when
// detail). The channel gets the screens whose data changed, coalesced
// while the client is slow; it is closed when the subscription ends: by
// the returned func, ctx's end, the broker's Close, or a newer client
// over maxSSEClients (then an empty slice comes first).
func (b *broker) SubscribeOn(ctx context.Context, screen view.ScreenID, detail bool) (<-chan []view.ScreenID, func()) {
	s := &subscriber{ch: make(chan []view.ScreenID, 1), screen: screen, detail: detail}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(s.ch)
		return s.ch, func() {}
	}
	s.joined = b.now()
	if len(b.subs) >= maxSSEClients {
		b.evictLocked(b.oldestLocked())
	}
	b.subs = append(b.subs, s)
	if b.stop == nil && (b.poll != nil || b.bus != nil) {
		pctx, cancel := context.WithCancel(context.Background())
		b.stop, b.run = cancel, &sync.WaitGroup{}
		if b.poll != nil {
			b.wg.Add(1)
			b.run.Add(1)
			go b.runPoll(pctx, b.run)
		}
		if b.bus != nil {
			b.wg.Add(1)
			b.run.Add(1)
			go b.follow(pctx, b.run)
		}
	}
	b.mu.Unlock()
	stopCtx := context.AfterFunc(ctx, func() { b.remove(s) })
	return s.ch, func() {
		stopCtx()
		b.remove(s)
		b.mu.Lock()
		run := s.stopped
		b.mu.Unlock()
		if run != nil {
			run.Wait()
		}
	}
}

// oldestLocked is the index of the client that joined first.
func (b *broker) oldestLocked() int {
	o := 0
	for i, s := range b.subs {
		if s.joined.Before(b.subs[o].joined) {
			o = i
		}
	}
	return o
}

// evictLocked ends client i with the empty slice that tells its page to
// poll instead of reconnecting.
func (b *broker) evictLocked(i int) {
	s := b.subs[i]
	b.subs = slices.Delete(b.subs, i, i+1)
	select {
	case <-s.ch: // what it had not read yet is moot
	default:
	}
	s.ch <- []view.ScreenID{}
	b.endLocked(s)
}

// endLocked closes s's channel once, and stops the poller when no client
// is left.
func (b *broker) endLocked(s *subscriber) {
	if !s.done {
		s.done = true
		close(s.ch)
	}
	if len(b.subs) == 0 && b.stop != nil {
		b.stop()
		s.stopped, b.stop, b.run = b.run, nil, nil
	}
}

// remove ends s if it is still subscribed.
func (b *broker) remove(s *subscriber) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if i := slices.Index(b.subs, s); i >= 0 {
		b.subs = slices.Delete(b.subs, i, i+1)
	}
	b.endLocked(s)
}

// clients is the number of subscribers.
func (b *broker) clients() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

// Close ends every subscription, refuses new ones and waits for the
// poller to stop.
func (b *broker) Close() {
	b.mu.Lock()
	b.closed = true
	subs := b.subs
	b.subs = nil
	for _, s := range subs {
		b.endLocked(s)
	}
	if b.stop != nil {
		b.stop()
		b.stop, b.run = nil, nil
	}
	b.mu.Unlock()
	b.wg.Wait()
}

// focus is what the shared poll watches tmux for: a task detail when a
// client has one open (that reads the snapshot for Tasks and Workspaces),
// else Workspaces when a client shows it, else nothing (no tmux read).
// So tmux is read only as the terminal UI would for the same screen.
func (b *broker) focus() (view.ScreenID, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var active view.ScreenID
	for _, s := range b.subs {
		if s.screen == view.ScreenTasks && s.detail {
			return view.ScreenTasks, true
		}
		switch {
		case s.screen == view.ScreenHome: // the app: home reports workspaces too
			active = view.ScreenHome
		case s.screen == view.ScreenWorkspaces && active == "":
			active = view.ScreenWorkspaces
		}
	}
	return active, false
}

// runPoll is the poller: one watcher tick per pollEvery until ctx ends.
func (b *broker) runPoll(ctx context.Context, run *sync.WaitGroup) {
	defer b.wg.Done()
	defer run.Done()
	c, stop := b.tick(pollEvery)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c:
		}
		if changed := b.pollOnce(ctx); len(changed) > 0 {
			b.publish(changed)
		}
	}
}

// follow hands every change announced on the bus to the clients at once
// (the poller stays as the safety net) until ctx ends.
func (b *broker) follow(ctx context.Context, run *sync.WaitGroup) {
	defer b.wg.Done()
	defer run.Done()
	ch := b.bus(ctx)
	if ch == nil {
		return
	}
	for u := range ch {
		b.seq.Store(u.Seq)
		if len(u.Screens) > 0 {
			b.publish(u.Screens)
		}
	}
}

// pollOnce is one tick of the watcher; a poll that panics changes nothing
// (the next one retries), as in the terminal UI.
func (b *broker) pollOnce(ctx context.Context) (changed []view.ScreenID) {
	active, detail := b.focus()
	b.tickMu.Lock()
	defer b.tickMu.Unlock()
	defer func() {
		if recover() != nil {
			changed = nil
		}
	}()
	if ctx.Err() != nil {
		return nil
	}
	return b.poll(ctx, active, detail)
}

// publish hands changed to every client; one that has not read the last
// event gets the union instead, so the poller never waits for a client.
func (b *broker) publish(changed []view.ScreenID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.subs {
		ids := slices.Clone(changed)
		select {
		case old := <-s.ch:
			ids = old
			for _, id := range changed {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
		default:
		}
		s.ch <- ids // the broker is the only sender, under mu: room for one
	}
}

// subBufDrain bounds how many waiting job events one write takes in.
const subBufDrain = 256

// jobEvents is one "event: job" per job among ev and the events already
// waiting on more (a burst of output lines is one event per job).
func jobEvents(ev run.JobEvent, more <-chan run.JobEvent) string {
	ids := []int{ev.Job}
drain:
	for range subBufDrain {
		select {
		case e, ok := <-more:
			if !ok {
				break drain
			}
			if !slices.Contains(ids, e.Job) {
				ids = append(ids, e.Job)
			}
		default:
			break drain
		}
	}
	var b strings.Builder
	for _, id := range ids {
		b.WriteString("event: job\ndata: " + strconv.Itoa(id) + "\n\n")
	}
	return b.String()
}

// serveEvents answers GET /events: a text/event-stream with "changed" and the
// screens whose data changed, a heartbeat every heartbeatEvery, and
// "closed" when a newer client took this one's place. A changed event
// carries the change bus's seq as its id once the bus has moved. The query names the
// page's screen (screen=<id>) and an open detail (detail=1), so tmux is
// read only for those that show it. "event: job" with a job's number says
// that job printed or ended.
func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead { // the headers only: no stream to hold open
		w.Header().Set("Content-Type", "text/event-stream")
		return
	}
	// Only this server's own page may hold a stream: another port of
	// this host gets the cookie too (SameSite is per site, not port), so
	// a foreign Origin or a fetch that is not same-origin is refused.
	if o := r.Header.Values("Origin"); len(o) > 1 || len(o) == 1 && o[0] != "http://"+r.Host {
		forbidden(w)
		return
	}
	if sf := r.Header.Values("Sec-Fetch-Site"); len(sf) > 1 || len(sf) == 1 && sf[0] != "same-origin" {
		forbidden(w)
		return
	}
	rc := http.NewResponseController(w)
	// A GET has no body, so capBody set no read deadline, and the server
	// has no write timeout; clear both anyway so no deadline cuts the
	// stream. Each write below sets its own.
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	q := r.URL.Query()
	screen, _ := screenOf(q.Get("screen"))
	if q.Get("screen") == string(view.ScreenHome) {
		screen = view.ScreenHome
	}
	ch, unsubscribe := s.events.SubscribeOn(r.Context(), screen, q.Get("detail") == "1")
	defer unsubscribe()
	hb, stopHB := s.events.tick(heartbeatEvery)
	defer stopHB()
	// A job's output and end are "event: job" with its number only.
	var jobs <-chan run.JobEvent
	if s.d.Runner != nil {
		ch, stop := s.d.Runner.Subscribe()
		defer stop()
		jobs = ch
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	write := func(msg string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(s.sseWrite))
		if _, err := io.WriteString(w, msg); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !write("") { // the headers, so the page's EventSource opens now
		return
	}
	for {
		var msg string
		select {
		case <-r.Context().Done():
			return
		case ids, ok := <-ch:
			switch {
			case !ok:
				return // shutdown, or the request ended
			case len(ids) == 0:
				write("event: closed\ndata: []\n\n")
				return
			}
			data, err := json.Marshal(ids)
			if err != nil {
				return
			}
			msg = "event: changed\ndata: " + string(data) + "\n\n"
			if seq := s.events.seq.Load(); seq > 0 { // the bus's seq, as the event's id
				msg = "id: " + strconv.FormatUint(seq, 10) + "\n" + msg
			}
		case ev, ok := <-jobs:
			if !ok {
				jobs = nil
				continue
			}
			msg = jobEvents(ev, jobs)
		case <-hb:
			msg = ": hb\n\n"
		}
		if !write(msg) {
			return
		}
	}
}
