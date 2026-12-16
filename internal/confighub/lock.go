package confighub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// ErrBusy is returned when the confighub write lock stays taken for the
// whole wait.
var ErrBusy = errors.New("busy: another cairn config command is writing; try again")

// lockPoll is how often a waiting writer retries the flock.
const lockPoll = 25 * time.Millisecond

// LockPath is the confighub write lock of d. In the fixed lock order it
// comes first: confighub lock, then the knowledge lock, then the history
// file's flock. managed.json and trust.json are written only under it.
func LockPath(d xdg.Dirs) string { return filepath.Join(d.State, "confighub", "lock") }

// WriterLock returns a func taking the confighub write lock, retrying for at
// most wait (one attempt when it is zero), then failing with ErrBusy. It is
// never held across a prompt; the returned release unlocks it.
func WriterLock(d xdg.Dirs, wait time.Duration) func() (func(), error) {
	return WriterLockCtx(context.Background(), d, wait)
}

// WriterLockCtx is WriterLock whose wait also ends when ctx is done (the
// error then wraps ctx.Err()).
func WriterLockCtx(ctx context.Context, d xdg.Dirs, wait time.Duration) func() (func(), error) {
	return func() (func(), error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := LockPath(d)
		dir := filepath.Dir(p)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, err
		}
		deadline := time.Now().Add(wait)
		for {
			release, err := tryLock(p)
			if !errors.Is(err, ErrBusy) {
				return release, err
			}
			left := time.Until(deadline)
			if left <= 0 {
				return nil, ErrBusy
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(min(left, lockPoll)):
			}
		}
	}
}

// tryLock takes the flock without blocking; the caller made its directory
// (0700, cairn's own state directory, not a tool base).
func tryLock(p string) (func(), error) {
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
}
