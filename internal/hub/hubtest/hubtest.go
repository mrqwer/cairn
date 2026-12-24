// Package hubtest runs a real hub (hub.NewHandler) on httptest for the tests of the packages
// built on the hub client, and joins members into private state dirs.
package hubtest

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/hub"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
)

// Hub is a test hub.
type Hub struct {
	t   *testing.T
	Dir string
	URL string
}

// New starts a hub on a temp dir; it stops with the test.
func New(t *testing.T) *Hub {
	t.Helper()
	dir := t.TempDir()
	h, closeFn, err := hub.NewHandler(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(func() { closeFn(); ts.Close() })
	return &Hub{t: t, Dir: dir, URL: ts.URL}
}

// Member is one joined member: its state dir (token file written there), Env and clients.
type Member struct {
	Name, Role, State string
	Env               hubcli.Env
	Person, Agent     *client.Client
}

// Join invites and joins name with role, storing the tokens in a fresh state dir.
func (h *Hub) Join(name, role string) *Member {
	h.t.Helper()
	code, err := hub.Invite(h.Dir, name, role, time.Now())
	if err != nil {
		h.t.Fatal(err)
	}
	m, r, pt, at, err := (&client.Client{URL: h.URL}).Join(context.Background(), code)
	if err != nil {
		h.t.Fatal(err)
	}
	state := h.t.TempDir()
	if err := hubcli.SaveToken(state, hubcli.Token{URL: h.URL, Member: m, Role: r, Person: pt, Agent: at, Joined: time.Now()}); err != nil {
		h.t.Fatal(err)
	}
	return &Member{
		Name: m, Role: r, State: state,
		Env:    hubcli.Env{Prog: "cairn", StateDir: func() (string, error) { return state, nil }},
		Person: &client.Client{URL: h.URL, Token: pt},
		Agent:  &client.Client{URL: h.URL, Token: at},
	}
}

// Spec is a spec body with every template section.
const Spec = "# Context\nc\n# What is needed\nw\n# Contract\nGET /x\n# Acceptance criteria\n- a\n# Out of scope\nnone\n"
