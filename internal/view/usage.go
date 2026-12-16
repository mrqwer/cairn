package view

import (
	"context"
	"fmt"
	"sort"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/profile"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// UsageGroup is one row of agents usage.
type UsageGroup struct {
	Key           string  `json:"key"`
	Conversations int     `json:"conversations"`
	WithData      int     `json:"with_data"`
	Tokens        int64   `json:"tokens"`
	CostUSD       float64 `json:"cost_usd"`
}

// UsageJSON is the output of agents usage --json.
type UsageJSON struct {
	By       string       `json:"by"`
	Sources  []string     `json:"sources"`
	Estimate bool         `json:"estimate"`
	Groups   []UsageGroup `json:"groups"`
	Warnings []string     `json:"warnings"`
	// Why lists, sorted, the reasons conversations have no data (not in
	// the JSON; the text output prints them).
	Why []string `json:"-"`
}

// Usage sums usage over all conversations, archived ones included, grouped
// by tool, project or task. ccusage is asked once per conversation of a
// tool whose adapter sets usage = "ccusage"; without it the usage is
// unavailable with the reason, which is not an error.
func Usage(ctx context.Context, e Env, by string) (UsageJSON, error) {
	key := map[string]func(conv.Conversation) string{
		"tool":    func(c conv.Conversation) string { return c.Tool },
		"project": func(c conv.Conversation) string { return c.Project },
		"task":    func(c conv.Conversation) string { return c.Task },
	}[by]
	if key == nil {
		return UsageJSON{}, fmt.Errorf("--by must be tool, project or task, not %q", ui.SafeLine(by))
	}
	as, _, err := adapter.Load(e.Root, e.Dirs)
	if err != nil {
		return UsageJSON{}, err
	}
	adapters := map[string]adapter.Adapter{}
	for _, a := range as {
		adapters[a.Name] = a
	}
	cs, err := AgentStore(e.Dirs, e.Root).List(conv.Filter{Archived: true})
	if err != nil {
		return UsageJSON{}, err
	}
	var ask []conv.Conversation
	us := map[string]profile.Usage{}
	for _, c := range cs {
		if a, ok := adapters[c.Tool]; ok && a.Usage == "ccusage" {
			ask = append(ask, c)
			continue
		}
		us[c.ID] = profile.Usage{Estimate: true, Source: profile.SourceUnavailable, Reason: "no usage source for " + c.Tool}
	}
	got, werr := profile.CollectUsage(ctx, e.UsageRunner, e.UsageLookPath, ask)
	for id, u := range got {
		us[id] = u
	}
	reasons := map[string]bool{}
	res := UsageJSON{By: by, Estimate: true, Groups: []UsageGroup{}, Sources: []string{}, Warnings: []string{}}
	if werr != nil {
		res.Warnings = append(res.Warnings, werr.Error())
	}
	groups := map[string]*UsageGroup{}
	sources := map[string]bool{}
	for _, c := range cs {
		k := key(c)
		if k == "" {
			k = "(no " + by + ")"
		}
		g := groups[k]
		if g == nil {
			g = &UsageGroup{Key: k}
			groups[k] = g
		}
		g.Conversations++
		u := us[c.ID]
		if u.Source != profile.SourceCcusage {
			reasons[u.Reason] = true
		}
		if u.Source == profile.SourceCcusage {
			g.WithData++
			g.Tokens += u.Tokens
			g.CostUSD += u.CostUSD
			sources[u.Source] = true
		}
	}
	for _, g := range groups {
		res.Groups = append(res.Groups, *g)
	}
	sort.Slice(res.Groups, func(i, j int) bool { return res.Groups[i].Key < res.Groups[j].Key })
	for s := range sources {
		res.Sources = append(res.Sources, s)
	}
	sort.Strings(res.Sources)
	for r := range reasons {
		if r != "" {
			res.Why = append(res.Why, r)
		}
	}
	sort.Strings(res.Why)
	return res, nil
}
