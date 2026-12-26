package host

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Info is one running host as its registry file says.
type Info struct {
	ID      string    `json:"id"`
	Tool    string    `json:"tool"`
	Account string    `json:"account,omitempty"`
	PID     int       `json:"pid"`       // the host (cairn-desk run)
	Child   int       `json:"child_pid"` // the tool
	Started time.Time `json:"started"`
	// ProcStart identifies the host process beyond its pid (a reused pid
	// has another start); "" when the system does not say.
	ProcStart string `json:"proc_start,omitempty"`
	CWD       string `json:"cwd"`
	// Conversation is claude's session id or codex's thread id, once a hook
	// told it.
	Conversation string `json:"conversation,omitempty"`
	Endpoint     string `json:"endpoint"` // unix socket path or named pipe
	Secret       string `json:"secret"`   // sent with every request
}

// Item is one queued message.
type Item struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	From string    `json:"from"` // ui or cli
	At   time.Time `json:"at"`
}

// States of a hosted tool.
const (
	StateWorking = "working"
	StateWaits   = "waits" // a permission prompt waits on the person
	StateIdle    = "idle"
)

// Status is the host's view of the tool.
type Status struct {
	State        string `json:"state"`
	Conversation string `json:"conversation,omitempty"`
	QueueLen     int    `json:"queue_len"`
	// Held says why queued messages wait although the tool is idle:
	// "unsent text in the terminal" while its input line may hold a draft
	// (they are never typed onto one); "" otherwise.
	Held string `json:"held,omitempty"`
}

// Approval is a permission prompt of the tool that can still be answered
// from outside the terminal.
type Approval struct {
	ID      string    `json:"id"`
	Tool    string    `json:"tool"`    // the tool call's name, e.g. Bash
	Summary string    `json:"summary"` // command, path or URL (redacted), or the input
	At      time.Time `json:"at"`
}

// ErrAnswered is Answer's error when the prompt was answered already (in
// the terminal or by an earlier Answer) or is being answered there.
var ErrAnswered = errors.New("already answered")

// HostsDir is where the registry files of state's hosts live.
func HostsDir(state string) string { return filepath.Join(state, "hosts") }

// List returns the running hosts, oldest first. Files of hosts that ended
// without cleaning up are ignored (and removed).
func List(state string) ([]Info, error) {
	dir := HostsDir(state)
	es, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, e := range es {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || !e.Type().IsRegular() {
			continue
		}
		info, err := readInfo(filepath.Join(dir, name))
		if err != nil || info.ID+".json" != name {
			continue
		}
		if !alive(info.PID, info.ProcStart) {
			removeHostFiles(dir, info)
			continue
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out, nil
}

func readInfo(path string) (Info, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Info{}, err
	}
	var info Info
	if err := json.Unmarshal(b, &info); err != nil {
		return Info{}, err
	}
	if !validID(info.ID) || info.PID <= 0 || info.Endpoint == "" || info.Secret == "" {
		return Info{}, errors.New("host: bad registry file")
	}
	return info, nil
}

// Client talks to one host. Every call is one short connection.
type Client struct{ info Info }

// Dial checks that the host answers (with the right secret).
func Dial(info Info) (*Client, error) {
	c := &Client{info: info}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.Status(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// Close releases the client (it holds no connection between calls).
func (c *Client) Close() {}

// Send queues text; position is 1-based.
func (c *Client) Send(ctx context.Context, text, from string) (Item, int, error) {
	r, err := c.call(ctx, request{Op: "send", Text: text, From: from})
	if err != nil {
		return Item{}, 0, err
	}
	if r.Item == nil {
		return Item{}, 0, errors.New("host: no item in the answer")
	}
	return *r.Item, r.Position, nil
}

// Queue lists the queued messages, next first.
func (c *Client) Queue(ctx context.Context) ([]Item, error) {
	r, err := c.call(ctx, request{Op: "queue"})
	return r.Items, err
}

// Drop removes a queued message.
func (c *Client) Drop(ctx context.Context, id string) error {
	_, err := c.call(ctx, request{Op: "drop", ID: id})
	return err
}

// Move puts a queued message at 1-based position pos.
func (c *Client) Move(ctx context.Context, id string, pos int) error {
	_, err := c.call(ctx, request{Op: "move", ID: id, Pos: pos})
	return err
}

// Release types the next queued message although the terminal's input
// line may hold a draft (Status.Held), as soon as the tool is idle and no
// prompt is open, without the quiet wait; once. The person asks for it
// ("type anyway"); whatever is in the line is sent with it.
func (c *Client) Release(ctx context.Context) error {
	_, err := c.call(ctx, request{Op: "release"})
	return err
}

// Status is the tool's state.
func (c *Client) Status(ctx context.Context) (Status, error) {
	r, err := c.call(ctx, request{Op: "status"})
	if err != nil {
		return Status{}, err
	}
	if r.Status == nil {
		return Status{}, errors.New("host: no status in the answer")
	}
	return *r.Status, nil
}

// Approvals lists the prompts that can be answered from here.
func (c *Client) Approvals(ctx context.Context) ([]Approval, error) {
	r, err := c.call(ctx, request{Op: "approvals"})
	return r.Approvals, err
}

// Answer allows or denies a prompt; ErrAnswered when it was answered
// already.
func (c *Client) Answer(ctx context.Context, id string, allow bool) error {
	_, err := c.call(ctx, request{Op: "answer", ID: id, Allow: allow})
	return err
}

// request is one line a client sends.
type request struct {
	Secret  string          `json:"secret"`
	Op      string          `json:"op"`
	Text    string          `json:"text,omitempty"`
	From    string          `json:"from,omitempty"`
	ID      string          `json:"id,omitempty"`
	Pos     int             `json:"pos,omitempty"`
	Allow   bool            `json:"allow,omitempty"`
	Event   string          `json:"event,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// response is the one line a host answers.
type response struct {
	Error     string     `json:"error,omitempty"`
	Answered  bool       `json:"answered,omitempty"` // Error is ErrAnswered
	Item      *Item      `json:"item,omitempty"`
	Position  int        `json:"position,omitempty"`
	Items     []Item     `json:"items,omitempty"`
	Status    *Status    `json:"status,omitempty"`
	Approvals []Approval `json:"approvals,omitempty"`
	Out       string     `json:"out,omitempty"` // a hook's stdout
}

// maxLine bounds one request or response.
const maxLine = 8 << 20

func (c *Client) call(ctx context.Context, req request) (response, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	conn, err := dial(ctx, c.info.Endpoint)
	if err != nil {
		return response{}, fmt.Errorf("host %s: %w", c.info.ID, err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	}
	req.Secret = c.info.Secret
	b, err := json.Marshal(req)
	if err != nil {
		return response{}, err
	}
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return response{}, fmt.Errorf("host %s: %w", c.info.ID, err)
	}
	var r response
	if err := json.NewDecoder(io.LimitReader(conn, maxLine)).Decode(&r); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return response{}, fmt.Errorf("host %s: %w", c.info.ID, err)
	}
	if r.Answered {
		return r, ErrAnswered
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	return r, nil
}

func sameSecret(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// validID: a host id is 16 lower-case hex digits.
func validID(s string) bool {
	if len(s) != 16 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
