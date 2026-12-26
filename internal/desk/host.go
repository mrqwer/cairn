package desk

import (
	"context"
	"encoding/json"
	"time"

	"github.com/mrqwer/cairn/v4/internal/desk/host"
)

// hostSource is the terminal session host (`cairn-desk run`, package
// internal/desk/host): the sessions a terminal runs, each with one input
// queue the UI and the CLI share. The desk reads it through this interface;
// Options.Host defaults to the registry under the desk's state dir.
type hostSource interface {
	// List is the running hosted sessions.
	List() ([]HostInfo, error)
	// Dial connects to one of them.
	Dial(HostInfo) (hostClient, error)
}

// hostClient is one hosted session's channel.
type hostClient interface {
	// Send queues text from "ui" or "cli"; it returns the item and its
	// place in the queue (1: next).
	Send(ctx context.Context, text, from string) (HostItem, int, error)
	Queue(ctx context.Context) ([]HostItem, error)
	Drop(ctx context.Context, id string) error
	// Move puts item id at position pos (0: next).
	Move(ctx context.Context, id string, pos int) error
	Status(ctx context.Context) (HostStatus, error)
	// Release types the next queued message although the terminal may
	// hold a draft (the person's "type anyway"), once.
	Release(ctx context.Context) error
	Approvals(ctx context.Context) ([]HostApproval, error)
	// Answer answers an open approval; the second answer (terminal or UI)
	// gets an error.
	Answer(ctx context.Context, id string, allow bool) error
}

// HostInfo names one hosted session.
type HostInfo struct {
	ID      string
	Tool    string // claude | codex
	Dir     string // its working directory
	Account string // cairn account ("" or "main": the tool's own folder)
	Started time.Time
	info    host.Info // the registry entry (with its secret: never shown)
}

// HostItem is one queued message.
type HostItem struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	From string    `json:"from"`
	At   time.Time `json:"at"`
}

// HostStatus is a hosted session's state (working | waits | idle) and the
// tool's conversation id (its transcript), "" until known.
type HostStatus struct {
	State        string
	Conversation string
	QueueLen     int
	// Held: why the queue waits although the tool is idle ("unsent text
	// in the terminal"), or "".
	Held string
}

// HostApproval is one open permission request.
type HostApproval struct {
	ID    string
	Tool  string
	Input json.RawMessage
}

// hostRegistry is the host source over the sessions `cairn-desk run`
// registered under state (host.List, host.Dial).
type hostRegistry struct{ state string }

func (h hostRegistry) List() ([]HostInfo, error) {
	is, err := host.List(h.state)
	out := make([]HostInfo, 0, len(is))
	for _, i := range is {
		out = append(out, HostInfo{ID: i.ID, Tool: i.Tool, Dir: i.CWD, Account: i.Account, Started: i.Started, info: i})
	}
	return out, err
}

func (hostRegistry) Dial(i HostInfo) (hostClient, error) {
	c, err := host.Dial(i.info)
	if err != nil {
		return nil, err
	}
	return hostConn{c}, nil
}

// hostConn is one host.Client as a hostClient: the desk counts queue
// places from 0 (0: next), the host from 1.
type hostConn struct{ c *host.Client }

func item(i host.Item) HostItem { return HostItem{ID: i.ID, Text: i.Text, From: i.From, At: i.At} }

func (h hostConn) Send(ctx context.Context, text, from string) (HostItem, int, error) {
	it, pos, err := h.c.Send(ctx, text, from)
	return item(it), pos, err
}

func (h hostConn) Queue(ctx context.Context) ([]HostItem, error) {
	is, err := h.c.Queue(ctx)
	out := make([]HostItem, 0, len(is))
	for _, i := range is {
		out = append(out, item(i))
	}
	return out, err
}

func (h hostConn) Drop(ctx context.Context, id string) error { return h.c.Drop(ctx, id) }

func (h hostConn) Move(ctx context.Context, id string, pos int) error {
	return h.c.Move(ctx, id, pos+1)
}

func (h hostConn) Release(ctx context.Context) error { return h.c.Release(ctx) }

func (h hostConn) Status(ctx context.Context) (HostStatus, error) {
	st, err := h.c.Status(ctx)
	return HostStatus{State: st.State, Conversation: st.Conversation, QueueLen: st.QueueLen, Held: st.Held}, err
}

// Approvals: the host summarises the call (command, path or URL); the
// card shows it as the input's command.
func (h hostConn) Approvals(ctx context.Context) ([]HostApproval, error) {
	as, err := h.c.Approvals(ctx)
	out := make([]HostApproval, 0, len(as))
	for _, a := range as {
		in, _ := json.Marshal(map[string]string{"command": a.Summary})
		out = append(out, HostApproval{ID: a.ID, Tool: a.Tool, Input: in})
	}
	return out, err
}

func (h hostConn) Answer(ctx context.Context, id string, allow bool) error {
	return h.c.Answer(ctx, id, allow)
}

func (s *Server) host() hostSource { return s.o.Host }
