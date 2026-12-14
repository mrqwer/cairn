package tmux

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// A command run without a terminal (a cairn web job) that needs one — an
// editor, a login — goes to the owner's tmux instead: a new window in the
// session of the client used last, which that client then shows.

// ErrNoClient: no client is attached to the server.
var ErrNoClient = errors.New("no tmux client is attached")

// LastClient is the client of the server used last: its name and the id
// of the session it shows. ErrNoClient when none is attached (or no
// server runs).
func (c Client) LastClient(ctx context.Context) (name, sessionID string, err error) {
	out, err := c.output(ctx, "list-clients", "-F", "#{client_activity}\t#{client_name}\t#{session_id}")
	if err != nil {
		if noServer(out) {
			return "", "", ErrNoClient
		}
		return "", "", err
	}
	var best int64 = -1
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 3 || !strings.HasPrefix(f[2], "$") {
			continue
		}
		at, _ := strconv.ParseInt(f[0], 10, 64)
		if at > best {
			best, name, sessionID = at, f[1], f[2]
		}
	}
	if name == "" {
		return "", "", ErrNoClient
	}
	return name, sessionID, nil
}

// SwitchClient shows session sessionID ("$n") on client name.
func (c Client) SwitchClient(ctx context.Context, name, sessionID string) error {
	if !strings.HasPrefix(sessionID, "$") {
		return fmt.Errorf("tmux switch-client: %q is not a session id", sessionID)
	}
	_, err := c.output(ctx, "switch-client", "-c", name, "-t", sessionID)
	return err
}

// OpenWindow runs argv in a new window named name of session sessionID,
// made the session's current window (so its clients show it), with env
// (KEY=VALUE) set for the command; the window closes when it exits.
func (c Client) OpenWindow(ctx context.Context, sessionID, name, dir string, env, argv []string) error {
	if !strings.HasPrefix(sessionID, "$") || len(argv) == 0 {
		return fmt.Errorf("tmux new-window: bad target %q or no command", sessionID)
	}
	args := []string{"new-window", "-t", sessionID + ":", "-n", escFormat(name)}
	if dir != "" {
		args = append(args, "-c", dir)
	}
	for _, kv := range env {
		args = append(args, "-e", kv)
	}
	_, err := c.output(ctx, append(append(args, "--"), argv...)...)
	return err
}
