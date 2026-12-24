package hub

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

const maxBody = 1 << 20

// call is an authenticated request: the caller and the member list read for it.
type call struct {
	who
	m     members
	roles map[string]string
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// modelErr maps the handoff model's errors to HTTP statuses.
func modelErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, handoff.ErrForbidden):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, handoff.ErrConflict):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, handoff.ErrInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "internal error")
	}
}

// decode reads a JSON body of at most maxBody bytes; unknown fields are refused.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body over %d KiB", maxBody>>10))
		} else {
			writeErr(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		}
		return false
	}
	return true
}

func (s *server) authed(h func(http.ResponseWriter, *http.Request, call)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := bearer(r)
		if tok == "" {
			writeErr(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		m, err := readMembers(s.data)
		if err != nil {
			s.log.Print(err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return
		}
		wh, ok := authenticate(m, tok)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unknown token (removed from the hub? run hub join again)")
			return
		}
		h(w, r, call{who: wh, m: m, roles: m.roles()})
	}
}

// maxJoinBuckets bounds the join rate table (addresses seen in the last minute).
const maxJoinBuckets = 10_000

// allowJoin counts a join attempt from ip: at most joinTries per minute. When the table is
// full, expired buckets go; if it is still full, only addresses it already tracks get in (a
// spray of new addresses cannot reset anyone's count).
func (s *server) allowJoin(ip string) bool {
	s.joinMu.Lock()
	defer s.joinMu.Unlock()
	now := s.now()
	fresh := func(ts []time.Time) []time.Time {
		return slices.DeleteFunc(ts, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
	}
	ts, known := s.joinTries[ip]
	ts = fresh(ts)
	if !known && len(s.joinTries) >= maxJoinBuckets {
		for k, v := range s.joinTries {
			if v = fresh(v); len(v) == 0 {
				delete(s.joinTries, k)
			} else {
				s.joinTries[k] = v
			}
		}
		if len(s.joinTries) >= maxJoinBuckets {
			return false
		}
	}
	if len(ts) >= joinTries {
		s.joinTries[ip] = ts
		return false
	}
	s.joinTries[ip] = append(ts, now)
	return true
}

// clientIP is the address the join rate limit counts. Without --behind-proxy it is the TCP
// peer; the header is never trusted. Behind a proxy (loopback listen only) it is the
// right-most X-Forwarded-For entry that is not a loopback hop: the address the proxy itself
// appended. Entries further left are the client's own words. A right-most entry that is not
// an address means the proxy did not write it: the peer counts.
func (s *server) clientIP(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	if !s.behindProxy {
		return ip
	}
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a := net.ParseIP(strings.TrimSpace(hops[i]))
		if a == nil {
			return ip
		}
		if !a.IsLoopback() {
			return a.String()
		}
	}
	return ip
}

func (s *server) handleJoin(w http.ResponseWriter, r *http.Request) {
	if !s.allowJoin(s.clientIP(r)) {
		writeErr(w, http.StatusTooManyRequests, "too many join attempts; wait a minute")
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	j, err := join(s.data, in.Code, s.now())
	switch {
	case errors.Is(err, errBadCode), errors.Is(err, errExpiredCode):
		writeErr(w, http.StatusUnauthorized, err.Error())
	case err != nil:
		s.log.Print(err)
		writeErr(w, http.StatusInternalServerError, "internal error")
	default:
		s.log.Printf("%s joined as %s", j.Member, j.Role)
		writeJSON(w, http.StatusOK, j)
	}
}

func (s *server) handleMe(w http.ResponseWriter, _ *http.Request, c call) {
	writeJSON(w, http.StatusOK, client.Me{Member: c.Member, Role: c.Role, Agent: c.Agent})
}

func (s *server) handleMembers(w http.ResponseWriter, _ *http.Request, c call) {
	out := []client.Member{}
	for _, r := range c.m.Members {
		out = append(out, client.Member{Name: r.Name, Role: r.Role, Joined: r.Joined})
	}
	slices.SortFunc(out, func(a, b client.Member) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, http.StatusOK, out)
}

// view adds what the API computes to a handoff.
func view(h handoff.Handoff, roles map[string]string, now time.Time) client.View {
	v := client.View{Handoff: h, WaitingOn: h.WaitingOn(roles), Warnings: handoff.Warnings(h), Agenda: h.Agenda()}
	if !h.State.Terminal() && !h.StateSince.IsZero() {
		v.WaitingForSeconds = int64(now.Sub(h.StateSince) / time.Second)
	}
	return v
}

// inbox: open and sent to me (or my unclaimed role), or waiting on me.
func inInbox(h handoff.Handoff, c call) bool {
	if h.State.Terminal() {
		return false
	}
	if h.Side(c.Member, c.roles) == "receiver" {
		return true
	}
	return h.WaitingOn(c.roles) == c.Member
}

func (s *server) handleList(w http.ResponseWriter, r *http.Request, c call) {
	filter := cmp.Or(r.URL.Query().Get("filter"), "mine")
	if filter != "mine" && filter != "inbox" && filter != "all" {
		writeErr(w, http.StatusBadRequest, "filter is mine, inbox or all")
		return
	}
	now := s.now()
	out := []client.View{}
	s.mu.Lock()
	for _, h := range s.handoffs {
		ok := filter == "all" ||
			filter == "mine" && h.Side(c.Member, c.roles) != "" ||
			filter == "inbox" && inInbox(*h, c)
		if ok {
			out = append(out, view(*h, c.roles, now))
		}
	}
	s.mu.Unlock()
	// Open first; then by due date (none last); then the longest waiting.
	slices.SortFunc(out, func(a, b client.View) int {
		if d := cmpBool(a.State.Terminal(), b.State.Terminal()); d != 0 {
			return d
		}
		if d := cmpDue(a.Due, b.Due); d != 0 {
			return d
		}
		if d := a.StateSince.Compare(b.StateSince); d != 0 {
			return d
		}
		return cmp.Compare(atoi(a.ID), atoi(b.ID))
	})
	writeJSON(w, http.StatusOK, out)
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

func cmpDue(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return a.Compare(*b)
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// recipient checks that to names a member or a role in use.
func recipient(m members, field, to string) error {
	if to == "" || m.find(to) >= 0 || slices.Contains(m.rolesInUse(), to) {
		return nil
	}
	return fmt.Errorf("%w: %s %q is neither a member nor a role (roles: %s)", handoff.ErrInvalid, field, to, strings.Join(m.rolesInUse(), ", "))
}

func (s *server) handleCreate(w http.ResponseWriter, r *http.Request, c call) {
	var in client.NewHandoff
	if !decode(w, r, &in) {
		return
	}
	if in.To == "" {
		modelErr(w, fmt.Errorf("%w: to is required", handoff.ErrInvalid))
		return
	}
	for _, f := range [][2]string{{"to", in.To}, {"verify_by", in.VerifyBy}} {
		if err := recipient(c.m, f[0], f[1]); err != nil {
			modelErr(w, err)
			return
		}
	}
	now := s.now()
	h, err := handoff.New(handoff.Actor{Member: c.Member, Agent: c.Agent}, in.To, in.Title, in.Kind, in.Spec, in.Contract,
		handoff.Options{Ref: in.Ref, Parent: in.Parent, VerifyBy: in.VerifyBy, Direct: in.Direct, Mode: in.Mode,
			MaxAgentTurns: in.MaxAgentTurns, Due: in.Due}, now)
	if err != nil {
		modelErr(w, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.Parent != "" && s.handoffs[in.Parent] == nil {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("parent handoff %q does not exist", in.Parent))
		return
	}
	if err := s.add(&h, c.roles, now); err != nil {
		s.log.Print(err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusCreated, view(h, c.roles, now))
}

// add stores a new handoff under the next id and notifies its receivers. Holds s.mu.
func (s *server) add(h *handoff.Handoff, roles map[string]string, now time.Time) error {
	h.ID = strconv.Itoa(s.nextID)
	if err := saveHandoff(s.data, *h); err != nil {
		return err
	}
	s.register(h, roles, now)
	return nil
}

// register takes a saved new handoff (id s.nextID) into memory and sends its "new" event.
// Holds s.mu.
func (s *server) register(h *handoff.Handoff, roles map[string]string, now time.Time) {
	s.nextID++
	s.handoffs[h.ID] = h
	// Urgent: the receiver blocks the sender now (a direct handoff is a final call) or soon.
	urgent := h.Direct || h.Due != nil && h.Due.Sub(now) <= 24*time.Hour
	e := client.Event{Event: handoff.Event{Kind: "new", Handoff: h.ID, Urgent: urgent}, Title: h.Title, From: h.From}
	if _, ok := roles[h.To]; ok {
		e.To = []string{h.To}
	} else {
		e.Role = h.To
	}
	s.record(now, e)
}

func (s *server) handleGet(w http.ResponseWriter, r *http.Request, c call) {
	s.mu.Lock()
	h := s.handoffs[r.PathValue("id")]
	var v client.View
	if h != nil {
		v = view(*h, c.roles, s.now())
	}
	s.mu.Unlock()
	if h == nil {
		writeErr(w, http.StatusNotFound, "no such handoff")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *server) handlePost(w http.ResponseWriter, r *http.Request, c call) {
	var m handoff.Message
	if !decode(w, r, &m) {
		return
	}
	// The author is the token's, never the body's; Seq and At are the model's. Rev is kept:
	// an accept names the revision the person read (the model sets it on every other op).
	m.By = handoff.Actor{Member: c.Member, Agent: c.Agent}
	m.Seq, m.At = 0, time.Time{}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.PathValue("id")
	h := s.handoffs[id]
	if h == nil {
		writeErr(w, http.StatusNotFound, "no such handoff")
		return
	}
	now := s.now()
	nh := *h // Apply clones what it changes, so h stays as it was on error
	evs, err := nh.Apply(m, c.roles, now)
	if err != nil {
		modelErr(w, err)
		return
	}
	// The verify child is built and written before the completed parent, so a completed
	// handoff never lacks its child: if the child cannot be made the accept is refused, and if
	// the parent cannot be written the child is removed again.
	var child *handoff.Handoff
	if slices.ContainsFunc(evs, func(e handoff.Event) bool { return e.Kind == "verify" }) {
		ch, err := buildVerify(nh, c.m, now)
		if err != nil {
			modelErr(w, fmt.Errorf("%w: cannot create the verify handoff: %v", handoff.ErrConflict, err))
			return
		}
		ch.ID = strconv.Itoa(s.nextID)
		if err := saveHandoff(s.data, ch); err != nil {
			s.log.Print(err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return
		}
		child = &ch
	}
	if err := saveHandoff(s.data, nh); err != nil {
		if child != nil {
			if rerr := os.Remove(handoffPath(s.data, child.ID)); rerr != nil {
				s.log.Printf("handoff %s: verify child %s not removed after a failed save: %v", id, child.ID, rerr)
			}
		}
		s.log.Print(err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	s.handoffs[id] = &nh
	for _, e := range evs {
		if e.Kind != "verify" {
			s.record(now, client.Event{Event: e, Title: nh.Title})
		}
	}
	if child != nil {
		s.register(child, c.roles, now)
	}
	writeJSON(w, http.StatusOK, view(nh, c.roles, now))
}

// Limits of the verify child's header, so the child always fits in MaxSpec.
const (
	verifyHeader = 32 << 10 // bytes of conditions and resolved points
	verifyLine   = 300      // runes per condition, point text and resolution
)

// buildVerify makes the verify child of a completed handoff: from its receiver (who did the
// work) to VerifyBy, direct (one accept closes it), carrying the contract, the "yes, if"
// conditions and the resolved points (cut to fit; the full ones stay on the parent).
func buildVerify(p handoff.Handoff, m members, now time.Time) (handoff.Handoff, error) {
	if err := recipient(m, "verify_by", p.VerifyBy); err != nil {
		return handoff.Handoff{}, err
	}
	from := cmp.Or(p.Receiver, p.From)
	if from == p.VerifyBy {
		from = p.From
	}
	if from == p.VerifyBy {
		return handoff.Handoff{}, fmt.Errorf("verify_by %s is the only side", p.VerifyBy)
	}
	rev := p.Revs[len(p.Revs)-1]
	var b strings.Builder
	fmt.Fprintf(&b, "# Verify #%s: %s\n\n", p.ID, p.Title)
	if p.Ref != "" {
		fmt.Fprintf(&b, "Ref: %s\n\n", p.Ref)
	}
	// list writes one line per item while the header has room, then counts the rest.
	list := func(head, what string, lines []string) {
		if len(lines) == 0 {
			return
		}
		b.WriteString(head)
		for i, l := range lines {
			if b.Len()+len(l) > verifyHeader {
				fmt.Fprintf(&b, "- (%d more %s in #%s)\n", len(lines)-i, what, p.ID)
				break
			}
			b.WriteString(l)
		}
		b.WriteString("\n")
	}
	var conds, pts []string
	for _, c := range p.Conditions {
		conds = append(conds, fmt.Sprintf("- [ ] %s\n", truncRunes(c, verifyLine)))
	}
	for _, pt := range p.Points {
		if pt.Status == "resolved" {
			pts = append(pts, fmt.Sprintf("- #%d %s → %s\n", pt.ID, truncRunes(pt.Text, verifyLine), truncRunes(cmp.Or(pt.Resolution, "resolved"), verifyLine)))
		}
	}
	list("## Conditions (accepted with \"yes, if\")\n\n", "conditions", conds)
	list("## Resolved points\n\n", "points", pts)
	fmt.Fprintf(&b, "## Spec (revision %d)\n\n", rev.N)
	spec := b.String()
	if room := handoff.MaxSpec - len(spec); len(rev.Spec) > room {
		spec += rev.Spec[:max(room-64, 0)] + "\n\n[truncated: see the parent handoff]\n"
	} else {
		spec += rev.Spec
	}
	h, err := handoff.New(handoff.Actor{Member: from}, p.VerifyBy, truncRunes("Verify: "+p.Title, handoff.MaxTitle), handoff.KindVerify,
		strings.ToValidUTF8(spec, ""), rev.Contract, handoff.Options{Ref: p.Ref, Parent: p.ID, Direct: true, Mode: p.Mode}, now)
	if err != nil {
		return handoff.Handoff{}, err
	}
	h.Conditions = slices.Clone(p.Conditions)
	return h, nil
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
