package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

// Event stream caps: per member (person and agent tokens together) and for the hub.
var maxMemberStreams, maxStreams = 8, 256

// Heartbeat is how often an idle event stream gets a comment line (keeps proxies from
// closing it).
var Heartbeat = 25 * time.Second

// record stores events with the next ids and wakes the streams. Holds s.mu.
func (s *server) record(now time.Time, es ...client.Event) {
	for i := range es {
		s.lastEvent++
		es[i].ID, es[i].At = s.lastEvent, now
	}
	if err := appendEvents(s.data, es); err != nil {
		s.log.Printf("event log: %v", err)
	}
	s.logged += len(es)
	s.events = append(s.events, es...)
	if len(s.events) > keepEvents {
		s.events = slices.Clone(s.events[len(s.events)-keepEvents:])
	}
	if s.logged > keepEvents+keepEvents/10 {
		if err := rewriteEvents(s.data, s.events); err != nil {
			s.log.Printf("event log: %v", err)
		} else {
			s.logged = len(s.events)
		}
	}
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// addressed reports whether e is for member (with role).
func addressed(e client.Event, member, role string) bool {
	if slices.Contains(e.To, member) {
		return true
	}
	return e.Role != "" && e.Role == role && e.From != member
}

// since returns the events after id addressed to the caller, and the newest id looked at.
func (s *server) since(id int64, w who) ([]client.Event, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, _ := slices.BinarySearchFunc(s.events, id+1, func(e client.Event, id int64) int {
		switch {
		case e.ID < id:
			return -1
		case e.ID > id:
			return 1
		}
		return 0
	})
	var out []client.Event
	for _, e := range s.events[i:] {
		if addressed(e, w.Member, w.Role) {
			out = append(out, e)
		}
	}
	return out, max(id, s.lastEvent)
}

// handleEvents is the SSE stream of the caller's notifications. Last-Event-ID resumes after
// that id; without it the stream starts at now.
func (s *server) handleEvents(w http.ResponseWriter, r *http.Request, c call) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	s.mu.Lock()
	last := s.lastEvent
	s.mu.Unlock()
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "Last-Event-ID must be an event id")
			return
		}
		last = min(n, last) // an id from before a hub reset must not hide new events
	}
	wake := make(chan struct{}, 1)
	s.mu.Lock()
	mine := 0
	for _, m := range s.subs {
		if m == c.Member {
			mine++
		}
	}
	if mine >= maxMemberStreams || len(s.subs) >= maxStreams {
		s.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("too many event streams (%d for %s, %d on the hub); close other cairn windows", mine, c.Member, len(s.subs)))
		return
	}
	s.subs[wake] = c.Member
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.subs, wake)
		s.mu.Unlock()
	}()
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{}) // the server's ReadTimeout is for requests, not streams
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": cairn hub\n\n")
	fl.Flush()
	tick := time.NewTicker(Heartbeat)
	defer tick.Stop()
	for {
		evs, newest := s.since(last, c.who)
		for _, e := range evs {
			b, _ := json.Marshal(e)
			if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.ID, e.Kind, b); err != nil {
				return
			}
		}
		last = newest
		fl.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		case <-wake:
		case <-tick.C:
			// A removed member's stream ends at the next heartbeat.
			m, err := readMembers(s.data)
			if err != nil {
				return
			}
			if _, ok := authenticate(m, bearer(r)); !ok {
				return
			}
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		}
	}
}

func bearer(r *http.Request) string {
	v, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return strings.TrimSpace(v)
}
