package usage

import (
	"context"
	"time"

	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// Local is the activity on one account (key tool/account).
type Local struct {
	Running, Waiting int
	Tokens           Tokens
}

// MinGap is how new a cache is enough for an unforced refresh: one that
// finds it this new after taking the lock (another refresh just ran)
// returns it as it is.
const MinGap = 10 * time.Second

// Refresh asks every target (in parallel, each bounded by its source's
// timeout), adds the local activity (local is called holding the lock) and
// writes the cache, holding the refresh lock (taken within wait, else
// ErrBusy). Unless force, a cache newer than MinGap is kept.
func Refresh(ctx context.Context, dirs xdg.Dirs, f Fetcher, targets []Target, local func() map[string]Local, wait time.Duration, force bool) (Report, error) {
	unlock, err := Lock(dirs, wait)
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	prev, ok := Load(dirs)
	if ok && !force {
		if age := f.now().Sub(prev.UpdatedAt); age >= 0 && age < MinGap {
			return prev, nil
		}
	}
	r := Report{UpdatedAt: f.now().UTC(), Accounts: f.FetchAll(ctx, targets, prev)}
	if local != nil {
		SetLocal(&r, local())
	}
	return r, Save(dirs, r)
}

// SetLocal sets each account's activity from local.
func SetLocal(r *Report, local map[string]Local) {
	for i := range r.Accounts {
		a := &r.Accounts[i]
		l := local[a.Tool+"/"+a.Name]
		a.Running, a.Waiting, a.TokensToday, a.Tokens7d = l.Running, l.Waiting, l.Tokens.Today, l.Tokens.Week
	}
}
