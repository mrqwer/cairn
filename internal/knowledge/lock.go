package knowledge

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// lockPoll is how often a waiting writer retries the flock.
const lockPoll = 25 * time.Millisecond

// lock takes the write lock, retrying for at most LockWait (one attempt when
// it is zero); after that it returns ErrBusy, and ctx's error when ctx ends first.
func (s Store) lock(ctx context.Context) (release func(), err error) {
	return lockWait(ctx, s.LockPath, s.LockWait)
}

// LockPath is the knowledge write lock of d.
func LockPath(d xdg.Dirs) string { return filepath.Join(d.State, "knowledge", "lock") }

// WriterLock is the knowledge write lock as history.Store.Lock wants it:
// cairn undo and restore wait at most wait for it, then fail with ErrBusy.
func WriterLock(d xdg.Dirs, wait time.Duration) func() (func(), error) {
	return func() (func(), error) { return lockWait(context.Background(), LockPath(d), wait) }
}

func lockWait(ctx context.Context, lockPath string, wait time.Duration) (release func(), err error) {
	deadline := time.Now().Add(wait)
	for {
		release, err := tryLockPath(lockPath)
		if !errors.Is(err, ErrBusy) {
			return release, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, ErrBusy
		}
		t := time.NewTimer(min(left, lockPoll))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}
