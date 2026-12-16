package usage

import "time"

// RouteMaxAge is how old the cache may be for --account auto to pick from
// it (spec v3 §8.6); an older one needs --refresh.
const RouteMaxAge = 10 * time.Minute

// Load is what routing compares: the higher of the 5-hour and weekly
// windows (-1 when the account has neither).
func (a Account) Load() float64 {
	l := -1.0
	for _, w := range a.Windows {
		if w.Label == "5h" || w.Label == "7d" {
			l = max(l, w.Percent)
		}
	}
	return l
}

// usable: the account is logged in and has figures to compare (fresh, or
// kept from an earlier fetch while its token idles or a fetch failed).
func (a Account) usable() bool {
	switch a.State {
	case StateOK, StateIdle:
	case StateError:
		if !a.Stale {
			return false
		}
	default:
		return false
	}
	return a.Load() >= 0
}

// Pick is the account of tool, among names (in order: the first wins a
// tie), with the lowest Load in r; false when none of them is usable.
func Pick(r Report, tool string, names []string) (Account, bool) {
	var best Account
	found := false
	for _, n := range names {
		for _, a := range r.Accounts {
			if a.Tool != tool || a.Name != n || !a.usable() {
				continue
			}
			if !found || a.Load() < best.Load() {
				best, found = a, true
			}
		}
	}
	return best, found
}

// Suggest is the account a conversation of tool on account cur should move
// to (spec v3 §8.6 "suggest"): only when cur is at Crit or more, the
// account among names with the lowest Load, itself below Crit.
func Suggest(r Report, tool, cur string, names []string) (Account, bool) {
	hot := false
	for _, a := range r.Accounts {
		if a.Tool == tool && a.Name == cur && a.Load() >= Crit {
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
	best, ok := Pick(r, tool, others)
	if !ok || best.Load() >= Crit {
		return Account{}, false
	}
	return best, true
}
