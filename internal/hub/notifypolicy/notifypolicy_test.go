package notifypolicy

import (
	"testing"
	"time"
	_ "time/tzdata" // DST tests do not depend on the system zone database

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

func loc(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestParse(t *testing.T) {
	c, err := Parse(" 09:00, 14:30 ,", "19:00-09:00")
	if err != nil || len(c.Digest) != 2 || c.Digest[1] != "14:30" || c.Quiet != "19:00-09:00" {
		t.Fatalf("%+v %v", c, err)
	}
	if c, err := Parse("", ""); err != nil || len(c.Digest) != 0 || c.Quiet != "" {
		t.Fatalf("empty: %+v %v", c, err)
	}
	for _, bad := range [][2]string{{"9", ""}, {"24:00", ""}, {"09:60", ""}, {"09:0", ""}, {"", "19:00"}, {"", "19:00-19:00"}, {"", "7pm-9am"}} {
		if _, err := Parse(bad[0], bad[1]); err == nil {
			t.Errorf("Parse(%q,%q) accepted", bad[0], bad[1])
		}
	}
}

func TestInQuietAndEnd(t *testing.T) {
	utc := time.UTC
	d := func(h, m int) time.Time { return time.Date(2026, 12, 24, h, m, 0, 0, utc) }
	wrap := Config{Quiet: "19:00-09:00"}
	day := Config{Quiet: "12:00-13:00"}
	for _, c := range []struct {
		cfg  Config
		now  time.Time
		in   bool
		ends time.Time
	}{
		{wrap, d(18, 59), false, d(18, 59)},
		{wrap, d(19, 0), true, d(0, 0).AddDate(0, 0, 1).Add(9 * time.Hour)},
		{wrap, d(23, 59), true, time.Date(2026, 12, 25, 9, 0, 0, 0, utc)},
		{wrap, d(0, 0), true, d(9, 0)},
		{wrap, d(8, 59), true, d(9, 0)},
		{wrap, d(9, 0), false, d(9, 0)},
		{day, d(12, 30), true, d(13, 0)},
		{day, d(13, 0), false, d(13, 0)},
		{day, d(11, 0), false, d(11, 0)},
		{Config{}, d(3, 0), false, d(3, 0)},
		{Config{Quiet: "junk"}, d(3, 0), false, d(3, 0)},
	} {
		if got := InQuiet(c.now, c.cfg); got != c.in {
			t.Errorf("InQuiet(%v, %q) = %v", c.now, c.cfg.Quiet, got)
		}
		if got := QuietEnd(c.now, c.cfg); !got.Equal(c.ends) {
			t.Errorf("QuietEnd(%v, %q) = %v, want %v", c.now, c.cfg.Quiet, got, c.ends)
		}
	}
}

func TestNextDigest(t *testing.T) {
	utc := time.UTC
	d := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, utc) }
	def := Default()
	for _, c := range []struct {
		cfg  Config
		now  time.Time
		want time.Time
	}{
		{def, d(24, 8, 0), d(24, 9, 0)},
		{def, d(24, 9, 0), d(24, 14, 0)}, // strictly after
		{def, d(24, 13, 59), d(24, 14, 0)},
		{def, d(24, 14, 0), d(25, 9, 0)},
		{def, d(31, 23, 0), time.Date(2027, 1, 1, 9, 0, 0, 0, utc)},
		{Config{Digest: []string{"14:00", "bad", "09:00"}}, d(24, 10, 0), d(24, 14, 0)},
		{Config{}, d(24, 10, 0), time.Time{}},
	} {
		if got := NextDigest(c.now, c.cfg); !got.Equal(c.want) {
			t.Errorf("NextDigest(%v, %v) = %v, want %v", c.now, c.cfg.Digest, got, c.want)
		}
	}
}

// Local wall times across DST: digests stay at their wall-clock time; a time a spring jump
// skips is normalised forward instead of being lost.
func TestDSTSafe(t *testing.T) {
	ny := loc(t, "America/New_York")
	// 2026-03-08 02:00 EST → 03:00 EDT.
	before := time.Date(2026, 3, 7, 23, 0, 0, 0, ny)
	got := NextDigest(before, Config{Digest: []string{"09:00"}})
	if got.Day() != 8 || got.Hour() != 9 || got.Minute() != 0 || got.Sub(before) != 9*time.Hour {
		t.Errorf("spring: %v (after %v)", got, got.Sub(before))
	}
	skipped := NextDigest(time.Date(2026, 3, 8, 1, 0, 0, 0, ny), Config{Digest: []string{"02:30"}})
	if !skipped.After(time.Date(2026, 3, 8, 1, 0, 0, 0, ny)) || skipped.Day() != 8 || skipped.Hour() != 3 {
		t.Errorf("skipped wall time: %v", skipped)
	}
	// 2026-11-01 02:00 EDT → 01:00 EST: 09:00 is still 09:00 on the wall.
	fall := time.Date(2026, 10, 31, 22, 0, 0, 0, ny)
	got = NextDigest(fall, Config{Digest: []string{"09:00"}})
	if got.Day() != 1 || got.Hour() != 9 || got.Sub(fall) != 12*time.Hour {
		t.Errorf("fall: %v (after %v)", got, got.Sub(fall))
	}
	// Quiet hours across the fall-back night end at 09:00 wall time.
	q := Config{Quiet: "19:00-09:00"}
	if !InQuiet(time.Date(2026, 11, 1, 1, 30, 0, 0, ny), q) {
		t.Error("01:30 on the fall-back night not quiet")
	}
	if e := QuietEnd(time.Date(2026, 10, 31, 23, 0, 0, 0, ny), q); e.Hour() != 9 || e.Day() != 1 {
		t.Errorf("quiet end over DST: %v", e)
	}
	// Same instant, different zones: the person's zone decides.
	inst := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC) // 15:00 in New York
	if InQuiet(inst.In(ny), q) || !InQuiet(inst, q) {
		t.Error("quiet hours not evaluated in the given location")
	}
}

func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	night := time.Date(2026, 12, 24, 22, 0, 0, 0, time.UTC)
	cfg := Default()
	soon := now.Add(20 * time.Hour)
	later := now.Add(3 * 24 * time.Hour)
	past := now.Add(-time.Hour)
	ev := func(k string) client.Event { return client.Event{Event: handoff.Event{Kind: k, Handoff: "1"}} }
	fc := func(from, recv string, acc ...string) client.View {
		v := client.View{Handoff: handoff.Handoff{From: from, Receiver: recv, State: handoff.StateFinalCall, Accepted: map[string]bool{}}}
		for _, a := range acc {
			v.Accepted[a] = true
		}
		return v
	}
	np := func(from, recv string, by handoff.Actor) client.View {
		return client.View{Handoff: handoff.Handoff{From: from, Receiver: recv, State: handoff.StateWorking,
			Points: []handoff.Point{{ID: 1, Status: "open", By: handoff.Actor{Member: recv, Agent: true}}, {ID: 2, Status: "needs-person", By: by}}}}
	}
	for _, c := range []struct {
		name     string
		ev       client.Event
		v        client.View
		now      time.Time
		imm, dig bool
	}{
		{"needs me", ev("needs-person"), client.View{WaitingOn: "me", Handoff: handoff.Handoff{State: handoff.StateInputRequired}}, now, true, false},
		{"needs other", ev("needs-person"), client.View{WaitingOn: "bob"}, now, false, true},
		{"my agent's decision while agents work", ev("needs-person"), np("me", "bob", handoff.Actor{Member: "me", Agent: true}), now, true, false},
		{"other person's decision", ev("needs-person"), np("me", "bob", handoff.Actor{Member: "bob"}), now, true, false},
		{"other agent's decision", ev("needs-person"), np("me", "bob", handoff.Actor{Member: "bob", Agent: true}), now, false, true},
		{"my own person's point", ev("needs-person"), np("me", "bob", handoff.Actor{Member: "me"}), now, false, true},
		{"not my handoff", ev("needs-person"), np("ann", "bob", handoff.Actor{Member: "ann"}), now, false, true},
		{"needs me but closed since", ev("needs-person"), client.View{WaitingOn: "me", Handoff: handoff.Handoff{State: handoff.StateCanceled}}, now, false, true},
		{"needs me at night", ev("needs-person"), client.View{WaitingOn: "me"}, night, false, true},
		{"final call sender", ev("final-call"), fc("me", "bob"), now, true, false},
		{"final call receiver", ev("final-call"), fc("bob", "me", "bob"), now, true, false},
		{"final call already accepted", ev("final-call"), fc("me", "bob", "me"), now, false, true},
		{"final call unclaimed role", ev("final-call"), fc("bob", ""), now, true, false},
		{"final call not my side", ev("final-call"), fc("bob", "carol"), now, false, true},
		{"final call at night", ev("final-call"), fc("me", "bob"), night, false, true},
		{"new due soon", ev("new"), client.View{Handoff: handoff.Handoff{Due: &soon}}, now, true, false},
		{"new overdue", ev("new"), client.View{Handoff: handoff.Handoff{Due: &past}}, now, true, false},
		{"new due later", ev("new"), client.View{Handoff: handoff.Handoff{Due: &later}}, now, false, true},
		{"new no due", ev("new"), client.View{}, now, false, true},
		{"new direct (a final call on me)", ev("new"), client.View{Handoff: handoff.Handoff{Direct: true, State: handoff.StateFinalCall}}, now, true, false},
		{"new marked urgent by the hub", client.Event{Event: handoff.Event{Kind: "new", Handoff: "1", Urgent: true}}, client.View{}, now, true, false},
		{"new direct at night", ev("new"), client.View{Handoff: handoff.Handoff{Direct: true, State: handoff.StateFinalCall}}, night, false, true},
		{"new due soon at night", ev("new"), client.View{Handoff: handoff.Handoff{Due: &soon}}, night, false, true},
		{"closed", ev("closed"), client.View{}, now, false, true},
		{"unknown", ev("verify"), client.View{}, now, false, false},
	} {
		imm, dig := Decide(c.ev, c.v, "me", c.now, cfg)
		if imm != c.imm || dig != c.dig {
			t.Errorf("%s: got (%v,%v) want (%v,%v)", c.name, imm, dig, c.imm, c.dig)
		}
	}
	// Without quiet hours the night one is immediate (how callers flush at quiet end).
	if imm, _ := Decide(ev("needs-person"), client.View{WaitingOn: "me"}, "me", night, Config{Digest: cfg.Digest}); !imm {
		t.Error("no quiet hours: not immediate")
	}
}

func TestWaitsOn(t *testing.T) {
	v := func(state handoff.State, waiting, recv string) client.View {
		return client.View{WaitingOn: waiting, Handoff: handoff.Handoff{From: "ann", To: "backend", Receiver: recv, State: state}}
	}
	for _, c := range []struct {
		name string
		v    client.View
		want bool
	}{
		{"names me", v(handoff.StateFinalCall, "me", "me"), true},
		{"my unclaimed role", v(handoff.StateSubmitted, "backend", ""), true},
		{"my role, taken by another", v(handoff.StateSubmitted, "backend", "bob"), false},
		{"someone else", v(handoff.StateInputRequired, "ann", "me"), false},
		{"closed", v(handoff.StateCompleted, "me", "me"), false},
		{"a decision of mine while agents work", client.View{Handoff: handoff.Handoff{From: "ann", Receiver: "me", State: handoff.StateWorking,
			Points: []handoff.Point{{ID: 1, Status: "needs-person", By: handoff.Actor{Member: "me", Agent: true}}}}}, true},
	} {
		if got := WaitsOn(c.v, "me", "backend"); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
