package usage

import (
	"testing"
	"time"
)

func acct(tool, name, state string, stale bool, ws ...Window) Account {
	return Account{Tool: tool, Name: name, State: state, Stale: stale, Windows: ws, FetchedAt: time.Now()}
}

func TestLoadIsMaxOf5hAndWeek(t *testing.T) {
	a := acct("claude", "main", StateOK, false, Window{Label: "5h", Percent: 20}, Window{Label: "7d", Percent: 55}, Window{Label: "7d opus", Percent: 99})
	if got := a.LoadAt(time.Now()); got != 55 {
		t.Fatalf("Load = %v, want 55 (per-model windows do not count)", got)
	}
	if got := acct("claude", "x", StateOK, false, Window{Label: "7d opus", Percent: 10}).LoadAt(time.Now()); got != -1 {
		t.Fatalf("Load without 5h/7d = %v, want -1", got)
	}
}

func TestPick(t *testing.T) {
	r := Report{Accounts: []Account{
		acct("claude", "main", StateOK, false, Window{Label: "5h", Percent: 92}),
		acct("claude", "work", StateOK, false, Window{Label: "5h", Percent: 31}, Window{Label: "7d", Percent: 40}),
		acct("claude", "out", StateLoggedOut, false),
		acct("claude", "expired", StateExpired, false, Window{Label: "5h", Percent: 0}),
		acct("claude", "idle", StateIdle, true, Window{Label: "5h", Percent: 45}),
		acct("claude", "gone", StateOK, false, Window{Label: "5h", Percent: 0}), // not registered any more
		acct("codex", "main", StateOK, false, Window{Label: "5h", Percent: 1}),
	}}
	names := []string{"main", "work", "out", "expired", "idle"}
	got, ok := Pick(r, "claude", names, time.Now())
	if !ok || got.Name != "work" || got.LoadAt(time.Now()) != 40 {
		t.Fatalf("Pick = %+v %v, want work at 40", got, ok)
	}
	// A tie goes to the first name.
	r.Accounts[4].Windows[0].Percent = 40
	if got, _ := Pick(r, "claude", []string{"idle", "work"}, time.Now()); got.Name != "idle" {
		t.Fatalf("tie = %s, want idle (first named)", got.Name)
	}
	if _, ok := Pick(r, "claude", []string{"out", "expired"}, time.Now()); ok {
		t.Fatal("logged-out and expired accounts are never picked")
	}
	// A failed fetch without kept figures is not usable; with them it is.
	r2 := Report{Accounts: []Account{acct("codex", "a", StateError, false, Window{Label: "5h", Percent: 1}), acct("codex", "b", StateError, true, Window{Label: "5h", Percent: 50})}}
	if got, ok := Pick(r2, "codex", []string{"a", "b"}, time.Now()); !ok || got.Name != "b" {
		t.Fatalf("Pick over errors = %+v %v, want b", got, ok)
	}
}

func TestSuggest(t *testing.T) {
	r := Report{Accounts: []Account{
		acct("claude", "main", StateOK, false, Window{Label: "5h", Percent: 92}),
		acct("claude", "work", StateOK, false, Window{Label: "5h", Percent: 31}),
	}}
	names := []string{"main", "work"}
	if got, ok := Suggest(r, "claude", "main", names, time.Now()); !ok || got.Name != "work" {
		t.Fatalf("Suggest(main) = %+v %v, want work", got, ok)
	}
	if _, ok := Suggest(r, "claude", "work", names, time.Now()); ok {
		t.Fatal("an account below 90 % gets no suggestion")
	}
	r.Accounts[1].Windows[0].Percent = 95
	if _, ok := Suggest(r, "claude", "main", names, time.Now()); ok {
		t.Fatal("no suggestion when every other account is at 90 % too")
	}
	r.Accounts[0].Windows[0].Percent = 90
	r.Accounts[1].Windows[0].Percent = 89.5
	if got, ok := Suggest(r, "claude", "main", names, time.Now()); !ok || got.Name != "work" {
		t.Fatalf("at exactly 90 %% the hint shows: %+v %v", got, ok)
	}
}

// Each account is judged by its own fetch time: figures older than
// RouteMaxAge are not routable, even in a cache refreshed just now
// (every fetch may have failed and kept old figures). A window whose
// reset time passed counts 0 (review I1).
func TestRoutingJudgesEachAccountByItsFetchTime(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	work := acct("claude", "work", StateError, true, Window{Label: "5h", Percent: 13})
	work.FetchedAt = now.Add(-3 * time.Hour)
	main := acct("claude", "main", StateOK, false, Window{Label: "5h", Percent: 50})
	main.FetchedAt = now
	r := Report{UpdatedAt: now, Accounts: []Account{main, work}}
	if got, ok := Pick(r, "claude", []string{"main", "work"}, now); !ok || got.Name != "main" {
		t.Fatalf("Pick = %+v %v, want main (work's figures are 3 h old)", got, ok)
	}
	if _, ok := Pick(r, "claude", []string{"work"}, now); ok {
		t.Fatal("an account with 3-hour-old figures was picked")
	}
	r.Accounts[1].FetchedAt = now.Add(-5 * time.Minute)
	if got, _ := Pick(r, "claude", []string{"main", "work"}, now); got.Name != "work" {
		t.Fatalf("kept figures 5 min old: %s, want work", got.Name)
	}
	// No fetch time: never routable.
	r.Accounts[1].FetchedAt = time.Time{}
	if got, _ := Pick(r, "claude", []string{"main", "work"}, now); got.Name != "main" {
		t.Fatalf("no fetch time: %s", got.Name)
	}

	// A reset in the past counts 0.
	a := acct("claude", "x", StateOK, false, Window{Label: "5h", Percent: 95, ResetsAt: now.Add(-time.Minute)},
		Window{Label: "7d", Percent: 20, ResetsAt: now.Add(48 * time.Hour)})
	if got := a.LoadAt(now); got != 20 {
		t.Fatalf("LoadAt = %v, want 20 (the 5h window reset)", got)
	}

	// Suggest: the hot account's stale figures suggest nothing; a fresh
	// hot account is moved to a fresh cooler one only.
	hot := acct("claude", "main", StateOK, false, Window{Label: "5h", Percent: 95})
	hot.FetchedAt = now
	cool := acct("claude", "work", StateError, true, Window{Label: "5h", Percent: 10})
	cool.FetchedAt = now.Add(-time.Hour)
	r = Report{UpdatedAt: now, Accounts: []Account{hot, cool}}
	if _, ok := Suggest(r, "claude", "main", []string{"main", "work"}, now); ok {
		t.Fatal("suggested an account whose figures are an hour old")
	}
	r.Accounts[1].FetchedAt = now
	if got, ok := Suggest(r, "claude", "main", []string{"main", "work"}, now); !ok || got.Name != "work" {
		t.Fatalf("Suggest = %+v %v", got, ok)
	}
}

// Windows other than 5h and 7d count (codex reports one 1d window);
// per-model ones ("7d opus") do not (review M1).
func TestLoadCountsEveryPlanWindow(t *testing.T) {
	now := time.Now()
	if got := acct("codex", "main", StateOK, false, Window{Label: "1d", Percent: 30}).LoadAt(now); got != 30 {
		t.Fatalf("1d window: %v", got)
	}
	if got := acct("claude", "x", StateOK, false, Window{Label: "7d opus", Percent: 99}, Window{Label: "5h", Percent: 5}).LoadAt(now); got != 5 {
		t.Fatalf("per-model window counted: %v", got)
	}
}
