package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/execx"
)

// fakeNotifySend writes a notify-send stand-in that logs its argv (one
// call per line, arguments separated by "|", newlines as "~") and makes the watcher find it.
// No real notification is ever sent.
func fakeNotifySend(t *testing.T) (log string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "notify-send")
	log = bin + ".log"
	script := "#!/bin/sh\nprintf '%s|' \"$@\" | tr '\\n' '~' >> '" + log + "'\necho >> '" + log + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	old := notifyLookPath
	t.Cleanup(func() { notifyLookPath = old })
	notifyLookPath = func(name string) (string, error) {
		if name != "notify-send" {
			t.Fatalf("looked up %q", name)
		}
		return bin, nil
	}
	return log
}

func notifyCalls(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func setState(t *testing.T, dir, id, state string) {
	t.Helper()
	if _, err := testStore(dir).Update(id, func(r *conv.Conversation) error {
		r.State, r.LastActivityAt = state, time.Now().UTC()
		if state == conv.StateWaiting {
			r.WaitingReason = "Claude needs your permission"
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func watchConv(id, state string) conv.Conversation {
	t := time.Now().UTC()
	return conv.Conversation{ID: id, Tool: "fake", Name: "name " + id, Project: "demo", State: state, CreatedAt: t, LastActivityAt: t}
}

func TestWatchFirstRunSeedsWithoutNotifying(t *testing.T) {
	dir := hostTestEnv(t)
	log := fakeNotifySend(t)
	putLive(t, testStore(dir), watchConv("A1", conv.StateWaiting), true)
	if err := testStore(dir).Put(watchConv("B1", conv.StateDone)); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "agent", "watch", "--once")
	if c := notifyCalls(t, log); len(c) != 0 {
		t.Fatalf("first run notified: %q", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/agents/notify.json")); err != nil {
		t.Fatalf("ledger not written: %v", err)
	}
}

func TestWatchNotifiesWaitingDoneFailed(t *testing.T) {
	dir := hostTestEnv(t)
	log := fakeNotifySend(t)
	for _, id := range []string{"A1", "B1", "C1", "D1"} {
		putLive(t, testStore(dir), watchConv(id, conv.StateWorking), true)
	}
	mustRun(t, "", "agent", "watch", "--once")
	setState(t, dir, "A1", conv.StateWaiting)
	setState(t, dir, "B1", conv.StateDone)
	setState(t, dir, "C1", conv.StateFailed)
	setState(t, dir, "D1", conv.StateIdle)
	out := mustRun(t, "", "agent", "watch", "--once")
	calls := notifyCalls(t, log)
	if len(calls) != 3 {
		t.Fatalf("want 3 notifications, got %q\n%s", calls, out)
	}
	all := strings.Join(calls, "\n")
	for _, want := range []string{"name A1 is waiting for you", "Claude needs your permission", "cairn agent open A1",
		"name B1 finished", "name C1 failed", "--urgency=critical", "--app-name=cairn"} {
		if !strings.Contains(all, want) {
			t.Errorf("notifications lack %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "D1") {
		t.Errorf("idle notified:\n%s", all)
	}
	mustRun(t, "", "agent", "watch", "--once")
	if n := len(notifyCalls(t, log)); n != 3 {
		t.Fatalf("repeat run notified again: %d calls", n)
	}
}

func TestWatchDeadLockCountsAsStopped(t *testing.T) {
	dir := hostTestEnv(t)
	log := fakeNotifySend(t)
	// No lock held: the tool is not running; a stale waiting record is a
	// leftover from a crash and must not notify.
	if err := testStore(dir).Put(watchConv("A1", conv.StateWorking)); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "agent", "watch", "--once")
	setState(t, dir, "A1", conv.StateWaiting)
	mustRun(t, "", "agent", "watch", "--once")
	if c := notifyCalls(t, log); len(c) != 0 {
		t.Fatalf("dead conversation notified: %q", c)
	}
}

func TestWatchDisabledByConfig(t *testing.T) {
	dir := hostTestEnv(t)
	log := fakeNotifySend(t)
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("[agents.notify]\nenabled = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	putLive(t, testStore(dir), watchConv("A1", conv.StateWorking), true)
	mustRun(t, "", "agent", "watch", "--once")
	setState(t, dir, "A1", conv.StateWaiting)
	out := mustRun(t, "", "agent", "watch", "--once")
	if c := notifyCalls(t, log); len(c) != 0 {
		t.Fatalf("disabled but notified: %q", c)
	}
	if !strings.Contains(out, "agents.notify.enabled") {
		t.Fatalf("no note that notifications are off:\n%s", out)
	}
}

// TestWatchPushesToNotifyURL: with notify.url set, a transition is pushed
// there (labels only) even with the desktop notifications off, which then
// send nothing.
func TestWatchPushesToNotifyURL(t *testing.T) {
	dir := hostTestEnv(t)
	log := fakeNotifySend(t)
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, r.Header.Get("Title")+"|"+string(b))
	}))
	defer srv.Close()
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("[agents.notify]\nenabled = false\n\n[notify]\nurl = \""+srv.URL+"/topic\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	putLive(t, testStore(dir), watchConv("A1", conv.StateWorking), true)
	mustRun(t, "", "agent", "watch", "--once")
	setState(t, dir, "A1", conv.StateWaiting)
	out := mustRun(t, "", "agent", "watch", "--once")
	if len(bodies) != 1 || bodies[0] != "cairn: name A1 is waiting for you|demo\ncairn agent open A1" {
		t.Fatalf("pushes %q\n%s", bodies, out)
	}
	if c := notifyCalls(t, log); len(c) != 0 {
		t.Fatalf("desktop off but notified: %q", c)
	}
}

// TestWatchNoticeURL: with ui.web.origin set the push carries the link
// that opens the conversation in the web app (the Click header); without
// it, none.
func TestWatchNoticeURL(t *testing.T) {
	for _, c := range []struct{ origin, want string }{
		{"https://box.tail1.ts.net", "https://box.tail1.ts.net/#/c/A1"},
		{"", ""},
	} {
		dir := hostTestEnv(t)
		fakeNotifySend(t)
		var clicks []string
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { clicks = append(clicks, r.Header.Get("Click")) }))
		cfg := "[agents.notify]\nenabled = false\n\n[notify]\nurl = \"" + srv.URL + "/topic\"\n"
		if c.origin != "" {
			cfg += "\n[ui.web]\norigin = \"" + c.origin + "\"\n"
		}
		writeUserConfig(t, dir, cfg)
		putLive(t, testStore(dir), watchConv("A1", conv.StateWorking), true)
		mustRun(t, "", "agent", "watch", "--once")
		setState(t, dir, "A1", conv.StateWaiting)
		out := mustRun(t, "", "agent", "watch", "--once")
		srv.Close()
		if len(clicks) != 1 || clicks[0] != c.want {
			t.Errorf("origin %q: Click %q, want %q\n%s", c.origin, clicks, c.want, out)
		}
	}
}

func TestWatchSingleInstance(t *testing.T) {
	dir := hostTestEnv(t)
	fakeNotifySend(t)
	unlock, err := lockWatch(filepath.Join(dir, "state/cairn"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	out, err := runHost(t, "", "agent", "watch", "--once")
	if err == nil || !strings.Contains(err.Error()+out, "already running") {
		t.Fatalf("second watcher ran: %v\n%s", err, out)
	}
}

func TestWatchNoNotifySend(t *testing.T) {
	dir := hostTestEnv(t)
	// TestMain makes notify-send not found.
	putLive(t, testStore(dir), watchConv("A1", conv.StateWorking), true)
	mustRun(t, "", "agent", "watch", "--once")
	setState(t, dir, "A1", conv.StateWaiting)
	out := mustRun(t, "", "agent", "watch", "--once")
	if !strings.Contains(out, "notify-send") {
		t.Fatalf("missing notify-send not reported:\n%s", out)
	}
}

func TestWatchInstallUninstall(t *testing.T) {
	dir, r := svcEnv(t)
	r.Responses["systemctl --user is-enabled cairn-agents-watch.service"] = execx.Response{Out: []byte("disabled\n")}
	r.Responses["systemctl --user enable cairn-agents-watch.service"] = execx.Response{}
	r.Responses["systemctl --user disable cairn-agents-watch.service"] = execx.Response{}
	unit := filepath.Join(dir, "config/systemd/user/cairn-agents-watch.service")
	out := mustRun(t, "", "agent", "watch", "install", "--yes")
	b, err := os.ReadFile(unit)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(string(b), "ExecStart="+filepath.Join(dir, "bin/cairn")+" agents watch\n") {
		t.Fatalf("unit:\n%s", b)
	}
	enabled := false
	for _, c := range r.Calls {
		j := strings.Join(c, " ")
		if strings.Contains(j, " start") || strings.Contains(j, "--now") {
			t.Fatalf("install started something: %q", j)
		}
		enabled = enabled || j == "systemctl --user enable cairn-agents-watch.service"
	}
	if !enabled || !strings.Contains(out, "systemctl --user start cairn-agents-watch.service") {
		t.Fatalf("enabled %v\n%s", enabled, out)
	}
	// The tmux service's inventory is not involved.
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/workspace/managed.json")); err == nil {
		t.Fatal("watch install wrote the tmux service inventory")
	}
	mustRun(t, "", "agent", "watch", "uninstall", "--yes")
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Fatalf("unit left after uninstall: %v", err)
	}
}

func TestWatchInstallDeclined(t *testing.T) {
	dir, r := svcEnv(t)
	r.Responses["systemctl --user is-enabled cairn-agents-watch.service"] = execx.Response{Out: []byte("disabled\n")}
	out := mustRun(t, "n\n", "agent", "watch", "install")
	if _, err := os.Stat(filepath.Join(dir, "config/systemd/user/cairn-agents-watch.service")); err == nil {
		t.Error("unit written despite decline")
	}
	if !strings.Contains(out, "aborted, nothing changed") || strings.Contains(out, "enabled:") {
		t.Errorf("a declined install must say it aborted, not that it is enabled:\n%s", out)
	}
}

func TestJumpSelectsPane(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "up")
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "one")
	c := onlyConv(t, dir)
	mustRun(t, "", "agent", "open", "one")
	p := fd.pane(c.Pane)
	if p == nil || !fd.called("SelectPane "+p.id) || !fd.called("exec tmux attach-session") {
		t.Fatalf("calls %v", fd.calls)
	}
}

func TestJumpNextWaiting(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "up")
	out, err := runHost(t, "", "agent", "open")
	if err == nil || !strings.Contains(err.Error(), "no conversation is waiting") {
		t.Fatalf("nothing waiting: %v\n%s", err, out)
	}
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "old")
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "new")
	cs, err := testStore(dir).List(conv.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]conv.Conversation{}
	for i, c := range cs {
		at := time.Now().UTC().Add(time.Duration(i-5) * time.Minute)
		if c.Name == "new" {
			at = time.Now().UTC()
		}
		if _, err := testStore(dir).Update(c.ID, func(r *conv.Conversation) error {
			r.State, r.LastActivityAt = conv.StateWaiting, at
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		rel, err := testStore(dir).AcquireLock(c.Tool, "cairn-"+c.ID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(rel)
		byName[c.Name] = c
	}
	mustRun(t, "", "agent", "open")
	want := fd.pane(byName["old"].Pane)
	if want == nil || !fd.called("SelectPane "+want.id) {
		t.Fatalf("did not jump to the one waiting longest: %v", fd.calls)
	}
}

func TestJumpUnbound(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	if err := testStore(dir).Put(watchConv("A1", conv.StateStopped)); err != nil {
		t.Fatal(err)
	}
	_, err := runHost(t, "", "agents", "jump", "A1") // the old jump never opens a pane
	if err == nil || !strings.Contains(err.Error(), "cairn agent open") {
		t.Fatalf("unbound: %v", err)
	}
}

func writeUserConfig(t *testing.T, dir, text string) {
	t.Helper()
	p := filepath.Join(dir, "config/cairn/cairn.toml")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Review 3: a configuration that does not load or is invalid never turns
// notifications on: the watcher keeps the last good one, else stays off.
func TestWatchBadConfigFailsClosed(t *testing.T) {
	dir := hostTestEnv(t)
	log := fakeNotifySend(t)
	putLive(t, testStore(dir), watchConv("A1", conv.StateWorking), true)
	writeUserConfig(t, dir, "[agents.notify]\nmax_per_minute = -1\n")
	out := mustRun(t, "", "agent", "watch", "--once")
	setState(t, dir, "A1", conv.StateWaiting)
	out += mustRun(t, "", "agent", "watch", "--once")
	if c := notifyCalls(t, log); len(c) != 0 {
		t.Fatalf("invalid config notified: %q", c)
	}
	if !strings.Contains(out, "max_per_minute") {
		t.Fatalf("invalid config not reported:\n%s", out)
	}

	// Within one watcher: off, then the file breaks: it stays off.
	var buf strings.Builder
	w := &watcher{dirs: testDirs(t), store: testStore(dir), out: &buf}
	writeUserConfig(t, dir, "[agents.notify]\nenabled = false\n")
	if c := w.config(); c.Enabled {
		t.Fatalf("enabled = false read as %+v", c)
	}
	writeUserConfig(t, dir, "[agents.notify\nenabled = tru")
	if c := w.config(); c.Enabled {
		t.Fatalf("a broken config re-enabled notifications: %+v", c)
	}
	// On, then broken: the last good config (on) is kept.
	writeUserConfig(t, dir, "")
	if c := w.config(); !c.Enabled || c.MaxPerMinute != 6 {
		t.Fatalf("defaults %+v", c)
	}
	writeUserConfig(t, dir, "[agents.notify]\nmax_per_minute = 0\n")
	if c := w.config(); !c.Enabled || c.MaxPerMinute != 6 {
		t.Fatalf("invalid config replaced the last good one: %+v", c)
	}
}
