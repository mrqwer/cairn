package wip

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/events"
)

func rows(t *testing.T, cs []doctor.Check) map[string]doctor.Result {
	t.Helper()
	out := map[string]doctor.Result{}
	for _, r := range doctor.Run(context.Background(), cs) {
		out[r.ID] = r
	}
	return out
}

func TestWipDoctorRows(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	repos := []Repo{{WorkTree: "/home/u/a"}, {WorkTree: "/home/u/b"}}
	summary := func(at time.Time) events.Event {
		return events.Event{TS: at, Kind: events.KindWIPSnapshot, Data: map[string]any{"repos": 2.0, "snapshots": 1.0}}
	}
	base := func() CheckEnv {
		return CheckEnv{
			State: State{Repos: map[string]RepoState{
				"/home/u/a": {LastSnap: now.Add(-3 * time.Minute)},
				"/home/u/b": {LastSnap: now.Add(-time.Hour)},
			}},
			Roots: []string{"/home/u"}, Repos: repos, Events: []events.Event{summary(now.Add(-2 * time.Minute))},
			TimerEnabled: true, Now: func() time.Time { return now },
		}
	}
	t.Run("ok", func(t *testing.T) {
		r := rows(t, Checks(wipCfg(), base()))
		c := r[IDCoverage]
		if c.Status != doctor.OK || c.Evidence != "2 repos, newest snapshot 3 min ago, 0 failing" {
			t.Fatalf("%+v", c)
		}
		if r[IDCap].Status != doctor.OK || r[IDRefspec].Status != doctor.OK {
			t.Fatalf("%+v %+v", r[IDCap], r[IDRefspec])
		}
	})
	t.Run("timer off", func(t *testing.T) {
		e := base()
		e.TimerEnabled = false
		c := rows(t, Checks(wipCfg(), e))[IDCoverage]
		if c.Status != doctor.Warn || c.Fix != "cairn host apply" || !strings.Contains(c.Evidence, "timer") {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("three failures", func(t *testing.T) {
		e := base()
		e.State.Repos["/home/u/b"] = RepoState{Failures: 3, LastError: "git status: exit status 128"}
		c := rows(t, Checks(wipCfg(), e))[IDCoverage]
		if c.Status != doctor.Warn || !strings.Contains(c.Evidence, "1 failing") ||
			!strings.Contains(c.Evidence, "/home/u/b") || !strings.Contains(c.Evidence, "exit status 128") {
			t.Fatalf("%+v", c)
		}
		e.State.Repos["/home/u/b"] = RepoState{Failures: 2, LastError: "x"}
		if c := rows(t, Checks(wipCfg(), e))[IDCoverage]; c.Status != doctor.OK {
			t.Fatalf("two failures warned: %+v", c)
		}
	})
	t.Run("stale run", func(t *testing.T) {
		e := base()
		e.Events = []events.Event{summary(now.Add(-16 * time.Minute))}
		c := rows(t, Checks(wipCfg(), e))[IDCoverage]
		if c.Status != doctor.Warn || !strings.Contains(c.Evidence, "last run 16 min ago") {
			t.Fatalf("%+v", c)
		}
		e.Events = nil
		if c := rows(t, Checks(wipCfg(), e))[IDCoverage]; c.Status != doctor.Warn || !strings.Contains(c.Evidence, "never run") {
			t.Fatalf("no run: %+v", c)
		}
	})
	t.Run("no roots", func(t *testing.T) {
		e := base()
		e.Repos, e.Roots = nil, nil
		for id, row := range rows(t, Checks(wipCfg(), e)) {
			if row.Status != doctor.Skip {
				t.Fatalf("%s %+v", id, row)
			}
		}
	})
	t.Run("cap", func(t *testing.T) {
		e := base()
		e.State.Repos["/home/u/a"] = RepoState{Capped: true}
		c := rows(t, Checks(wipCfg(), e))[IDCap]
		want := "git -C /home/u/a gc --prune=now after reviewing cairn wip ls, or raise host.wip.size_cap"
		if c.Status != doctor.Warn || c.Fix != want || !strings.Contains(c.Evidence, "/home/u/a") {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("refspec", func(t *testing.T) {
		e := base()
		e.Refspecs = map[string][]string{"/home/u/b": {"remote.origin.mirror true"}}
		c := rows(t, Checks(wipCfg(), e))[IDRefspec]
		if c.Status != doctor.Warn || !strings.Contains(c.Evidence, "/home/u/b: remote.origin.mirror true") ||
			c.Fix != "git -C /home/u/b config --unset remote.origin.mirror, or narrow the refspec" {
			t.Fatalf("%+v", c)
		}
		e.Refspecs = map[string][]string{"/home/u/b": {"remote.o.fetch +refs/*:refs/remotes/o/*"}}
		c = rows(t, Checks(wipCfg(), e))[IDRefspec]
		if c.Status != doctor.Warn || !strings.Contains(c.Evidence, "+refs/*:refs/remotes/o/*") || !strings.Contains(c.Fix, "narrow the fetch refspec of remote o") {
			t.Fatalf("%+v", c)
		}
	})
}
