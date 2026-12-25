package desk

import (
	"context"
	"encoding/json"
	"time"
)

// hostSource is the terminal session host (`cairn-desk run`, package
// internal/desk/host): the sessions a terminal runs, each with one input
// queue the UI and the CLI share. The desk reads it through this interface;
// Options.Host is nil until the host package is wired in, which lists none.
type hostSource interface {
	// List is the running hosted sessions.
	List() ([]HostInfo, error)
	// Dial connects to one of them.
	Dial(HostInfo) (hostClient, error)
}

// hostClient is one hosted session's channel.
type hostClient interface {
	// Send queues text from "ui" or "cli"; it returns the item and its
	// place in the queue (0: typed at once).
	Send(ctx context.Context, text, from string) (HostItem, int, error)
	Queue(ctx context.Context) ([]HostItem, error)
	Drop(ctx context.Context, id string) error
	// Move puts item id at position pos (0: next).
	Move(ctx context.Context, id string, pos int) error
	Status(ctx context.Context) (HostStatus, error)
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
}

// HostApproval is one open permission request.
type HostApproval struct {
	ID    string
	Tool  string
	Input json.RawMessage
}

// noHost is the host source before the host package is wired in.
type noHost struct{}

func (noHost) List() ([]HostInfo, error)            { return nil, nil }
func (noHost) Dial(HostInfo) (hostClient, error)    { return nil, errNoHost }
func (s *Server) host() hostSource                  { return s.o.Host }
