package usage

import (
	"context"
	"time"

	"github.com/mrqwer/cairn/internal/xdg"
)

// Local is the activity on one account (key tool/account).
type Local struct {
	Running, Waiting int
	Tokens           Tokens
}

// Refresh asks every target (in parallel, each bounded by its source's
// timeout), adds the local activity and writes the cache, holding the
// refresh lock (taken within wait, else ErrBusy).
func Refresh(ctx context.Context, dirs xdg.Dirs, f Fetcher, targets []Target, local map[string]Local, wait time.Duration) (Report, error) {
	unlock, err := Lock(dirs, wait)
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	prev, _ := Load(dirs)
	r := Report{UpdatedAt: f.now().UTC(), Accounts: f.FetchAll(ctx, targets, prev)}
	SetLocal(&r, local)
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
