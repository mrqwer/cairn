package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/approval"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/usage"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// saveUsage writes the usage cache of the test home, updated at.
func saveUsage(t *testing.T, dir string, at time.Time, as ...usage.Account) {
	t.Helper()
	if err := usage.Save(xdg.Dirs{State: filepath.Join(dir, "state/cairn")}, usage.Report{UpdatedAt: at, Accounts: as}); err != nil {
		t.Fatal(err)
	}
}

func lim(tool, name string, five, week float64) usage.Account {
	return usage.Account{Tool: tool, Name: name, State: usage.StateOK, FetchedAt: time.Now(),
		Windows: []usage.Window{{Label: "5h", Percent: five}, {Label: "7d", Percent: week}}}
}

func stoppedConv(t *testing.T, dir, tool, name, acct string) string {
	t.Helper()
	id := conv.NewID(findT0, nil)
	putConv(t, dir, conv.Conversation{ID: id, Tool: tool, Name: name, NativeID: nativeUUID(7), Cwd: dir, Account: acct,
		State: conv.StateStopped, CreatedAt: findT0, LastActivityAt: findT0})
	return id
}

func TestSwitchAccountAuto(t *testing.T) {
	dir, _ := usageTestEnv(t, `{"five_hour":{"utilization":92},"seven_day":{"utilization":10}}`)
	mustRun(t, "", "account", "add", "claude", "spare", "--no-login")
	id := stoppedConv(t, dir, "claude", "r1", "")
	now := time.Now()
	spare := usage.Account{Tool: "claude", Name: "spare", State: usage.StateLoggedOut}
	saveUsage(t, dir, now, lim("claude", "main", 92, 10), lim("claude", "work", 31, 40), spare)

	out := mustRun(t, "", "agent", "switch", id, "--account", "auto")
	if c := onlyConv(t, dir); c.Account != "work" || !strings.Contains(out, "account auto: work (40% of its limits used; figures from just now)") {
		t.Fatalf("auto did not pick work: %+v\n%s", c, out)
	}
	// Already on the account with the most headroom: nothing moves.
	if out := mustRun(t, "", "agent", "switch", id, "--account", "auto"); !strings.Contains(out, "already on account work") {
		t.Fatalf("second auto:\n%s", out)
	}

	// A cache older than 10 minutes is refused, naming --refresh.
	saveUsage(t, dir, now.Add(-11*time.Minute), lim("claude", "main", 1, 1), lim("claude", "work", 31, 40))
	if out, err := runHost(t, "", "agent", "switch", id, "--account", "auto"); err == nil || !strings.Contains(err.Error(), "add --refresh") {
		t.Fatalf("old cache accepted: %v\n%s", err, out)
	}
	if c := onlyConv(t, dir); c.Account != "work" {
		t.Fatalf("refused switch moved the conversation: %+v", c)
	}
	if _, err := runHost(t, "", "agent", "switch", id, "--account", "main", "--refresh"); err == nil || !strings.Contains(err.Error(), "--refresh goes with --account auto") {
		t.Fatalf("--refresh without auto: %v", err)
	}

	// --refresh asks the tools: main answers (92 %), work's login is
	// refused and spare is not logged in, so main is the only choice.
	out = mustRun(t, "", "agent", "switch", id, "--account", "auto", "--refresh")
	if c := onlyConv(t, dir); c.Account != "" || !strings.Contains(out, "account auto: main (92%") {
		t.Fatalf("auto after refresh: %+v\n%s", c, out)
	}

	// Every account at its limit: refused.
	saveUsage(t, dir, time.Now(), lim("claude", "main", 100, 50), lim("claude", "work", 100, 100))
	if _, err := runHost(t, "", "agent", "switch", id, "--account", "auto"); err == nil || !strings.Contains(err.Error(), "every claude account is at its limit") {
		t.Fatalf("all at limit: %v", err)
	}
	// No usable figures at all.
	saveUsage(t, dir, time.Now(), spare)
	if _, err := runHost(t, "", "agent", "switch", id, "--account", "auto"); err == nil || !strings.Contains(err.Error(), "no logged-in claude account has usage figures") {
		t.Fatalf("no figures: %v", err)
	}
	// auto is never an account name.
	if _, err := runHost(t, "", "account", "add", "claude", "auto", "--no-login"); err == nil {
		t.Fatal("an account named auto was added")
	}
}

// --account auto judges each account by its own fetch time: a cache
// refreshed just now whose work figures were kept from 3 hours ago (every
// fetch of work failed) does not pick work; the note says how old the
// figures are. A window whose reset passed counts 0 (review I1).
func TestAutoAccountJudgesEachAccountsFetchTime(t *testing.T) {
	dir, _ := usageTestEnv(t, `{}`)
	id := stoppedConv(t, dir, "claude", "r1", "")
	now := time.Now()
	stale := lim("claude", "work", 13, 13)
	stale.State, stale.Stale, stale.FetchedAt = usage.StateError, true, now.Add(-3*time.Hour)
	saveUsage(t, dir, now, lim("claude", "main", 50, 60), stale)
	out := mustRun(t, "", "agent", "switch", id, "--account", "auto")
	if !strings.Contains(out, "already on account main") && !strings.Contains(out, "account auto: main") {
		t.Fatalf("stale work considered:\n%s", out)
	}
	if c := onlyConv(t, dir); c.Account != "" {
		t.Fatalf("moved to %q on 3-hour-old figures", c.Account)
	}
	// Only stale figures: refused, naming --refresh.
	m := lim("claude", "main", 1, 1)
	m.FetchedAt = now.Add(-time.Hour)
	saveUsage(t, dir, now, m, stale)
	if _, err := runHost(t, "", "agent", "switch", id, "--account", "auto"); err == nil || !strings.Contains(err.Error(), "--refresh") {
		t.Fatalf("stale figures only: %v", err)
	}
	// Kept figures a few minutes old: the note gives their age; a 5h
	// window that reset counts 0.
	kept := lim("claude", "work", 95, 20)
	kept.Windows[0].ResetsAt = now.Add(-time.Minute)
	kept.State, kept.Stale, kept.FetchedAt = usage.StateError, true, now.Add(-7*time.Minute)
	saveUsage(t, dir, now, lim("claude", "main", 50, 60), kept)
	out = mustRun(t, "", "agent", "switch", id, "--account", "auto")
	if c := onlyConv(t, dir); c.Account != "work" || !strings.Contains(out, "account auto: work (20% of its limits used; figures from 7 min ago)") {
		t.Fatalf("kept figures: %+v\n%s", c, out)
	}
}

// An account logged out since the cache was written is not picked: the
// login file is checked (stat only) at pick time (review M3).
func TestAutoAccountChecksLoginFile(t *testing.T) {
	dir, _ := usageTestEnv(t, `{}`)
	id := stoppedConv(t, dir, "claude", "r1", "")
	saveUsage(t, dir, time.Now(), lim("claude", "main", 50, 60), lim("claude", "work", 5, 5))
	if err := os.Remove(filepath.Join(dir, "data/cairn/accounts/claude/work/.credentials.json")); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, "", "agent", "switch", id, "--account", "auto")
	if c := onlyConv(t, dir); c.Account != "" {
		t.Fatalf("picked logged-out work: %+v\n%s", c, out)
	}
}

func TestNewAccountAuto(t *testing.T) {
	dir, _ := accountsTestEnv(t)
	p := filepath.Join(dir, "config/cairn/tools/fake.toml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append([]byte("limits = \"claude-oauth@1\"\n"), b...), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "account", "add", "fake", "work", "--no-login")
	writePriv(t, filepath.Join(dir, "data/cairn/accounts/fake/work/.credentials.json"), "work login")
	saveUsage(t, dir, time.Now(), lim("fake", "main", 95, 20), lim("fake", "work", 12, 30))
	out := mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "n1", "--account", "auto")
	if c := onlyConv(t, dir); c.Account != "work" || !strings.Contains(out, "account auto: work (30%") {
		t.Fatalf("new auto: %+v\n%s", c, out)
	}
	if _, err := runHost(t, "", "agent", "new", "fake", "--project", "demo", "--refresh"); err == nil {
		t.Fatal("--refresh without --account auto accepted")
	}
	// A tool whose limits cairn cannot read cannot route.
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runHost(t, "", "agent", "new", "fake", "--project", "demo", "--account", "auto"); err == nil || !strings.Contains(err.Error(), "cannot read the plan limits of fake") {
		t.Fatalf("auto without limits: %v", err)
	}
}

// builtinLimit is the limit message regex of a built-in adapter.
func builtinLimit(t *testing.T, tool string) *regexp.Regexp {
	t.Helper()
	as, _, err := adapter.Load(wsRoot, xdg.Dirs{Config: t.TempDir(), Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if a.Name == tool {
			return regexp.MustCompile(a.Account.LimitMessage)
		}
	}
	t.Fatalf("no built-in %s", tool)
	return nil
}

func TestLimitShown(t *testing.T) {
	claude, codex := builtinLimit(t, "claude"), builtinLimit(t, "codex")
	for _, s := range []string{
		"│ 5-hour limit reached ∙ resets 3pm │",
		"Claude usage limit reached. Your limit will reset at 5pm (Europe/London).",
		"You've hit your limit · resets 3am (UTC)",
		"You’ve hit your session limit · resets 8pm",
		"Weekly limit reached ∙ resets Oct 9 at 10am",
	} {
		if !limitShown(claude, "earlier output\n"+s+"\n\n> \n") {
			t.Errorf("claude message not seen: %q", s)
		}
	}
	if !limitShown(codex, "■ You've hit your usage limit. Upgrade to Pro, or try again at 4:05 PM.\n› ") {
		t.Error("codex message not seen")
	}
	for _, s := range []string{"Approaching usage limit · resets at 3pm", "fixing the rate limit in the client", ""} {
		if limitShown(claude, s) || limitShown(codex, s) {
			t.Errorf("not a limit message, but seen: %q", s)
		}
	}
	// A message scrolled above the last 15 lines is history.
	if limitShown(claude, "5-hour limit reached ∙ resets 3pm\n"+strings.Repeat("work line\n", limitTail)) {
		t.Error("an old message counted")
	}
}

func TestClaimAutoSwitchOncePerWindow(t *testing.T) {
	dirs := xdg.Dirs{State: t.TempDir()}
	t0 := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	for i, c := range []struct {
		id   string
		at   time.Time
		want bool
	}{
		{"A", t0, true}, {"A", t0.Add(4 * time.Hour), false}, {"B", t0.Add(time.Hour), true},
		{"A", t0.Add(5 * time.Hour), true}, {"B", t0.Add(2 * time.Hour), false},
	} {
		got, err := claimAutoSwitch(dirs, c.id, c.at)
		if err != nil || got != c.want {
			t.Fatalf("step %d (%s at +%v): %v %v, want %v", i, c.id, c.at.Sub(t0), got, err, c.want)
		}
	}
	if fi, err := os.Stat(autoSwitchPath(dirs)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("ledger: %v %v", fi, err)
	}
}

// autoSwitchEnv is usageTestEnv with a stopped claude conversation on
// main in a live pane %9 showing screen, a fresh cache (main at its
// limit, work with headroom), agents.auto_switch as given and no settle
// wait. It returns the home, the conversation and the spawned runs.
func autoSwitchEnv(t *testing.T, on bool, screen string) (string, string, *[]string) {
	t.Helper()
	dir, _ := usageTestEnv(t, `{}`)
	id := stoppedConv(t, dir, "claude", "lim", "")
	saveUsage(t, dir, time.Now(), lim("claude", "main", 100, 60), lim("claude", "work", 20, 30))
	if on {
		if err := os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte("[agents]\nauto_switch = true\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldSettle, oldSpawn, oldPane := limitSettle, autoSwitchSpawn, approvalPane
	t.Cleanup(func() { limitSettle, autoSwitchSpawn, approvalPane = oldSettle, oldSpawn, oldPane })
	limitSettle = 0
	spawned := &[]string{}
	autoSwitchSpawn = func(id string) { *spawned = append(*spawned, id) }
	keys := &[]string{}
	approvalPane = func(string, string) approval.Pane { return screenPane{screen: screen, keys: keys} }
	return dir, id, spawned
}

// livePaneFor puts conversation id in a live pane %9 of the fake tmux.
func livePaneFor(t *testing.T, id string) {
	t.Helper()
	d, err := newDriver("")
	if err != nil {
		t.Fatal(err)
	}
	fd := d.(*fakeDriver)
	fd.sessions = append(fd.sessions, &fSession{id: "$9", name: "lim", key: "lim", windows: []*fWindow{{id: "@9", key: "lim/agent", name: "agent",
		panes: []*fPane{{id: "%9", key: "lim/agent/1", pid: 109, cmd: "claude", agent: id}}}}})
}

func TestEventHookStartsAutoSwitch(t *testing.T) {
	dir, id, spawned := autoSwitchEnv(t, false, "")
	mustRun(t, "", "event", "--conversation", id, "--kind", "idle")
	if len(*spawned) != 0 {
		t.Fatalf("auto_switch off, yet spawned %v", *spawned)
	}
	if err := os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte("[agents]\nauto_switch = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "event", "--conversation", id, "--kind", "working")
	mustRun(t, "", "event", "--conversation", id, "--kind", "waiting")
	mustRun(t, "", "event", "--conversation", id, "--kind", "idle")
	if len(*spawned) != 2 || (*spawned)[0] != id {
		t.Fatalf("spawned %v, want the waiting and the idle event", *spawned)
	}
	// Switched within the window: the hook does not even start a run.
	if _, err := claimAutoSwitch(xdg.Dirs{State: filepath.Join(dir, "state/cairn")}, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "event", "--conversation", id, "--kind", "idle")
	if len(*spawned) != 2 {
		t.Fatalf("spawned again within 5 h: %v", *spawned)
	}
}

func TestSwitchOnLimit(t *testing.T) {
	dir, id, _ := autoSwitchEnv(t, true, "working…\n5-hour limit reached ∙ resets 3pm\n> \n")
	// No live pane: nothing done.
	if out := mustRun(t, "", "agent", "switch", id, "--account", "auto", "--on-limit"); !strings.Contains(out, "no live pane") {
		t.Fatalf("no pane:\n%s", out)
	}
	livePaneFor(t, id)
	out := mustRun(t, "", "agent", "switch", id, "--account", "auto", "--on-limit")
	if c := onlyConv(t, dir); c.Account != "work" || !strings.Contains(out, "account auto: work") {
		t.Fatalf("on-limit switch: %+v\n%s", c, out)
	}
	// Once per conversation per 5 hours.
	if _, err := testStore(dir).Update(id, func(r *conv.Conversation) error { r.Account = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, "", "agent", "switch", id, "--account", "auto", "--on-limit"); !strings.Contains(out, "switched in the last 5 h") || onlyConv(t, dir).Account != "" {
		t.Fatalf("second on-limit:\n%s", out)
	}
	if _, err := runHost(t, "", "agent", "switch", id, "--account", "work", "--on-limit"); err == nil {
		t.Fatal("--on-limit without auto accepted")
	}
}

func TestSwitchOnLimitNeedsTheMessageAndTheSetting(t *testing.T) {
	dir, id, _ := autoSwitchEnv(t, true, "all done\n> \n")
	livePaneFor(t, id)
	if out := mustRun(t, "", "agent", "switch", id, "--account", "auto", "--on-limit"); !strings.Contains(out, "no limit message") || onlyConv(t, dir).Account != "" {
		t.Fatalf("no message:\n%s", out)
	}
	if err := os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte("[agents]\nauto_switch = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, "", "agent", "switch", id, "--account", "auto", "--on-limit"); !strings.Contains(out, "auto_switch is off") {
		t.Fatalf("off:\n%s", out)
	}
}

// An auto-switch's notification counts against the watcher's per-minute
// cap (agents.notify.max_per_minute), in the watcher's ledger (review M5).
func TestAutoSwitchNoticeRespectsCap(t *testing.T) {
	dirs := xdg.Dirs{State: t.TempDir()}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for i := range 3 {
		if !noticeAllowed(dirs, 3, now.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("notice %d held back under the cap", i)
		}
	}
	if noticeAllowed(dirs, 3, now.Add(5*time.Second)) {
		t.Fatal("a fourth notice within the minute was allowed")
	}
	if !noticeAllowed(dirs, 3, now.Add(2*time.Minute)) {
		t.Fatal("held back after the minute passed")
	}
}
