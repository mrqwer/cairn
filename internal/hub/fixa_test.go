package hub

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

// The hub, not the MCP tool, holds the line: in review mode an agent token posts nothing, an
// agent never revises, and an accept names the revision the person read.
func TestHubEnforcesModesAndAcceptRev(t *testing.T) {
	h := newTestHub(t)
	ann, annAgent := h.member("ann", "backend")
	fay, fayAgent := h.member("fay", "frontend")
	v, err := ann.Create(ctx, client.NewHandoff{To: "fay", Title: "t", Kind: "spec", Spec: goodSpec, Mode: handoff.ModeReview, Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fayAgent.Post(ctx, v.ID, handoff.Message{Op: "note", Text: "x"}); status(err) != 403 {
		t.Fatalf("agent note in review mode: %v", err)
	}
	if _, err := annAgent.Post(ctx, v.ID, handoff.Message{Op: "revise", Text: "agent spec", Contract: "x"}); status(err) != 403 {
		t.Fatalf("agent revise: %v", err)
	}
	if _, err := ann.Post(ctx, v.ID, handoff.Message{Op: "revise", Text: "v2"}); err != nil {
		t.Fatal(err)
	}
	for _, rev := range []int{0, 1} {
		_, err := fay.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: rev})
		if status(err) != 409 || !strings.Contains(err.Error(), "re-read rev 2") {
			t.Fatalf("accept rev %d: %v", rev, err)
		}
	}
	if _, err := fay.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 2}); err != nil {
		t.Fatal(err)
	}
}

// A "new" event is urgent when the receiver blocks the sender now: a direct handoff (a final
// call) or one due within a day.
func TestNewEventUrgent(t *testing.T) {
	h := newTestHub(t)
	ann, _ := h.member("ann", "backend")
	_, _ = h.member("fay", "frontend")
	soon, later := t0.Add(12*time.Hour), t0.Add(48*time.Hour)
	for _, c := range []struct {
		in   client.NewHandoff
		want bool
	}{
		{client.NewHandoff{Direct: true}, true},
		{client.NewHandoff{Due: &soon}, true},
		{client.NewHandoff{Due: &later}, false},
		{client.NewHandoff{}, false},
	} {
		c.in.To, c.in.Title, c.in.Kind, c.in.Spec = "fay", "t", "spec", goodSpec
		v, err := ann.Create(ctx, c.in)
		if err != nil {
			t.Fatal(err)
		}
		h.s.mu.Lock()
		e := h.s.events[len(h.s.events)-1]
		h.s.mu.Unlock()
		if e.Kind != "new" || e.Handoff != v.ID || e.Urgent != c.want {
			t.Errorf("%+v: event %+v, want urgent %v", c.in, e, c.want)
		}
	}
}

// The verify child always fits: long points and conditions are cut, and what does not fit is
// counted with a pointer to the parent.
func TestBuildVerifyFits(t *testing.T) {
	m := members{Members: []memberRec{{Name: "ann", Role: "backend"}, {Name: "fay", Role: "frontend"}, {Name: "quinn", Role: "qa"}}}
	mk := func(points, size int) handoff.Handoff {
		p, err := handoff.New(handoff.Actor{Member: "ann"}, "fay", "t", handoff.KindSpec, strings.Repeat("s", handoff.MaxSpec), "c",
			handoff.Options{VerifyBy: "qa"}, t0)
		if err != nil {
			t.Fatal(err)
		}
		p.ID, p.Receiver, p.State = "7", "fay", handoff.StateCompleted
		for i := range points {
			p.Points = append(p.Points, handoff.Point{ID: i + 1, Text: strings.Repeat("p", size), Resolution: strings.Repeat("r", size), Status: "resolved"})
		}
		p.Conditions = []string{strings.Repeat("c", handoff.MaxText), "short"}
		return p
	}
	for _, c := range []struct{ points, size int }{{5, 60 << 10}, {2000, 150}} {
		ch, err := buildVerify(mk(c.points, c.size), m, t0)
		if err != nil {
			t.Fatalf("%v: %v", c, err)
		}
		spec := ch.Revs[0].Spec
		if len(spec) > handoff.MaxSpec || !strings.Contains(spec, "- [ ] short") || ch.Parent != "7" || ch.To != "qa" || ch.From != "fay" {
			t.Fatalf("%v: %d bytes, %s %s→%s parent %s", c, len(spec), ch.Title, ch.From, ch.To, ch.Parent)
		}
		if c.points == 2000 && !strings.Contains(spec, "more points in #7)") {
			t.Fatalf("no count of the cut points")
		}
	}
	gone := mk(1, 10)
	gone.VerifyBy = "zed"
	if _, err := buildVerify(gone, m, t0); err == nil {
		t.Fatal("verify_by of a removed member accepted")
	}
}

// The child is written before the completed parent; a failed parent write leaves no child,
// and a child that cannot be made refuses the accept.
func TestVerifyChildNotLost(t *testing.T) {
	h := newTestHub(t)
	ann, _ := h.member("ann", "backend")
	fay, _ := h.member("fay", "frontend")
	_, _ = h.member("quinn", "qa")
	v, err := ann.Create(ctx, client.NewHandoff{To: "fay", Title: "t", Kind: "spec", Spec: goodSpec, VerifyBy: "quinn", Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := Remove(h.dir, "quinn"); err != nil {
		t.Fatal(err)
	}
	if _, err := fay.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 1}); status(err) != 409 || !strings.Contains(err.Error(), "verify") {
		t.Fatalf("accept with verify_by gone: %v", err)
	}
	w, err := ann.Create(ctx, client.NewHandoff{To: "fay", Title: "t", Kind: "spec", Spec: goodSpec, VerifyBy: "qa", Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(h.dir, handoffDir, w.ID+".json")
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(parent, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := fay.Post(ctx, w.ID, handoff.Message{Op: "accept", Rev: 1}); status(err) != 500 {
		t.Fatalf("parent write failure: %v", err)
	}
	ents, _ := os.ReadDir(filepath.Join(h.dir, handoffDir))
	if len(ents) != 2 { // 1.json and the 2.json directory
		t.Fatalf("child left behind: %v", ents)
	}
	if got, _ := ann.Get(ctx, w.ID); got.State != handoff.StateFinalCall {
		t.Fatalf("parent %s", got.State)
	}
	_ = os.RemoveAll(parent)
	done, err := fay.Post(ctx, w.ID, handoff.Message{Op: "accept", Rev: 1})
	if err != nil || done.State != handoff.StateCompleted {
		t.Fatalf("accept: %v", err)
	}
	all, _ := ann.List(ctx, "all")
	if len(all) != 3 {
		t.Fatalf("%d handoffs, want 3", len(all))
	}
	h.restart()
	all, _ = ann.List(ctx, "all")
	if len(all) != 3 {
		t.Fatalf("after restart %d handoffs, want 3", len(all))
	}
}

// Behind a proxy the client is the right-most X-Forwarded-For entry that is not a loopback
// proxy hop; an entry a client wrote further left never counts.
func TestClientIP(t *testing.T) {
	s := &server{behindProxy: true}
	for _, c := range []struct {
		xff  []string
		want string
	}{
		{nil, "127.0.0.1"},
		{[]string{"6.6.6.6, 9.9.9.9"}, "9.9.9.9"},
		{[]string{"6.6.6.6, 9.9.9.9, 127.0.0.1"}, "9.9.9.9"},
		{[]string{"1.1.1.1", "2.2.2.2, ::1"}, "2.2.2.2"},
		{[]string{"127.0.0.1"}, "127.0.0.1"},
		{[]string{"9.9.9.9, garbage"}, "127.0.0.1"},
		{[]string{" 2001:db8::1 "}, "2001:db8::1"},
	} {
		r, _ := http.NewRequest("POST", "/v1/join", nil)
		r.RemoteAddr = "127.0.0.1:5555"
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := s.clientIP(r); got != c.want {
			t.Errorf("%q: %q, want %q", c.xff, got, c.want)
		}
		s.behindProxy = false
		if got := s.clientIP(r); got != "127.0.0.1" {
			t.Errorf("without --behind-proxy %q: %q", c.xff, got)
		}
		s.behindProxy = true
	}
}

// The join buckets stay bounded without a reset: expired ones go, and a full table admits
// only addresses it already tracks.
func TestJoinBucketsBounded(t *testing.T) {
	now := t0
	s := &server{now: func() time.Time { return now }, joinTries: map[string][]time.Time{}}
	for i := range maxJoinBuckets {
		s.joinTries[strconv.Itoa(i)] = []time.Time{now}
	}
	if s.allowJoin("new") {
		t.Fatal("a full table took a new address")
	}
	if !s.allowJoin("7") {
		t.Fatal("a tracked address with room was refused")
	}
	if len(s.joinTries) != maxJoinBuckets {
		t.Fatalf("table %d", len(s.joinTries))
	}
	now = now.Add(2 * time.Minute)
	if !s.allowJoin("new") || len(s.joinTries) != 1 {
		t.Fatalf("expired buckets kept: %d", len(s.joinTries))
	}
}
