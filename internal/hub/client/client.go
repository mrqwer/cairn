// Package client talks to a cairn hub over its JSON API (/v1) with a member token.
// It also holds the wire types the hub server answers with.
package client

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
)

// Member is one team member as the hub lists them.
type Member struct {
	Name   string    `json:"name"`
	Role   string    `json:"role"`
	Joined time.Time `json:"joined"`
}

// Me is who a token belongs to.
type Me struct {
	Member string `json:"member"`
	Role   string `json:"role"`
	Agent  bool   `json:"agent,omitempty"`
}

// View is a handoff as the API returns it: the model plus what the hub computes.
type View struct {
	handoff.Handoff
	WaitingOn         string          `json:"waiting_on,omitempty"`
	WaitingForSeconds int64           `json:"waiting_for_seconds"`
	Warnings          []string        `json:"warnings,omitempty"`
	Agenda            []handoff.Point `json:"agenda,omitempty"`
}

// NewHandoff is the body of POST /v1/handoffs. The sender is the token's member.
type NewHandoff struct {
	To            string       `json:"to"`
	Title         string       `json:"title"`
	Kind          handoff.Kind `json:"kind"`
	Spec          string       `json:"spec"`
	Contract      string       `json:"contract,omitempty"`
	Ref           string       `json:"ref,omitempty"`
	Parent        string       `json:"parent,omitempty"`
	VerifyBy      string       `json:"verify_by,omitempty"`
	Direct        bool         `json:"direct,omitempty"`
	Mode          handoff.Mode `json:"mode,omitempty"`
	MaxAgentTurns int          `json:"max_agent_turns,omitempty"`
	Due           *time.Time   `json:"due,omitempty"`
}

// Event is one notification on /v1/events. ID is the SSE id (monotonic per hub).
// A "new" event to an unclaimed role has Role set and goes to every member of it but From.
type Event struct {
	ID int64     `json:"id"`
	At time.Time `json:"at"`
	handoff.Event
	Title string `json:"title,omitempty"`
	Role  string `json:"role,omitempty"`
	From  string `json:"from,omitempty"`
}

// APIError is a non-2xx answer of the hub.
type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string { return fmt.Sprintf("hub: %s (HTTP %d)", e.Msg, e.Status) }

// TrustError: the hub's TLS certificate is not trusted on this machine (self-signed, or a
// company CA the system does not know). Its message says how to trust it.
type TrustError struct {
	URL string
	Err error
}

func (e *TrustError) Error() string {
	return fmt.Sprintf("the hub's certificate is not trusted here (%v). It is self-signed or from a company CA: "+
		"get its CA certificate (a PEM file) from whoever runs the hub and join with it: hub join %s CODE --ca ca.pem", e.Err, e.URL)
}

// Unwrap is not given on purpose: callers that print "check the network" for a url.Error
// would hide the fix above.

// trust turns a certificate verification failure into a TrustError.
func trust(u string, err error) error {
	var cve *tls.CertificateVerificationError
	var uae x509.UnknownAuthorityError
	switch {
	case errors.As(err, &cve):
		return &TrustError{URL: strings.TrimRight(u, "/"), Err: cve.Err}
	case errors.As(err, &uae):
		return &TrustError{URL: strings.TrimRight(u, "/"), Err: uae}
	}
	return err
}

// Client calls one hub with one token (person or agent).
type Client struct {
	URL, Token string
	HTTP       *http.Client
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.URL, "/")+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return trust(c.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return readError(resp)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(out); err != nil {
		return fmt.Errorf("hub: bad answer: %w", err)
	}
	return nil
}

func readError(resp *http.Response) error {
	var e struct {
		Error string `json:"error"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if json.Unmarshal(b, &e) != nil || e.Error == "" {
		e.Error = strings.TrimSpace(string(b))
		if e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
	}
	return &APIError{Status: resp.StatusCode, Msg: e.Error}
}

// Join redeems a one-time join code and returns the member's two tokens.
func (c *Client) Join(ctx context.Context, code string) (member, role, personToken, agentToken string, err error) {
	var r struct {
		Member      string `json:"member"`
		Role        string `json:"role"`
		PersonToken string `json:"person_token"`
		AgentToken  string `json:"agent_token"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/join", map[string]string{"code": code}, &r); err != nil {
		return "", "", "", "", err
	}
	return r.Member, r.Role, r.PersonToken, r.AgentToken, nil
}

// Me returns who the token belongs to.
func (c *Client) Me(ctx context.Context) (Me, error) {
	var m Me
	return m, c.do(ctx, http.MethodGet, "/v1/me", nil, &m)
}

// Members lists the team.
func (c *Client) Members(ctx context.Context) ([]Member, error) {
	var ms []Member
	return ms, c.do(ctx, http.MethodGet, "/v1/members", nil, &ms)
}

// Create sends a new handoff (person token only).
func (c *Client) Create(ctx context.Context, h NewHandoff) (View, error) {
	var v View
	return v, c.do(ctx, http.MethodPost, "/v1/handoffs", h, &v)
}

// List returns handoffs: filter "mine" (I am a side), "inbox" (waiting on me or sent to me
// and open) or "all".
func (c *Client) List(ctx context.Context, filter string) ([]View, error) {
	var vs []View
	return vs, c.do(ctx, http.MethodGet, "/v1/handoffs?filter="+url.QueryEscape(filter), nil, &vs)
}

// Get returns one handoff.
func (c *Client) Get(ctx context.Context, id string) (View, error) {
	var v View
	return v, c.do(ctx, http.MethodGet, "/v1/handoffs/"+url.PathEscape(id), nil, &v)
}

// Post adds a message (the hub sets the author from the token) and returns the handoff.
func (c *Client) Post(ctx context.Context, id string, m handoff.Message) (View, error) {
	var v View
	return v, c.do(ctx, http.MethodPost, "/v1/handoffs/"+url.PathEscape(id)+"/messages", m, &v)
}

// Backoff between reconnects of Events (tests shorten it).
var (
	ReconnectMin = time.Second
	ReconnectMax = 30 * time.Second
)

// Events streams the notifications addressed to the token's member, starting after lastID
// ("" = from now). The first connection is made before it returns, so a bad token or an
// unreachable hub is an error here; later it reconnects with the last seen id, backing off.
// The channel closes when ctx ends or the hub refuses the token.
func (c *Client) Events(ctx context.Context, lastID string) (<-chan Event, error) {
	resp, err := c.openEvents(ctx, lastID)
	if err != nil {
		return nil, err
	}
	ch := make(chan Event)
	go func() {
		defer close(ch)
		wait := ReconnectMin
		for {
			if resp != nil {
				n := 0
				lastID, n = readEvents(ctx, resp.Body, lastID, ch)
				_ = resp.Body.Close()
				if n > 0 {
					wait = ReconnectMin
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = min(wait*2, ReconnectMax)
			resp, err = c.openEvents(ctx, lastID)
			var ae *APIError
			if errors.As(err, &ae) && (ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden) {
				return
			}
		}
	}()
	return ch, nil
}

func (c *Client) openEvents(ctx context.Context, lastID string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+"/v1/events", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "text/event-stream")
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	hc := *c.http()
	hc.Timeout = 0 // a stream: ended by ctx, not a deadline
	resp, err := hc.Do(req)
	if err != nil {
		return nil, trust(c.URL, err)
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		return nil, readError(resp)
	}
	return resp, nil
}

// readEvents reads SSE frames until the stream ends, sending each event; it returns the last
// id seen and how many events came.
func readEvents(ctx context.Context, r io.Reader, lastID string, ch chan<- Event) (string, int) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var id, data string
	n := 0
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if data != "" {
				var e Event
				if json.Unmarshal([]byte(data), &e) == nil {
					if id != "" {
						lastID = id
					} else {
						lastID = strconv.FormatInt(e.ID, 10)
					}
					select {
					case ch <- e:
						n++
					case <-ctx.Done():
						return lastID, n
					}
				}
			}
			id, data = "", ""
		case strings.HasPrefix(line, "id:"):
			id = strings.TrimSpace(line[3:])
		case strings.HasPrefix(line, "data:"):
			data += strings.TrimPrefix(line[5:], " ")
		}
	}
	return lastID, n
}
