package usage

import "testing"

func acct(tool, name, state string, stale bool, ws ...Window) Account {
	return Account{Tool: tool, Name: name, State: state, Stale: stale, Windows: ws}
}

func TestLoadIsMaxOf5hAndWeek(t *testing.T) {
	a := acct("claude", "main", StateOK, false, Window{Label: "5h", Percent: 20}, Window{Label: "7d", Percent: 55}, Window{Label: "7d opus", Percent: 99})
	if got := a.Load(); got != 55 {
		t.Fatalf("Load = %v, want 55 (per-model windows do not count)", got)
	}
	if got := acct("claude", "x", StateOK, false, Window{Label: "7d opus", Percent: 10}).Load(); got != -1 {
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
	got, ok := Pick(r, "claude", names)
	if !ok || got.Name != "work" || got.Load() != 40 {
		t.Fatalf("Pick = %+v %v, want work at 40", got, ok)
	}
	// A tie goes to the first name.
	r.Accounts[4].Windows[0].Percent = 40
	if got, _ := Pick(r, "claude", []string{"idle", "work"}); got.Name != "idle" {
		t.Fatalf("tie = %s, want idle (first named)", got.Name)
	}
	if _, ok := Pick(r, "claude", []string{"out", "expired"}); ok {
		t.Fatal("logged-out and expired accounts are never picked")
	}
	// A failed fetch without kept figures is not usable; with them it is.
	r2 := Report{Accounts: []Account{acct("codex", "a", StateError, false, Window{Label: "5h", Percent: 1}), acct("codex", "b", StateError, true, Window{Label: "5h", Percent: 50})}}
	if got, ok := Pick(r2, "codex", []string{"a", "b"}); !ok || got.Name != "b" {
		t.Fatalf("Pick over errors = %+v %v, want b", got, ok)
	}
}

func TestSuggest(t *testing.T) {
	r := Report{Accounts: []Account{
		acct("claude", "main", StateOK, false, Window{Label: "5h", Percent: 92}),
		acct("claude", "work", StateOK, false, Window{Label: "5h", Percent: 31}),
	}}
	names := []string{"main", "work"}
	if got, ok := Suggest(r, "claude", "main", names); !ok || got.Name != "work" {
		t.Fatalf("Suggest(main) = %+v %v, want work", got, ok)
	}
	if _, ok := Suggest(r, "claude", "work", names); ok {
		t.Fatal("an account below 90 % gets no suggestion")
	}
	r.Accounts[1].Windows[0].Percent = 95
	if _, ok := Suggest(r, "claude", "main", names); ok {
		t.Fatal("no suggestion when every other account is at 90 % too")
	}
	r.Accounts[0].Windows[0].Percent = 90
	r.Accounts[1].Windows[0].Percent = 89.5
	if got, ok := Suggest(r, "claude", "main", names); !ok || got.Name != "work" {
		t.Fatalf("at exactly 90 %% the hint shows: %+v %v", got, ok)
	}
}
