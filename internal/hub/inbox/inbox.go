// Package inbox is the hub inbox both apps (cairn web and cairn-desk) mount: a small JSON API
// over the member's PERSON token, the drafts their agents left, and a background follower of
// hub events that raises OS toasts by the notification policy.
//
// SECURITY: the handler does no authentication, Host, Origin or CSRF checking of its own. The
// host app must mount it behind the same checks as its other routes (session cookie, Host
// allow-list, same-origin + CSRF header on every non-GET), and strip its mount prefix:
//
//	mux.Handle("/api/hub/", requireAuth(http.StripPrefix("/api/hub", ib)))
//
// Anyone who reaches it acts as the member's person (sends, accepts, decides).
package inbox

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/drafts"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/hub/notifypolicy"
)

//go:embed static/inbox.js static/inbox.css
var static embed.FS

// Static holds inbox.js and inbox.css (vanilla, no build step). The page loads both and calls
// window.cairnInbox.mount(el, apiBase, {headers, onUnread}); see inbox.js.
func Static() fs.FS {
	f, _ := fs.Sub(static, "static")
	return f
}

// Options configure the inbox.
type Options struct {
	Env hubcli.Env
	// Drafts is the agents' drafts store; nil = drafts.ForState(<Env state dir>).
	Drafts *drafts.Store
	// Toast shows an OS notification; nil = none (the badge still counts).
	Toast func(title, text string)
	// Now is the clock (tests); nil = time.Now. Its location is the person's for digest and
	// quiet hours.
	Now func() time.Time
	// Notify returns the person's settings (hub.digest, hub.quiet), read on every decision so a
	// settings change applies at once; nil = notifypolicy.Default().
	Notify func() notifypolicy.Config
	// StateFile keeps the last event id and digest time (JSON, 0600) so events missed while
	// the app was down are caught up on start, as one "while you were away" toast.
	// "" = memory only: a fresh start follows events from now.
	StateFile string
}

// Inbox is the HTTP handler and the event follower.
type Inbox struct {
	o   Options
	mux *http.ServeMux

	mu         sync.Mutex
	connected  bool      // the event stream is open
	meOK       time.Time // the last successful /v1/me: "connected" in status for ConnectedFor
	lastErr    string
	hub        string // url|member the cursor belongs to; another one starts over
	baselined  bool   // the badge holds what waits on me (counted once per start or hub)
	counted    map[string]bool
	lastID     string
	unread     int
	urgent     int
	pending    []client.Event // for the next digest
	held       []client.Event // urgent, but it was quiet hours
	away       []client.Event // missed while disconnected: one combined toast
	nextDigest time.Time
	lastDigest time.Time
}

// saved is the StateFile content.
type saved struct {
	Hub        string    `json:"hub,omitempty"`
	LastID     string    `json:"last_id,omitempty"`
	LastDigest time.Time `json:"last_digest,omitempty"`
}

// CatchUpQuiet is how long after the last replayed event the "while you were away" toast waits.
var CatchUpQuiet = 500 * time.Millisecond

func (x *Inbox) load() {
	if x.o.StateFile == "" {
		return
	}
	b, err := os.ReadFile(x.o.StateFile)
	if err != nil {
		return
	}
	var sv saved
	if json.Unmarshal(b, &sv) == nil {
		x.hub, x.lastID, x.lastDigest = sv.Hub, sv.LastID, sv.LastDigest
	}
}

// save writes the StateFile atomically. Holds x.mu. Failures only cost a catch-up.
func (x *Inbox) save() {
	if x.o.StateFile == "" {
		return
	}
	b, _ := json.Marshal(saved{Hub: x.hub, LastID: x.lastID, LastDigest: x.lastDigest})
	dir := filepath.Dir(x.o.StateFile)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".inbox-state.tmp*")
	if err != nil {
		return
	}
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), x.o.StateFile)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
}

// New returns the inbox. Serve it with ServeHTTP (mounted, see the package doc) and run Run
// in the background for notifications.
func New(o Options) *Inbox {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Notify == nil {
		o.Notify = notifypolicy.Default
	}
	x := &Inbox{o: o, mux: http.NewServeMux()}
	x.load()
	x.mux.HandleFunc("GET /status", x.handleStatus)
	x.mux.HandleFunc("POST /seen", x.handleSeen)
	x.mux.HandleFunc("GET /me", x.person(func(w http.ResponseWriter, r *http.Request, c *client.Client) {
		me, err := c.Me(r.Context())
		reply(w, me, err)
	}))
	x.mux.HandleFunc("GET /members", x.person(func(w http.ResponseWriter, r *http.Request, c *client.Client) {
		ms, err := c.Members(r.Context())
		reply(w, ms, err)
	}))
	x.mux.HandleFunc("GET /handoffs", x.person(func(w http.ResponseWriter, r *http.Request, c *client.Client) {
		f := r.URL.Query().Get("filter")
		if f == "" {
			f = "inbox"
		}
		// waiting: the open handoffs that wait on me (notifypolicy.WaitsOn), for "Needs you".
		waiting := f == "waiting"
		if waiting {
			f = "inbox"
		}
		vs, err := c.List(r.Context(), f)
		if err == nil && waiting {
			me, err2 := c.Me(r.Context())
			if err = err2; err == nil {
				vs = slices.DeleteFunc(vs, func(v client.View) bool { return !notifypolicy.WaitsOn(v, me.Member, me.Role) })
			}
		}
		reply(w, vs, err)
	}))
	x.mux.HandleFunc("GET /handoffs/{id}", x.person(func(w http.ResponseWriter, r *http.Request, c *client.Client) {
		v, err := c.Get(r.Context(), r.PathValue("id"))
		reply(w, v, err)
	}))
	x.mux.HandleFunc("POST /handoffs/{id}/messages", x.person(func(w http.ResponseWriter, r *http.Request, c *client.Client) {
		var m handoff.Message
		if !decode(w, r, &m) {
			return
		}
		v, err := c.Post(r.Context(), r.PathValue("id"), m)
		reply(w, v, err)
	}))
	x.mux.HandleFunc("POST /handoffs", x.person(func(w http.ResponseWriter, r *http.Request, c *client.Client) {
		var nh client.NewHandoff
		if !decode(w, r, &nh) {
			return
		}
		nh.Mode = x.o.Env.Mode(nh.Mode)
		v, err := c.Create(r.Context(), nh)
		reply(w, v, err)
	}))
	x.mux.HandleFunc("GET /drafts", func(w http.ResponseWriter, _ *http.Request) {
		s, err := x.drafts()
		if err != nil {
			fail(w, err)
			return
		}
		ds, err := s.List()
		reply(w, ds, err)
	})
	x.mux.HandleFunc("POST /drafts/{id}/send", func(w http.ResponseWriter, r *http.Request) {
		// Optional body {"hash": ...}: the draft as the person read it (Draft.Hash from the list).
		var in struct {
			Hash string `json:"hash"`
		}
		if r.ContentLength != 0 && !decode(w, r, &in) {
			return
		}
		c, tok, err := x.o.Env.Client(false)
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		s, err := x.drafts()
		if err != nil {
			fail(w, err)
			return
		}
		v, err := s.Send(r.Context(), c, r.PathValue("id"), drafts.SendOptions{Member: tok.Member, Mode: x.o.Env.Mode(""), Hash: in.Hash})
		reply(w, v, err)
	})
	x.mux.HandleFunc("DELETE /drafts/{id}", func(w http.ResponseWriter, r *http.Request) {
		s, err := x.drafts()
		if err == nil {
			err = s.Delete(r.PathValue("id"))
		}
		reply(w, map[string]bool{"ok": true}, err)
	})
	return x
}

// ServeHTTP serves the JSON API (paths relative to the mount).
func (x *Inbox) ServeHTTP(w http.ResponseWriter, r *http.Request) { x.mux.ServeHTTP(w, r) }

// Unread returns the events since the person last opened the inbox, and how many of them
// were urgent (they block someone).
func (x *Inbox) Unread() (total, urgent int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.unread, x.urgent
}

func (x *Inbox) drafts() (*drafts.Store, error) {
	if x.o.Drafts != nil {
		return x.o.Drafts, nil
	}
	state, err := x.o.Env.StateDir()
	if err != nil {
		return nil, err
	}
	return drafts.ForState(state), nil
}

// person wraps a handler that needs the person client.
func (x *Inbox) person(h func(http.ResponseWriter, *http.Request, *client.Client)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, _, err := x.o.Env.Client(false)
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		h(w, r, c)
	}
}

type status struct {
	Joined    bool   `json:"joined"`
	Member    string `json:"member,omitempty"`
	Role      string `json:"role,omitempty"`
	URL       string `json:"url,omitempty"`
	Connected bool   `json:"connected"`
	Live      bool   `json:"live"` // the event stream is open (notifications arrive now)
	Error     string `json:"error,omitempty"`
	Unread    int    `json:"unread"`
	Urgent    int    `json:"urgent"`
	Drafts    int    `json:"drafts"`
	Mode      string `json:"mode"` // default mode of a new handoff
}

func (x *Inbox) handleStatus(w http.ResponseWriter, _ *http.Request) {
	st := status{Mode: string(x.o.Env.Mode(""))}
	if st.Mode == "" {
		st.Mode = string(handoff.ModeFactsAuto)
	}
	_, tok, err := x.o.Env.Client(false)
	if err == nil {
		st.Joined, st.Member, st.Role, st.URL = true, tok.Member, tok.Role, tok.URL
	} else {
		st.Error = err.Error()
	}
	if s, err := x.drafts(); err == nil {
		if ds, err := s.List(); err == nil {
			st.Drafts = len(ds)
		}
	}
	x.mu.Lock()
	st.Unread, st.Urgent = x.unread, x.urgent
	st.Connected = st.Joined && !x.meOK.IsZero() && time.Since(x.meOK) < ConnectedFor
	st.Live = st.Joined && x.connected
	if st.Error == "" {
		st.Error = x.lastErr
	}
	x.mu.Unlock()
	writeJSON(w, http.StatusOK, st)
}

func (x *Inbox) handleSeen(w http.ResponseWriter, _ *http.Request) {
	x.mu.Lock()
	x.unread, x.urgent = 0, 0
	x.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

const maxBody = 2 << 20 // a spec and a contract of 256 KiB each, JSON-escaped, fit

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request: "+err.Error())
		return false
	}
	if _, err := d.Token(); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "bad request: trailing data")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// fail maps errors: the hub's 4xx pass through with its message; an unreachable or failing
// hub is 502; an unknown draft 404.
func fail(w http.ResponseWriter, err error) {
	var ae *client.APIError
	switch {
	case errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500:
		writeErr(w, ae.Status, ae.Msg)
	case errors.Is(err, drafts.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, drafts.ErrSending), errors.Is(err, drafts.ErrChanged):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, drafts.ErrRefused):
		writeErr(w, http.StatusForbidden, err.Error())
	default:
		writeErr(w, http.StatusBadGateway, err.Error())
	}
}

// Backoff of Run between failed connections, and how often digests and quiet hours are checked.
// PingEvery is how often the follower asks the hub who it is (and re-reads the token, so a
// join to another hub is followed); status says connected for ConnectedFor after a success.
var (
	RetryMin     = 2 * time.Second
	RetryMax     = time.Minute
	TickEvery    = 30 * time.Second
	PingEvery    = 20 * time.Second
	ConnectedFor = 60 * time.Second
)

// errSwitched ends a follow whose token file changed (hub join again): follow the new one now.
// errRemoved: the hub refuses the person token (hub remove).
var (
	errSwitched = errors.New("joined another hub")
	errRemoved  = errors.New("removed from hub")
)

// Run follows the hub's events until ctx ends: it reconnects (resuming after the last event
// seen), waits while the app is not joined, counts unread events and raises toasts by the
// notification policy. It returns ctx.Err().
func (x *Inbox) Run(ctx context.Context) error {
	go func() {
		t := time.NewTicker(TickEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				x.tick(x.o.Now())
			}
		}
	}()
	wait := RetryMin
	for {
		got, err := x.follow(ctx)
		x.mu.Lock()
		x.connected = false
		if err != nil && ctx.Err() == nil && !errors.Is(err, errSwitched) {
			x.lastErr = err.Error()
		}
		x.mu.Unlock()
		if errors.Is(err, errSwitched) {
			continue
		}
		if got {
			wait = RetryMin
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, RetryMax)
	}
}

// follow streams events until the stream closes; got reports whether any event came.
func (x *Inbox) follow(ctx context.Context) (got bool, err error) {
	c, tok, err := x.o.Env.Client(false)
	if err != nil {
		return false, err
	}
	if err := x.ping(ctx, c, tok); err != nil {
		return false, err
	}
	x.mu.Lock()
	if key := tok.URL + "|" + tok.Member; x.hub != key {
		// Another hub or member (or the first start with a state file from before): the old
		// cursor, counts and queued toasts belong to the old one.
		if x.hub != "" {
			x.lastID, x.unread, x.urgent, x.pending, x.held, x.away = "", 0, 0, nil, nil, nil
		}
		x.hub, x.baselined = key, false
		x.save()
	}
	last := x.lastID
	baselined := x.baselined
	x.mu.Unlock()
	if !baselined {
		x.baseline(ctx, c, tok)
	}
	fctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	ch, err := c.Events(fctx, last)
	if err != nil {
		return false, err
	}
	// Events older than this connection were missed while the app was down or disconnected
	// (the hub replays them after the last id). Compared with the hub's event time; clock skew
	// between the hub and this machine only shifts which events count as missed.
	connectedAt := time.Now()
	x.mu.Lock()
	x.connected = true
	x.mu.Unlock()
	why := make(chan error, 1)
	wg.Go(func() {
		x.watch(fctx, c, tok, func(err error) {
			why <- err
			cancel()
		})
	})
	var flush <-chan time.Time
loop:
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				break loop
			}
			got = true
			missed := ev.At.Before(connectedAt)
			x.handle(ctx, c, tok.Member, ev, missed)
			if missed {
				flush = time.After(CatchUpQuiet)
			} else {
				x.flushAway(x.o.Now())
			}
		case <-flush:
			flush = nil
			x.flushAway(x.o.Now())
		}
	}
	x.flushAway(x.o.Now())
	if ctx.Err() != nil {
		return got, ctx.Err()
	}
	select {
	case err := <-why:
		return got, err
	default:
	}
	return got, errors.New("hub event stream closed (token refused?)")
}

// ping asks the hub who the token is. Success marks the inbox connected for ConnectedFor; a
// refused token means this member was removed from the hub.
func (x *Inbox) ping(ctx context.Context, c *client.Client, tok hubcli.Token) error {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, err := c.Me(pctx)
	cancel()
	x.mu.Lock()
	defer x.mu.Unlock()
	var ae *client.APIError
	switch {
	case err == nil:
		x.meOK, x.lastErr = time.Now(), ""
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &ae) && ae.Status == http.StatusUnauthorized:
		x.meOK = time.Time{}
		err = fmt.Errorf("%w %s (the token for %s is refused) — join again: %s hub join %s <code>", errRemoved, tok.URL, tok.Member, x.prog(), tok.URL)
	default:
		x.meOK = time.Time{}
	}
	x.lastErr = err.Error()
	return err
}

func (x *Inbox) prog() string {
	if x.o.Env.Prog == "" {
		return "cairn"
	}
	return x.o.Env.Prog
}

// watch pings the hub every PingEvery while a stream is open and re-reads the token file: a
// join to another hub (or as another member) or a removal ends the stream through stop.
func (x *Inbox) watch(ctx context.Context, c *client.Client, tok hubcli.Token, stop func(error)) {
	t := time.NewTicker(PingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if _, now, err := x.o.Env.Client(false); err != nil || now.URL != tok.URL || now.Member != tok.Member || now.Person != tok.Person {
			stop(errSwitched)
			return
		}
		if err := x.ping(ctx, c, tok); errors.Is(err, errRemoved) {
			stop(err)
			return
		}
	}
}

// baseline sets the badge to the handoffs that wait on me now, so an app started in the
// morning shows them (not only events that come later). Missed events for them do not count
// again.
func (x *Inbox) baseline(ctx context.Context, c *client.Client, tok hubcli.Token) {
	lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	vs, err := c.List(lctx, "inbox")
	cancel()
	if err != nil {
		return // the next start (or hub switch) tries again; events still count
	}
	now := x.o.Now()
	n, urgent, ids := 0, 0, map[string]bool{}
	for _, v := range vs {
		if !notifypolicy.WaitsOn(v, tok.Member, tok.Role) {
			continue
		}
		n++
		ids[v.ID] = true
		if v.State != handoff.StateSubmitted || v.Due != nil && v.Due.Sub(now) <= 24*time.Hour {
			urgent++ // someone is blocked on me (or it is due within a day)
		}
	}
	x.mu.Lock()
	x.unread, x.urgent, x.counted, x.baselined = n, urgent, ids, true
	x.mu.Unlock()
}

// handle counts one event and notifies by the policy.
// A missed event only counts and joins the combined "while you were away" toast.
func (x *Inbox) handle(ctx context.Context, c *client.Client, me string, ev client.Event, missed bool) {
	gctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	v, err := c.Get(gctx, ev.Handoff)
	cancel()
	if err != nil {
		v = client.View{} // decide on the event alone: no due date, so a digest at most
	}
	if ev.Title == "" {
		ev.Title = v.Title
	}
	now := x.o.Now()
	cfg := x.o.Notify()
	imm, dig := notifypolicy.Decide(ev, v, me, now, cfg)
	urgent := imm
	if !imm && dig {
		urgent, _ = notifypolicy.Decide(ev, v, me, now, notifypolicy.Config{Digest: cfg.Digest})
	}
	x.mu.Lock()
	x.lastID = fmt.Sprint(ev.ID)
	x.save()
	if (imm || dig) && (!missed || !x.counted[ev.Handoff]) {
		x.unread++
		if urgent {
			x.urgent++
		}
	}
	switch {
	case missed:
		if imm || dig {
			x.away = append(x.away, ev)
		}
		imm = false
	case imm:
	case urgent:
		x.held = append(x.held, ev)
	case dig && len(cfg.Digest) > 0:
		x.pending = append(x.pending, ev)
		// No digest times: nothing to queue for; the badge counted it.
	}
	x.mu.Unlock()
	if imm {
		x.toast(headline(ev), line(ev))
	}
}

// flushAway shows the one combined toast for missed events, unless it is quiet hours (then a
// later tick shows it).
func (x *Inbox) flushAway(now time.Time) {
	if notifypolicy.InQuiet(now, x.o.Notify()) {
		return
	}
	x.mu.Lock()
	away := x.away
	x.away = nil
	x.mu.Unlock()
	if len(away) > 0 {
		x.toast(fmt.Sprintf("cairn hub: %d update(s) while you were away", len(away)), lines(away))
	}
}

// tick flushes urgent events held through quiet hours and shows the digest when it is due.
func (x *Inbox) tick(now time.Time) {
	cfg := x.o.Notify()
	quiet := notifypolicy.InQuiet(now, cfg)
	var held, digest []client.Event
	x.mu.Lock()
	if !quiet && len(x.held) > 0 {
		held, x.held = x.held, nil
	}
	if len(cfg.Digest) == 0 {
		x.pending = nil // the digest was turned off: its queue goes (the badge kept the count)
	}
	if x.nextDigest.IsZero() {
		from := now
		if !x.lastDigest.IsZero() && x.lastDigest.Before(now) {
			from = x.lastDigest // a digest time passed while the app was down: due now
		}
		x.nextDigest = notifypolicy.NextDigest(from, cfg)
	} else if !now.Before(x.nextDigest) {
		if !quiet {
			digest, x.pending = x.pending, nil
		}
		x.nextDigest = notifypolicy.NextDigest(now, cfg)
		x.lastDigest = now
		x.save()
	}
	x.mu.Unlock()
	x.flushAway(now)
	if len(held) > 0 {
		x.toast(fmt.Sprintf("cairn hub: %d waiting for you", len(held)), lines(held))
	}
	if len(digest) > 0 {
		x.toast(fmt.Sprintf("cairn hub: %d update(s)", len(digest)), lines(digest))
	}
}

func (x *Inbox) toast(title, text string) {
	if x.o.Toast != nil {
		x.o.Toast(clean(title, 120), clean(text, 600))
	}
}

func headline(ev client.Event) string {
	switch ev.Kind {
	case "needs-person":
		return "cairn hub: needs you"
	case "final-call":
		return "cairn hub: final call, your accept"
	case "new":
		return "cairn hub: new handoff, due soon"
	}
	return "cairn hub: " + ev.Kind
}

func line(ev client.Event) string {
	s := "#" + ev.Handoff + " " + ev.Title
	if ev.From != "" && ev.Kind == "new" {
		s += " (from " + ev.From + ")"
	}
	return s
}

func lines(evs []client.Event) string {
	var b strings.Builder
	for i, ev := range evs {
		if i == 5 {
			fmt.Fprintf(&b, "… and %d more", len(evs)-5)
			break
		}
		fmt.Fprintf(&b, "%s: %s\n", ev.Kind, line(ev))
	}
	return strings.TrimRight(b.String(), "\n")
}

// clean drops control and bidi characters (hub text is written by other members) and cuts
// the text to n runes for a toast.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r < 0x20, r == 0x7f, r >= 0x80 && r < 0xa0, r == '\u2028', r == '\u2029',
			r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069', r == '\u200e', r == '\u200f':
			return -1
		}
		return r
	}, s)
	if rs := []rune(s); len(rs) > n {
		s = string(rs[:n-1]) + "…"
	}
	return s
}
