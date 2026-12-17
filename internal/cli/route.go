package cli

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/usage"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// routeNow is the clock --account auto judges the cache's age by (a seam
// for tests).
var routeNow = time.Now

// accountNames are the accounts of a: main, then the registered ones.
func (e *agentsEnv) accountNames(a adapter.Adapter) ([]string, error) {
	names := []string{account.Main}
	if !a.HasAccounts() {
		return names, nil
	}
	r, _, _, err := e.registry()
	if err != nil {
		return nil, err
	}
	return append(names, r[a.Name]...), nil
}

// autoAccount resolves --account auto for a (spec v3 §8.6): the
// logged-in account with the lowest max(5h %, week %) in the usage cache.
// A cache older than usage.RouteMaxAge is refused unless refresh, which
// asks every tool first (waiting for a refresh another process runs).
// Each account is judged by its own figures' age too: figures kept from a
// fetch older than usage.RouteMaxAge (later fetches failed) do not count,
// and an account whose login file is gone is skipped (a stat, never a
// read).
func (e *agentsEnv) autoAccount(cmd *cobra.Command, a adapter.Adapter, refresh bool) (usage.Account, error) {
	if a.Limits == "" {
		return usage.Account{}, fmt.Errorf("cairn cannot read the plan limits of %s, so --account auto cannot choose; name the account (see: cairn account ls)", a.Name)
	}
	if refresh {
		if _, err := refreshUsage(ctxOf(cmd), usageRefreshWait, false); err != nil {
			return usage.Account{}, fmt.Errorf("refreshing the usage figures: %w", err)
		}
	}
	r, ok := usage.Load(e.dirs)
	if !ok {
		return usage.Account{}, errors.New("no usage figures yet for --account auto; add --refresh (or run: cairn account usage --refresh)")
	}
	if age := routeNow().Sub(r.UpdatedAt); age > usage.RouteMaxAge {
		return usage.Account{}, fmt.Errorf("the usage figures are %s old and --account auto needs ones from the last %d min; add --refresh (or run: cairn account usage --refresh)",
			ago(age), int(usage.RouteMaxAge.Minutes()))
	}
	names, err := e.accountNames(a)
	if err != nil {
		return usage.Account{}, err
	}
	names = slices.DeleteFunc(names, func(n string) bool {
		return a.Account.LoggedIn != "" && !account.LoggedIn(a, account.Path(a, e.dirs, n))
	})
	now := routeNow()
	best, ok := usage.Pick(r, a.Name, names, now)
	switch {
	case !ok && hasStale(r, a.Name, names, now):
		return usage.Account{}, fmt.Errorf("the usage figures of every logged-in %s account are older than %d min (their last fetches failed); add --refresh, or name the account (see: cairn account usage)",
			a.Name, int(usage.RouteMaxAge.Minutes()))
	case !ok:
		return usage.Account{}, fmt.Errorf("no logged-in %s account has usage figures for --account auto (see: cairn account usage)", a.Name)
	case best.LoadAt(now) >= 100:
		return usage.Account{}, fmt.Errorf("every %s account is at its limit (the lowest, %s, at %.0f%%); see: cairn account usage", a.Name, ui.SafeLine(best.Name), best.LoadAt(now))
	}
	return best, nil
}

// hasStale reports whether an account of tool among names has figures,
// only too old to route on.
func hasStale(r usage.Report, tool string, names []string, now time.Time) bool {
	for _, a := range r.Accounts {
		if a.Tool == tool && slices.Contains(names, a.Name) && len(a.Windows) > 0 && a.Age(now) > usage.RouteMaxAge {
			return true
		}
	}
	return false
}

// autoNote is the line saying which account auto chose, with how old its
// figures are.
func autoNote(best usage.Account) string {
	now := routeNow()
	return fmt.Sprintf("account auto: %s (%.0f%% of its limits used; figures from %s)", ui.SafeLine(best.Name), best.LoadAt(now), ago(best.Age(now)))
}

// checkRefreshFlag: --refresh only goes with --account auto.
func checkRefreshFlag(acct string, refresh bool) error {
	if refresh && acct != account.Auto {
		return errors.New("--refresh goes with --account auto")
	}
	return nil
}
