package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/usage"
	"github.com/mrqwer/cairn/v4/internal/doctor"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/workspace"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// usageTestEnv is a temp home whose claude main account is logged in
// (fixture credentials) and has an account work; the usage endpoint is a
// fake TLS server, no agy runs and no codex is found. It returns the home
// and how many spawns of a background refresh were asked.
func usageTestEnv(t *testing.T, body string) (string, *int) {
	t.Helper()
	dir, _, _ := agentsTestEnv(t)
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-SECRET-main" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	oldF, oldS := usageFetcher, usageSpawn
	spawns := 0
	t.Cleanup(func() { usageFetcher, usageSpawn = oldF, oldS })
	usageFetcher = usage.Fetcher{Client: s.Client(), ClaudeURL: s.URL, AgyPorts: func(string) []int { return nil },
		LookPath: func(string) (string, error) { return "", errors.New("not found") }}
	usageSpawn = func() { spawns++ }
	exp := strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10)
	writePriv(t, filepath.Join(dir, ".claude/.credentials.json"), `{"claudeAiOauth":{"accessToken":"tok-SECRET-main","expiresAt":`+exp+`,"subscriptionType":"max"}}`)
	writePriv(t, filepath.Join(dir, ".claude.json"), `{"oauthAccount":{"emailAddress":"me@example.com"}}`)
	mustRun(t, "", "account", "add", "claude", "work", "--no-login")
	writePriv(t, filepath.Join(dir, "data/cairn/accounts/claude/work/.credentials.json"), `{"claudeAiOauth":{"accessToken":"tok-SECRET-work","expiresAt":`+exp+`}}`)
	return dir, &spawns
}

func writePriv(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAccountUsageRefreshAndShow(t *testing.T) {
	dir, spawns := usageTestEnv(t, `{"five_hour":{"utilization":52,"resets_at":"`+time.Now().Add(2*time.Hour+14*time.Minute+30*time.Second).UTC().Format(time.RFC3339)+`"},"seven_day":{"utilization":93}}`)
	out := mustRun(t, "", "account", "usage", "--refresh")
	for _, want := range []string{"AI usage · updated just now", "\nclaude\n", "me@example.com · max", "52%", "resets in 2h 14m", "93%",
		"login expired — cairn account login claude work", "\ncodex\n", "not logged in — cairn account login codex main",
		"\nagy\n", "agy is not running", "▲ main 93% — no other claude account below 70%"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		if ui.Width(l) > 80 {
			t.Errorf("wider than 80: %q", l)
		}
	}
	if strings.Contains(out, "SECRET") || *spawns != 0 {
		t.Fatalf("spawns %d\n%s", *spawns, out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "state/cairn/usage.json"))
	if err != nil || strings.Contains(string(b), "SECRET") {
		t.Fatalf("%v\n%s", err, b)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "state/cairn/usage.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	// A fresh cache is shown as it is; an old one is shown and refreshed
	// in the background.
	start := time.Now()
	js := mustRun(t, "", "account", "usage", "--json")
	if time.Since(start) > time.Second || *spawns != 0 {
		t.Fatalf("slow or spawned: %v %d", time.Since(start), *spawns)
	}
	var r usage.Report
	if err := json.Unmarshal([]byte(js), &r); err != nil || len(r.Accounts) != 4 || r.Accounts[1].Tool != "claude" || r.Accounts[2].State != usage.StateExpired {
		t.Fatalf("%v %s", err, js)
	}
	r.UpdatedAt = time.Now().Add(-5 * time.Minute)
	if err := usage.Save(xdg.Dirs{State: filepath.Join(dir, "state/cairn")}, r); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, "", "account", "usage"); !strings.Contains(out, "updated 5 min ago · refreshing…") || *spawns != 1 {
		t.Fatalf("spawns %d\n%s", *spawns, out)
	}
}

func TestAccountUsagePopupAndStatusBadge(t *testing.T) {
	dir, _ := usageTestEnv(t, `{"five_hour":{"utilization":71}}`)
	// No cache yet: the popup asks for one; q closes it.
	out := mustRun(t, "q", "account", "usage", "--popup")
	if !strings.Contains(out, "\x1b[H\x1b[2J") || !strings.Contains(out, "r refresh · q close") || strings.Contains(out, "SECRET") {
		t.Fatalf("%q", out)
	}
	mustRun(t, "", "account", "usage", "--refresh")
	if out := mustRun(t, "", "status", "--tmux", "--usage"); out != "#[fg=#f6c177]claude 71%#[fg=default]\n" {
		t.Fatalf("%q", out)
	}
	if out := mustRun(t, "", "status", "--tmux"); out != "" {
		t.Fatalf("%q", out)
	}
	// An old cache is shown dimmed, with ~.
	st := xdg.Dirs{State: filepath.Join(dir, "state/cairn")}
	r, _ := usage.Load(st)
	r.UpdatedAt = time.Now().Add(-10 * time.Minute)
	if err := usage.Save(st, r); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, "", "status", "--tmux", "--usage"); out != "#[fg=#777d85]claude 71%~#[fg=default]\n" {
		t.Fatalf("%q", out)
	}
	_ = dir
}

func TestSwitchHints(t *testing.T) {
	as := []usage.Account{
		{Tool: "claude", Name: "main", State: usage.StateOK, Windows: []usage.Window{{Label: "5h", Percent: 92}}},
		{Tool: "claude", Name: "work", State: usage.StateOK, Windows: []usage.Window{{Label: "5h", Percent: 20}}},
		{Tool: "claude", Name: "old", State: usage.StateExpired},
	}
	got := switchHints(as, map[string][]string{"claude/main": {"c1", "c2"}}, time.Now())
	if len(got) != 1 || got[0] != "main 92% — switch: cairn agent switch c1 --account work (+1 more)" {
		t.Fatalf("%q", got)
	}
	if got := switchHints(as, nil, time.Now()); got[0] != "main 92% — use work: cairn account default claude work" {
		t.Fatalf("%q", got)
	}
	// An idle account counts by its last known figures, said so.
	as[1].State, as[1].Stale, as[1].FetchedAt = usage.StateIdle, true, time.Now().Add(-3*time.Hour)
	if got := switchHints(as, nil, time.Now()); got[0] != "main 92% — use work: cairn account default claude work (work last known 20%, 3 h ago)" {
		t.Fatalf("%q", got)
	}
	as[1].State, as[1].Stale = usage.StateOK, false
	out := renderUsage(usage.Report{UpdatedAt: time.Now(), Accounts: as}, nil, true, false, time.Now())
	long := renderUsage(usage.Report{UpdatedAt: time.Now(), Accounts: []usage.Account{{Tool: "claude", Name: "main", State: usage.StateError, Stale: true, FetchedAt: time.Now().Add(-50 * time.Minute),
		Windows: []usage.Window{{Label: "7d oauth apps", Percent: 3, ResetsAt: time.Now().Add(100 * time.Hour)}}}}}, nil, false, false, time.Now())
	for _, l := range strings.Split(long, "\n") {
		if ui.Width(l) > 78 {
			t.Errorf("wider than 78: %q", l)
		}
	}
	if !strings.Contains(long, "7d oauth apps ") {
		t.Errorf("label cut:\n%s", long)
	}
	if !strings.Contains(out, "\x1b[38;2;235;111;146m") || !strings.Contains(out, "\x1b[38;2;143;201;138m") {
		t.Fatalf("no palette colours: %q", out)
	}
}

func TestUsageLiveCountsByRecordedAccount(t *testing.T) {
	dir, _ := usageTestEnv(t, `{}`)
	st := testStore(dir)
	for _, c := range []conv.Conversation{
		{ID: "w1", Tool: "claude", Account: "work", State: conv.StateWaiting},
		{ID: "m1", Tool: "claude", State: conv.StateWaiting},
		{ID: "i1", Tool: "claude", Account: "work", State: conv.StateIdle},
	} {
		if err := st.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	e, err := loadAgents()
	if err != nil {
		t.Fatal(err)
	}
	counts, ids := e.usageLive()
	if counts["claude/work"].Waiting != 1 || counts["claude/main"].Waiting != 1 || ids["claude/work"][0] != "w1" {
		t.Fatalf("%+v %+v", counts, ids)
	}
}

func TestDoctorWebServicePath(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	exe := func(d string) string {
		p := filepath.Join(dir, d, "claude")
		writePriv(t, p, "#!/bin/sh\n")
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, d)
	}
	svc, shell := exe("svcbin"), exe("shellbin")
	t.Setenv("PATH", shell)
	e, err := loadAgents()
	if err != nil {
		t.Fatal(err)
	}
	run := func() doctor.Result { return webPathCheck(e).Run(context.Background()) }
	if r := run(); r.Status != doctor.OK || !strings.Contains(r.Evidence, "no cairn-web.service") {
		t.Fatalf("%+v", r)
	}
	unit := filepath.Join(dir, "config/systemd/user/cairn-web.service")
	writePriv(t, unit, "[Service]\nExecStart=/x web\n")
	if r := run(); r.Status != doctor.Warn || !strings.Contains(r.Evidence, "sets no PATH") {
		t.Fatalf("%+v", r)
	}
	writePriv(t, unit, "[Service]\nEnvironment="+workspace.SystemdQuote("PATH="+svc+":/nonexistent")+"\nExecStart=/x web\n")
	if r := run(); r.Status != doctor.Warn || !strings.Contains(r.Evidence, "claude: service "+svc+"/claude, shell "+shell+"/claude") {
		t.Fatalf("%+v", r)
	}
	writePriv(t, unit, "[Service]\nEnvironment="+workspace.SystemdQuote("PATH="+shell)+"\n")
	if r := run(); r.Status != doctor.OK {
		t.Fatalf("%+v", r)
	}
}
