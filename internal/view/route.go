package view

import (
	"strconv"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/agents/usage"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// RouteHint is the account routing suggests for a conversation whose own
// is at 90 % of a limit (spec v3 §8.6): the account and how much of its
// limits is used.
type RouteHint struct {
	Account string
	Pct     float64
}

// Text is the hint as rows show it: "↷ work · limits 31%" (the plan
// limits used, told apart from the context use "ctx 31%" beside it).
func (h RouteHint) Text() string {
	return "↷ " + h.Account + " · limits " + strconv.Itoa(int(h.Pct+0.5)) + "%"
}

// Routes is what routing reads: whether it suggests (agents.route =
// "suggest" and a usage cache no older than usage.RouteMaxAge), that
// cache, each tool's accounts (main first) and its [agents.account].
//
// Now is the time accounts' figures are judged at (zero: the clock).
type Routes struct {
	Now      time.Time
	Suggest  bool
	Report   usage.Report
	Names    map[string][]string
	Defaults map[string]string
}

// LoadRoutes reads the routing inputs of the tools with accounts (cfg
// may be nil: no defaults, no suggestions); nil without such tools.
func LoadRoutes(e Env, cfg *config.Config, tools map[string]bool, now time.Time) *Routes {
	r := &Routes{Now: now, Names: map[string][]string{}, Defaults: map[string]string{}}
	var reg account.Registry
	if b, err := e.Root.ReadFile(account.RegistryPath(e.Dirs)); err == nil {
		reg, _ = account.DecodeRegistry(b)
	}
	for t, has := range tools {
		if has {
			r.Names[t] = append([]string{account.Main}, reg[t]...)
		}
	}
	if len(r.Names) == 0 {
		return nil
	}
	if cfg == nil {
		return r
	}
	for t, n := range cfg.Agents.Account {
		r.Defaults[t] = n
	}
	if cfg.Agents.Route != "suggest" {
		return r
	}
	if rep, ok := usage.Load(e.Dirs); ok && now.Sub(rep.UpdatedAt) <= usage.RouteMaxAge {
		r.Suggest, r.Report = true, rep
	}
	return r
}

// Hint is the suggestion for a conversation of tool on acct ("" is main),
// nil when there is none.
func (r *Routes) Hint(tool, acct string) *RouteHint {
	if r == nil || !r.Suggest {
		return nil
	}
	if acct == "" {
		acct = account.Main
	}
	now := r.Now
	if now.IsZero() {
		now = time.Now()
	}
	a, ok := usage.Suggest(r.Report, tool, acct, r.Names[tool], now)
	if !ok {
		return nil
	}
	return &RouteHint{Account: ui.SafeLine(a.Name), Pct: a.LoadAt(now)}
}

// NewAccount is the account the n a form preselects for a new
// conversation of tool in a project whose [agents.account] is project:
// the one agent new would use (the project's, else cairn.toml's, else
// main), or routing's suggestion when that one is at 90 %.
func (r *Routes) NewAccount(tool string, project map[string]string) string {
	if r == nil {
		return account.Main
	}
	n := project[tool]
	if n == "" {
		n = r.Defaults[tool]
	}
	if n == "" {
		n = account.Main
	}
	if h := r.Hint(tool, n); h != nil {
		return h.Account
	}
	return n
}

// Tools are the tools with accounts, sorted as names (nil Routes: none).
func (r *Routes) Tools(order []string) []string {
	if r == nil {
		return nil
	}
	var out []string
	for _, t := range order {
		if _, ok := r.Names[t]; ok {
			out = append(out, t)
		}
	}
	return out
}
