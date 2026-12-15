package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/agents/adapter"
)

// Guard serialises the answers to one conversation's pane and keeps a
// prompt from being answered twice: after the keys are sent the lock is
// held until the prompt has left the screen (at most Settle); a prompt
// still showing then is remembered as answered for Remember, and approving
// or denying it again is refused. Without that, a second approve racing
// the first could capture the old screen before the tool redraws and press
// its key into whatever comes next.
type Guard struct {
	// Dir holds the lock and answered files ("" turns the guard off:
	// tests of the screen checks only).
	Dir string
	// ID is the conversation id (a valid file name).
	ID string
	// Settle, Poll and Remember default to 2 s, 50 ms and 30 s; Wait,
	// how long a busy lock is waited for, to 3 s.
	Settle, Poll, Remember, Wait time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time
}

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

type answered struct {
	FP string    `json:"fp"`
	At time.Time `json:"at"`
}

func (g Guard) answeredPath() string { return filepath.Join(g.Dir, g.ID+".answered") }

// justAnswered reports whether fp was answered within Remember and did not
// leave the screen.
func (g Guard) justAnswered(fp string) bool {
	if g.Dir == "" {
		return false
	}
	b, err := os.ReadFile(g.answeredPath())
	var a answered
	if err != nil || json.Unmarshal(b, &a) != nil {
		return false
	}
	return a.FP == fp && g.now().Sub(a.At) < orDefault(g.Remember, 30*time.Second)
}

// remember records fp as answered (written while the lock is held).
func (g Guard) remember(fp string) {
	if g.Dir == "" {
		return
	}
	b, _ := json.Marshal(answered{FP: fp, At: g.now()})
	tmp := g.answeredPath() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, g.answeredPath())
	}
}

// gone waits until the prompt fp has left the screen; false after Settle.
func (g Guard) gone(ctx context.Context, ap adapter.Approval, pane Pane, fp string) bool {
	deadline := g.now().Add(orDefault(g.Settle, 2*time.Second))
	for {
		if s, err := pane.Capture(ctx); err == nil {
			if p, ok := Find(ap, s); !ok || p.FP != fp {
				return true
			}
		}
		if !g.now().Before(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(orDefault(g.Poll, 50*time.Millisecond))
	}
}

// answer is Approve and Deny: lock, refuse a prompt just answered, verify
// two captures, send keys, wait for the prompt to leave.
func (g Guard) answer(ctx context.Context, ap adapter.Approval, pane Pane, c Check, keys []string) (Prompt, error) {
	release, err := g.lock(ctx)
	if err != nil {
		return Prompt{}, err
	}
	defer release()
	if g.justAnswered(c.FP) {
		return Prompt{}, fmt.Errorf("%w (this prompt was just answered and is still on screen)", ErrChanged)
	}
	p, err := stable(ctx, pane, func(s string) (Prompt, error) { return Verify(ap, s, c) })
	if err != nil {
		return p, err
	}
	if err := pane.Keys(ctx, keys...); err != nil {
		return p, err
	}
	if !g.gone(ctx, ap, pane, p.FP) {
		g.remember(p.FP)
	}
	return p, nil
}
