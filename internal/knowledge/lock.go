package knowledge

import (
	"context"
	"errors"
	"time"
)

// lockPoll is how often a waiting writer retries the flock.
const lockPoll = 25 * time.Millisecond

// lock takes the write lock, retrying for at most LockWait (one attempt when
// it is zero); after that it returns ErrBusy, and ctx's error when ctx ends first.
func (s Store) lock(ctx context.Context) (release func(), err error) {
	deadline := time.Now().Add(s.LockWait)
	for {
		release, err := s.tryLock()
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
