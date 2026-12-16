package wip

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/events"
)

// Doctor row ids.
const (
	IDCoverage = "host.wip.coverage"
	IDCap      = "host.wip.cap"
	IDRefspec  = "host.wip.refspec"
)

// failingAfter is how many failures in a row make a repo "failing".
const failingAfter = 3

// CheckEnv is everything the WIP rows read: the job's state and event log,
// the discovered repos, the refspec findings and the timer's enable state.
type CheckEnv struct {
	State        State
	Roots        []string
	Repos        []Repo
	Refspecs     map[string][]string
	Events       []events.Event
	TimerEnabled bool
	Now          func() time.Time
}

func (e CheckEnv) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

type rowCheck struct {
	id, title string
	run       func() doctor.Result
}

func (c rowCheck) ID() string    { return c.id }
func (c rowCheck) Title() string { return c.title }
func (c rowCheck) Run(context.Context) doctor.Result {
	r := c.run()
	r.ID, r.Title = c.id, c.title
	return r
}

// Checks returns the WIP doctor rows. They only read the state and events
// given in env. Every row is Skip when WIP is off or has no roots.
func Checks(c config.WIP, env CheckEnv) []doctor.Check {
	skip := func() (doctor.Result, bool) {
		switch {
		case !c.Enable:
			return doctor.Result{Status: doctor.Skip, Evidence: "host.wip.enable = false"}, true
		case len(env.Roots) == 0:
			return doctor.Result{Status: doctor.Skip, Evidence: "no roots: set host.wip.roots or add workspace projects"}, true
		}
		return doctor.Result{}, false
	}
	row := func(id, title string, f func() doctor.Result) doctor.Check {
		return rowCheck{id, title, func() doctor.Result {
			if r, ok := skip(); ok {
				return r
			}
			return f()
		}}
	}
	return []doctor.Check{
		row(IDCoverage, "WIP snapshots", func() doctor.Result { return coverageRow(c, env) }),
		row(IDCap, "WIP size cap", func() doctor.Result { return capRow(env) }),
		row(IDRefspec, "WIP refs stay local", func() doctor.Result { return refspecRow(env) }),
	}
}

func coverageRow(c config.WIP, env CheckEnv) doctor.Result {
	now := env.now()
	var newest time.Time
	var failing []string
	for _, r := range env.Repos {
		rs := env.State.Repos[r.WorkTree]
		if rs.LastSnap.After(newest) {
			newest = rs.LastSnap
		}
		if rs.Failures >= failingAfter {
			failing = append(failing, r.WorkTree+": "+rs.LastError)
		}
	}
	snapText := "no snapshot yet"
	if !newest.IsZero() {
		snapText = "newest snapshot " + ago(now.Sub(newest))
	}
	ev := fmt.Sprintf("%d repos, %s, %d failing", len(env.Repos), snapText, len(failing))
	var lastRun time.Time
	for _, e := range env.Events {
		if e.Kind == events.KindWIPSnapshot && e.Data["repos"] != nil && e.TS.After(lastRun) {
			lastRun = e.TS
		}
	}
	iv := c.Interval.Duration
	if iv <= 0 {
		iv = 5 * time.Minute
	}
	switch {
	case !env.TimerEnabled:
		return doctor.Result{Status: doctor.Warn, Evidence: ev + "; cairn-wip.timer is not enabled", Fix: "cairn host apply"}
	case len(failing) > 0:
		return doctor.Result{Status: doctor.Warn, Evidence: ev + "; " + strings.Join(failing, "; "),
			Fix: "cairn host wip-snapshot --run, then fix the repository named"}
	case lastRun.IsZero():
		return doctor.Result{Status: doctor.Warn, Evidence: ev + "; the job has never run",
			Fix: "systemctl --user start cairn-wip.service"}
	case now.Sub(lastRun) > 3*iv:
		return doctor.Result{Status: doctor.Warn, Evidence: ev + "; last run " + ago(now.Sub(lastRun)),
			Fix: "systemctl --user status cairn-wip.timer"}
	}
	return doctor.Result{Status: doctor.OK, Evidence: ev}
}

func capRow(env CheckEnv) doctor.Result {
	var capped []string
	for _, r := range env.Repos {
		if env.State.Repos[r.WorkTree].Capped {
			capped = append(capped, r.WorkTree)
		}
	}
	if len(capped) == 0 {
		return doctor.Result{Status: doctor.OK, Evidence: "no repository over host.wip.size_cap"}
	}
	return doctor.Result{Status: doctor.Warn,
		Evidence: "snapshots stopped (size cap reached): " + strings.Join(capped, ", "),
		Fix:      "git -C " + capped[0] + " gc --prune=now after reviewing cairn wip ls, or raise host.wip.size_cap"}
}

func refspecRow(env CheckEnv) doctor.Result {
	repos := make([]string, 0, len(env.Refspecs))
	for r, l := range env.Refspecs {
		if len(l) > 0 {
			repos = append(repos, r)
		}
	}
	if len(repos) == 0 {
		return doctor.Result{Status: doctor.OK, Evidence: "no remote fetches or pushes refs/wip"}
	}
	sort.Strings(repos)
	var ev []string
	for _, r := range repos {
		for _, e := range env.Refspecs[r] {
			ev = append(ev, r+": "+e)
		}
	}
	first := env.Refspecs[repos[0]][0]
	remote := RemoteOf(first)
	fix := "git -C " + repos[0] + " config --unset remote." + remote + ".mirror, or narrow the refspec"
	if key, _, _ := strings.Cut(first, " "); !strings.HasSuffix(key, ".mirror") {
		kind := key[strings.LastIndexByte(key, '.')+1:]
		fix = "narrow the " + kind + " refspec of remote " + remote + " in " + repos[0] + " (e.g. +refs/heads/*:refs/remotes/" + remote + "/*)"
	}
	return doctor.Result{Status: doctor.Warn, Evidence: strings.Join(ev, "; "), Fix: fix}
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%d days ago", int(d/(24*time.Hour)))
}
