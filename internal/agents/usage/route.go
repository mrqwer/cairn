package usage

import (
	"strings"
	"time"
)

// RouteMaxAge is how old usage figures may be for routing to act on them
// (spec v3 §8.6): the cache as a whole for --account auto (an older one
// needs --refresh), and each account's own figures (FetchedAt): figures
// kept from an earlier fetch after later ones failed are not routable
// once older than this, however recently the cache was refreshed.
const RouteMaxAge = 10 * time.Minute

// LoadAt is what routing compares at now: the highest of the account's
// plan windows (5h, 7d, codex's 1d; not the per-model ones such as
// "7d opus"), a window whose reset time has passed counting 0; -1 when
// the account has none.
func (a Account) LoadAt(now time.Time) float64 {
	l := -1.0
	for _, w := range a.Windows {
		if strings.Contains(w.Label, " ") {
			continue
		}
		p := w.Percent
		if !w.ResetsAt.IsZero() && !w.ResetsAt.After(now) {
			p = 0
		}
		l = max(l, p)
	}
	return l
}

// Age is how old a's figures are at now (FetchedAt; unknown: a very long
// time).
func (a Account) Age(now time.Time) time.Duration {
	if a.FetchedAt.IsZero() {
		return 1<<63 - 1
	}
	return now.Sub(a.FetchedAt)
}

// routable: the account is logged in and has figures to compare from the
// last RouteMaxAge (fresh, or kept from an earlier fetch while its token
// idles or a fetch failed).
func (a Account) routable(now time.Time) bool {
	switch a.State {
	case StateOK, StateIdle:
	case StateError:
		if !a.Stale {
			return false
		}
	default:
		return false
	}
	return a.Age(now) <= RouteMaxAge && a.LoadAt(now) >= 0
}

// Pick is the account of tool, among names (in order: the first wins a
// tie), with the lowest LoadAt(now) in r; false when none of them is
// routable at now.
func Pick(r Report, tool string, names []string, now time.Time) (Account, bool) {
	var best Account
	found := false
	for _, n := range names {
		for _, a := range r.Accounts {
			if a.Tool != tool || a.Name != n || !a.routable(now) {
				continue
			}
			if !found || a.LoadAt(now) < best.LoadAt(now) {
				best, found = a, true
			}
		}
	}
	return best, found
}

// Suggest is the account a conversation of tool on account cur should move
// to (spec v3 §8.6 "suggest"): only when cur's figures are routable and
// at Crit or more, the account among names with the lowest load, itself
// below Crit.
func Suggest(r Report, tool, cur string, names []string, now time.Time) (Account, bool) {
	hot := false
	for _, a := range r.Accounts {
		if a.Tool == tool && a.Name == cur && a.routable(now) && a.LoadAt(now) >= Crit {
			hot = true
		}
	}
	if !hot {
		return Account{}, false
	}
	var others []string
	for _, n := range names {
		if n != cur {
			others = append(others, n)
		}
	}
	best, ok := Pick(r, tool, others, now)
	if !ok || best.LoadAt(now) >= Crit {
		return Account{}, false
	}
	return best, true
}
