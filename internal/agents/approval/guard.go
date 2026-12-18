package approval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
)

// Guard binds every answer to one conversation's pane to exactly one
// prompt: answers are serialised by a per-conversation lock, the check is
// loaded under it, and every token answered is kept in a persistent set,
// so a double click, a stale page or a retry can never answer a later
// prompt, even one with identical text. Tokens of a tool with a pending
// call identity (claude) are bound to that call; a tool without one gets a
// one-time nonce from Issue, consumed by the answer.
//
// What it cannot close: the milliseconds between the last capture and the
// keys (two tmux invocations), and keys typed into the pane directly,
// which take no lock.
type Guard struct {
	// Dir holds the lock, answered and nonce files ("" turns the guard
	// off: screen-check tests only).
	Dir string
	// ID is the conversation id (a valid file name).
	ID string
	// Settle and Poll (default 2 s, 50 ms) bound the wait for the prompt
	// to leave after the keys; NonceTTL (2 min) a nonce's life; Wait (3 s)
	// how long a busy lock is waited for.
	Settle, Poll, NonceTTL, Wait time.Duration
	// Now is the clock of nonce ages (default time.Now).
	Now func() time.Time
}

// ErrNotConfirmed: the keys were sent, but the prompt is still on screen
// after Settle; the tool may not have taken them.
var ErrNotConfirmed = errors.New("the keys were sent, but the prompt is still showing — open it")

// maxAnswered bounds the answered set (the newest are kept).
const maxAnswered = 200

func (g Guard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// lock takes the conversation's answer lock, waiting at most Wait.
func (g Guard) lock(ctx context.Context) (func(), error) {
	if g.Dir == "" {
		return func() {}, nil
	}
	if err := os.MkdirAll(g.Dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(g.Dir, g.ID+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(orDefault(g.Wait, 3*time.Second))
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(deadline) || ctx.Err() != nil {
			_ = f.Close()
			if errors.Is(err, unix.EWOULDBLOCK) {
				return nil, fmt.Errorf("%w (another answer to this conversation is being sent)", ErrChanged)
			}
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Locked runs fn holding the conversation's answer lock, so that keys
// sent from different callers to one pane do not interleave.
func (g Guard) Locked(ctx context.Context, fn func() error) error {
	release, err := g.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

// state is the guard's file: tokens answered (oldest first) and nonces
// issued (nonce → screen token and time).
type state struct {
	Answered []string         `json:"answered"`
	Nonces   map[string]nonce `json:"nonces,omitempty"`
}

type nonce struct {
	FP string    `json:"fp"`
	At time.Time `json:"at"`
}

func (g Guard) path() string { return filepath.Join(g.Dir, g.ID+".answers.json") }

func (g Guard) read() state {
	var s state
	if b, err := os.ReadFile(g.path()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Nonces == nil {
		s.Nonces = map[string]nonce{}
	}
	return s
}

// write replaces the file (the caller holds the lock).
func (g Guard) write(s state) error {
	if len(s.Answered) > maxAnswered {
		s.Answered = s.Answered[len(s.Answered)-maxAnswered:]
	}
	for k, n := range s.Nonces {
		if g.now().Sub(n.At) >= orDefault(g.NonceTTL, 2*time.Minute) {
			delete(s.Nonces, k)
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := g.path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, g.path())
}

func (s state) answered(token string) bool {
	for _, a := range s.Answered {
		if a == token {
			return true
		}
	}
	return false
}

// Issue makes a one-time nonce for the screen token fp (a tool without a
// pending call identity): the --prompt the user passes back. It lives
// NonceTTL and answers once.
func (g Guard) Issue(ctx context.Context, fp string) (string, error) {
	if g.Dir == "" {
		return fp, nil
	}
	release, err := g.lock(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	n := hex.EncodeToString(b)
	s := g.read()
	s.Nonces[n] = nonce{FP: fp, At: g.now()}
	return n, g.write(s)
}

// gone waits until the prompt fp has left the screen; false after Settle.
// A record that shows the call answered (Check.Moved) counts as gone: the
// tool may already show an identical prompt for its next call.
func (g Guard) gone(ctx context.Context, ap adapter.Approval, pane Pane, c Check, fp string) bool {
	deadline := time.Now().Add(orDefault(g.Settle, 2*time.Second))
	for {
		if c.Moved != nil && c.Moved() {
			return true
		}
		if s, err := pane.Capture(ctx); err == nil {
			if p, ok := Find(ap, s, c.Call); !ok || p.FP != fp {
				return true
			}
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(orDefault(g.Poll, 50*time.Millisecond))
	}
}

// answer is Approve and Deny: lock, load the check, refuse a token already
// answered (or a nonce unknown, expired or used), record the token as
// answered, verify one capture, send the keys, and wait for the prompt to
// leave (ErrNotConfirmed when it does not).
func (g Guard) answer(ctx context.Context, ap adapter.Approval, pane Pane, load func() (Check, error), keys []string) (Prompt, error) {
	release, err := g.lock(ctx)
	if err != nil {
		return Prompt{}, err
	}
	defer release()
	c, err := load()
	if err != nil {
		return Prompt{}, err
	}
	token := c.FP
	s := g.Dir != ""
	st := state{}
	if s {
		st = g.read()
		if token == "" || st.answered(token) {
			return Prompt{}, fmt.Errorf("%w (this prompt was already answered)", ErrChanged)
		}
		if c.Nonce {
			n, ok := st.Nonces[token]
			delete(st.Nonces, token)
			if !ok || g.now().Sub(n.At) >= orDefault(g.NonceTTL, 2*time.Minute) {
				_ = g.write(st)
				return Prompt{}, fmt.Errorf("%w (unknown or expired --prompt: show the prompt again)", ErrChanged)
			}
			c.FP, c.Screen = n.FP, true
		}
	} else if c.Nonce {
		return Prompt{}, errors.New("approval: a nonce needs the guard's directory")
	}
	screen, err := pane.Capture(ctx)
	if err != nil {
		return Prompt{}, err
	}
	p, err := Verify(ap, screen, c)
	if err != nil {
		if s && c.Nonce {
			_ = g.write(st) // the nonce is spent either way
		}
		return p, err
	}
	if s {
		st.Answered = append(st.Answered, token)
		if c.Nonce {
			// Every other nonce issued for this screen was issued for the
			// prompt instance answered now (a second page, a double show):
			// none may answer the identical prompt that comes next.
			for k, n := range st.Nonces {
				if n.FP == c.FP {
					delete(st.Nonces, k)
				}
			}
		}
		if err := g.write(st); err != nil {
			return p, err
		}
	}
	if err := pane.Keys(ctx, keys...); err != nil {
		return p, err
	}
	if !g.gone(ctx, ap, pane, c, p.FP) {
		return p, ErrNotConfirmed
	}
	return p, nil
}
