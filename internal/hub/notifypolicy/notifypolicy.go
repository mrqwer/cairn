// Package notifypolicy decides when a hub event interrupts a person. Pure: no IO, the clock is
// passed in. Immediate only when the person blocks someone (a point needs them, a final call
// waits for their accept, a new handoff due within a day); everything else goes into a digest
// shown at fixed local times. Quiet hours hold even the immediate ones.
package notifypolicy

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

// Config is the person's notification settings.
type Config struct {
	// Digest lists local times "HH:MM" when the digest is shown.
	Digest []string
	// Quiet is a local window "HH:MM-HH:MM" (may wrap midnight); "" = no quiet hours.
	Quiet string
}

// Default is hub.digest = "09:00,14:00", hub.quiet = "19:00-09:00".
func Default() Config { return Config{Digest: []string{"09:00", "14:00"}, Quiet: "19:00-09:00"} }

// Parse reads the settings strings: digest "09:00,14:00" ("" = no digest times), quiet
// "19:00-09:00" ("" = none). Use it to validate settings; Decide ignores malformed entries.
func Parse(digest, quiet string) (Config, error) {
	c := Config{Quiet: strings.TrimSpace(quiet)}
	for _, s := range strings.Split(digest, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		if _, ok := clock(s); !ok {
			return Config{}, fmt.Errorf("digest time %q: want HH:MM", s)
		}
		c.Digest = append(c.Digest, s)
	}
	if c.Quiet != "" {
		if _, _, ok := window(c.Quiet); !ok {
			return Config{}, fmt.Errorf("quiet hours %q: want HH:MM-HH:MM", c.Quiet)
		}
	}
	return c, nil
}

// clock parses "HH:MM" into minutes after midnight.
func clock(s string) (int, bool) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok || len(h) == 0 || len(h) > 2 || len(m) != 2 {
		return 0, false
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, false
	}
	return hh*60 + mm, true
}

func window(s string) (start, end int, ok bool) {
	a, b, cut := strings.Cut(s, "-")
	if !cut {
		return 0, 0, false
	}
	start, ok1 := clock(a)
	end, ok2 := clock(b)
	return start, end, ok1 && ok2 && start != end
}

func minuteOfDay(t time.Time) int { return t.Hour()*60 + t.Minute() }

// at is the local wall time mins minutes after midnight on the day of t (in t's location).
// A wall time that a DST jump skips (02:30 on a spring-forward night) becomes the same
// elapsed time after midnight (03:30), never an earlier one.
func at(t time.Time, day, mins int) time.Time {
	y, m, d := t.Date()
	w := time.Date(y, m, d+day, mins/60, mins%60, 0, 0, t.Location())
	if minuteOfDay(w) != mins {
		w = time.Date(y, m, d+day, 0, 0, 0, 0, t.Location()).Add(time.Duration(mins) * time.Minute)
	}
	return w
}

// InQuiet reports whether now (in its location) is inside the quiet hours.
func InQuiet(now time.Time, cfg Config) bool {
	start, end, ok := window(cfg.Quiet)
	if !ok {
		return false
	}
	m := minuteOfDay(now)
	if start < end {
		return m >= start && m < end
	}
	return m >= start || m < end // wraps midnight
}

// QuietEnd is when the current quiet hours end (now itself when not quiet).
func QuietEnd(now time.Time, cfg Config) time.Time {
	if !InQuiet(now, cfg) {
		return now
	}
	_, end, _ := window(cfg.Quiet)
	for day := 0; day <= 1; day++ {
		if t := at(now, day, end); t.After(now) {
			return t
		}
	}
	return at(now, 2, end)
}

// NextDigest is the first digest time strictly after now, in now's location; the zero time
// when cfg has no valid digest time.
func NextDigest(now time.Time, cfg Config) time.Time {
	var best time.Time
	for _, s := range cfg.Digest {
		mins, ok := clock(s)
		if !ok {
			continue
		}
		for day := 0; day <= 2; day++ {
			if t := at(now, day, mins); t.After(now) {
				if best.IsZero() || t.Before(best) {
					best = t
				}
				break
			}
		}
	}
	return best
}

// Decide says whether ev interrupts me now (immediate) or goes into the next digest. v is the
// handoff as the hub shows it after the event. During quiet hours nothing is immediate: the
// event goes to the digest, and callers that want the urgent ones at the end of quiet hours
// ask Decide again with Quiet "" (see QuietEnd).
func Decide(ev client.Event, v client.View, me string, now time.Time, cfg Config) (immediate bool, digest bool) {
	urgent := false
	open := !v.State.Terminal()
	switch ev.Kind {
	case "needs-person":
		urgent = open && (v.WaitingOn == me || PointWaitsOn(v, me))
	case "final-call":
		urgent = open && mustAccept(v, me)
	case "new":
		// The hub marks it Urgent when direct (a final call: the sender waits on my accept)
		// or due within a day; the view is checked too (an event without the flag).
		urgent = open && (ev.Urgent || v.Direct || v.Due != nil && v.Due.Sub(now) <= 24*time.Hour)
	case "closed":
	default:
		return false, false
	}
	if urgent && !InQuiet(now, cfg) {
		return true, false
	}
	return false, true
}

// WaitsOn reports whether the open handoff v waits on me (member me, role role): the hub
// names me or my role while no one of it has taken the handoff, or a needs-person point
// waits on me (PointWaitsOn). It is the "Needs you" and start-up badge rule.
func WaitsOn(v client.View, me, role string) bool {
	switch {
	case v.State.Terminal() || me == "":
		return false
	case v.WaitingOn == me, role != "" && v.WaitingOn == role && v.Receiver == "":
		return true
	}
	return PointWaitsOn(v, me)
}

// PointWaitsOn reports whether a needs-person point waits on me: one my own agent raised
// (agents escalate to their person) or one a person of the other side raised. The hub's
// WaitingOn names only one person, and none while agents still work on other points.
func PointWaitsOn(v client.View, me string) bool {
	if me != v.From && me != v.Receiver && v.Receiver != "" {
		return false
	}
	for _, p := range v.Points {
		if p.Status != "needs-person" {
			continue
		}
		if p.By.Agent == (p.By.Member == me) {
			return true
		}
	}
	return false
}

// mustAccept: the final call waits for my accept (I am the sender, the receiver, or one of an
// unclaimed role's members who got the event).
func mustAccept(v client.View, me string) bool {
	if v.Accepted[me] {
		return false
	}
	switch {
	case me == v.From, me == v.Receiver:
		return true
	case v.Receiver == "":
		return true
	}
	return false
}
