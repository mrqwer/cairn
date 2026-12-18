package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/doctor"
	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// launchdEnv is svcEnv as on macOS: services are launch agents in
// $HOME/Library/LaunchAgents and launchctl is a fake that answers
// everything; systemctl must never run.
func launchdEnv(t *testing.T) (string, *execx.FakeRunner) {
	t.Helper()
	dir, r := svcEnv(t)
	old := serviceOS
	t.Cleanup(func() { serviceOS = old })
	serviceOS = "darwin"
	r.Responses = map[string]execx.Response{}
	dom := "gui/" + strconv.Itoa(os.Getuid())
	notLoaded := execx.Response{Err: errors.New("exit status 113")}
	r.Responses["launchctl print-disabled "+dom] = execx.Response{Out: []byte("disabled services = {\n}\n")}
	for _, l := range []string{workspace.LaunchdTmux, workspace.LaunchdUp, workspace.LaunchdWeb} {
		r.Responses["launchctl print "+dom+"/"+l] = notLoaded
		r.Responses["launchctl bootout "+dom+"/"+l] = notLoaded
	}
	r.Responses["launchctl bootstrap "+dom+" "+filepath.Join(dir, "Library/LaunchAgents", workspace.PlistName(workspace.LaunchdWeb))] = execx.Response{}
	return dir, r
}

func noSystemctl(t *testing.T, r *execx.FakeRunner) {
	t.Helper()
	for _, c := range r.Calls {
		if c[0] == "systemctl" || c[0] == "tmux" {
			t.Errorf("ran %v on macOS", c)
		}
	}
}

func TestLaunchdTmuxServiceInstallStatusUninstall(t *testing.T) {
	dir, r := launchdEnv(t)
	agents := filepath.Join(dir, "Library/LaunchAgents")
	out, err := runHost(t, "", "system", "tmux", "service", "install", "--yes", "--socket", "work")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	for _, l := range []string{workspace.LaunchdTmux, workspace.LaunchdUp} {
		b, err := os.ReadFile(filepath.Join(agents, workspace.PlistName(l)))
		if err != nil || !strings.Contains(string(b), "<string>"+l+"</string>") || !strings.Contains(string(b), "tmux -L work") {
			t.Fatalf("%s: %v\n%s", l, err, b)
		}
	}
	if len(r.Calls) != 0 {
		t.Errorf("install loads nothing now (launchd runs the agents at login): %v", r.Calls)
	}
	if _, err := os.Stat(filepath.Join(dir, "config/systemd")); err == nil {
		t.Error("systemd units written on macOS")
	}
	// A second install for another socket asks before replacing.
	if out, err := runHost(t, "", "system", "tmux", "service", "install", "--yes"); err == nil || !strings.Contains(err.Error(), "socket work") {
		t.Fatalf("socket change without --force: %v\n%s", err, out)
	}
	out, err = runHost(t, "", "system", "tmux", "service", "status")
	if err != nil || !strings.Contains(out, workspace.LaunchdTmux) || !strings.Contains(out, "enabled: enabled") || !strings.Contains(out, "active: inactive") {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if out, err = runHost(t, "", "system", "tmux", "service", "uninstall", "--yes"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	for _, l := range []string{workspace.LaunchdTmux, workspace.LaunchdUp} {
		if _, err := os.Stat(filepath.Join(agents, workspace.PlistName(l))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left: %v", l, err)
		}
		if !called(r, strings.Join(workspace.LaunchctlBootout(os.Getuid(), l), " ")) {
			t.Errorf("%s not unloaded: %v", l, r.Calls)
		}
	}
	noSystemctl(t, r)
}

func TestLaunchdWebServiceInstallStatusUninstall(t *testing.T) {
	dir, r := launchdEnv(t)
	plist := filepath.Join(dir, "Library/LaunchAgents", workspace.PlistName(workspace.LaunchdWeb))
	out, err := runHost(t, "", "web", "service", "install", "--yes")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	b, err := os.ReadFile(plist)
	if err != nil || !strings.Contains(string(b), "<string>--keep-token</string>") || !strings.Contains(string(b), "<string>7878</string>") {
		t.Fatalf("plist: %v\n%s", err, b)
	}
	bootstrap := strings.Join(workspace.LaunchctlBootstrap(os.Getuid(), plist), " ")
	if !called(r, bootstrap) || !strings.Contains(out, "127.0.0.1:7878") {
		t.Fatalf("not loaded: %v\n%s", r.Calls, out)
	}
	dom := "gui/" + strconv.Itoa(os.Getuid())
	printKey := "launchctl print " + dom + "/" + workspace.LaunchdWeb
	count := func(line string) int {
		n := 0
		for _, c := range r.Calls {
			if strings.Join(c, " ") == line {
				n++
			}
		}
		return n
	}
	// Unchanged and loaded: nothing is reloaded.
	r.Responses[printKey] = execx.Response{Out: []byte("\tstate = running\n")}
	if out, err := runHost(t, "", "web", "service", "install", "--yes"); err != nil || count(bootstrap) != 1 {
		t.Fatalf("reinstall unchanged: %v %v\n%s", err, r.Calls, out)
	}
	if out, err := runHost(t, "", "web", "service", "status", "--json"); err != nil || !strings.Contains(out, `"active": "active"`) || !strings.Contains(out, workspace.LaunchdWeb) {
		t.Fatalf("status: %v\n%s", err, out)
	}
	// Unchanged but not loaded (a failed load, a manual bootout): loaded.
	r.Responses[printKey] = execx.Response{Err: errors.New("exit status 113")}
	if out, err := runHost(t, "", "web", "service", "install", "--yes"); err != nil || count(bootstrap) != 2 || !strings.Contains(out, "it was not loaded") {
		t.Fatalf("reload of an unloaded agent: %v %v\n%s", err, r.Calls, out)
	}
	// Error 5 (the old job still going away) is retried, then reported
	// with the command to run by hand.
	oldDelay := launchctlRetryDelay
	t.Cleanup(func() { launchctlRetryDelay = oldDelay })
	launchctlRetryDelay = time.Millisecond
	r.Responses[bootstrap] = execx.Response{Out: []byte("Bootstrap failed: 5: Input/output error\n"), Err: errors.New("exit status 5")}
	writeFile(t, filepath.Join(dir, "config/cairn/cairn.toml"), "[ui.web]\nport = 9001\n")
	_, err = runHost(t, "", "web", "service", "install", "--yes")
	if err == nil || !strings.Contains(err.Error(), "load it by hand: "+bootstrap) || count(bootstrap) != 2+launchctlTries {
		t.Fatalf("failed bootstrap: %v (%d tries)", err, count(bootstrap)-2)
	}
	// Another error is not retried.
	r.Responses[bootstrap] = execx.Response{Err: errors.New("exit status 1")}
	before := count(bootstrap)
	if _, err := runHost(t, "", "web", "service", "install", "--yes"); err == nil || count(bootstrap) != before+1 {
		t.Fatalf("exit 1 retried: %v %d", err, count(bootstrap)-before)
	}
	if out, err = runHost(t, "", "web", "service", "uninstall", "--yes"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(plist); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("plist left: %v", err)
	}
	if r.Calls[len(r.Calls)-1][1] != "bootout" {
		t.Errorf("uninstall does not unload last: %v", r.Calls)
	}
	noSystemctl(t, r)
}

// TestDoctorWebServicePathLaunchd: on macOS the check reads the web launch
// agent's EnvironmentVariables PATH.
func TestDoctorWebServicePathLaunchd(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	old := serviceOS
	t.Cleanup(func() { serviceOS = old })
	serviceOS = "darwin"
	bin := filepath.Join(dir, "shellbin")
	writePriv(t, filepath.Join(bin, "claude"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	e, err := loadAgents()
	if err != nil {
		t.Fatal(err)
	}
	run := func() doctor.Result { return webPathCheck(e).Run(context.Background()) }
	if r := run(); r.Status != doctor.OK || !strings.Contains(r.Evidence, "no "+workspace.LaunchdWeb) {
		t.Fatalf("%+v", r)
	}
	plist := filepath.Join(workspace.LaunchAgentsDir(dir), workspace.PlistName(workspace.LaunchdWeb))
	acts := workspace.LaunchdWebActions("/usr/local/bin/cairn", "", workspace.LaunchAgentsDir(dir), 7878, "")
	writePriv(t, plist, string(acts[0].Content))
	if r := run(); r.Status != doctor.Warn || !strings.Contains(r.Evidence, "found on launchd's") {
		t.Fatalf("%+v", r)
	}
	acts = workspace.LaunchdWebActions("/usr/local/bin/cairn", "", workspace.LaunchAgentsDir(dir), 7878, bin)
	writePriv(t, plist, string(acts[0].Content))
	if r := run(); r.Status != doctor.OK {
		t.Fatalf("%+v", r)
	}
}

// TestTmuxSyncEnvMacOS: pbcopy needs no display variables, so nothing is
// read from systemd or set in the server.
func TestTmuxSyncEnvMacOS(t *testing.T) {
	_, fd := wsTestEnv(t)
	old, oldEnv := serviceOS, sessionEnvRunner
	t.Cleanup(func() { serviceOS, sessionEnvRunner = old, oldEnv })
	serviceOS = "darwin"
	fake := &execx.FakeRunner{}
	sessionEnvRunner = fake
	out := mustRun(t, "", "system", "tmux", "sync-env")
	if fd.called("SetEnvironment WAYLAND_DISPLAY wayland-test") || len(fake.Calls) != 0 || !strings.Contains(out, "pbcopy") {
		t.Fatalf("calls %v %v\n%s", fd.calls, fake.Calls, out)
	}
}

// TestWatchNotifiesMacOS: on macOS the watcher shows notifications through
// osascript (terminal-notifier is not installed here), the text as script
// arguments.
func TestWatchNotifiesMacOS(t *testing.T) {
	dir := hostTestEnv(t)
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "osascript")
	log := bin + ".log"
	script := "#!/bin/sh\nprintf '%s|' \"$@\" | tr '\\n' '~' >> '" + log + "'\necho >> '" + log + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	oldLook, oldOS := notifyLookPath, notifyOS
	t.Cleanup(func() { notifyLookPath, notifyOS = oldLook, oldOS })
	notifyOS = "darwin"
	var looked []string
	notifyLookPath = func(name string) (string, error) {
		looked = append(looked, name)
		if name == "osascript" {
			return bin, nil
		}
		return "", errors.New("not found")
	}
	putLive(t, testStore(dir), watchConv("A1", conv.StateWorking), true)
	mustRun(t, "", "agent", "watch", "--once")
	setState(t, dir, "A1", conv.StateDone)
	out := mustRun(t, "", "agent", "watch", "--once")
	calls := notifyCalls(t, log)
	want := "-e|on run argv|-e|display notification (item 2 of argv) with title (item 1 of argv)|-e|end run|cairn: name A1 finished|demo~cairn agent open A1|"
	if len(calls) != 1 || calls[0] != want || strings.Join(looked, " ") != "terminal-notifier osascript" {
		t.Fatalf("calls %q looked %q\n%s", calls, looked, out)
	}
}

// TestLsofOpenBy: without /proc the purge's in-use check asks lsof, which
// prints the pids holding the file; this process does not count.
func TestLsofOpenBy(t *testing.T) {
	oldFS, oldRun := openByProcFS, lsofRunner
	t.Cleanup(func() { openByProcFS, lsofRunner = oldFS, oldRun })
	openByProcFS = false
	p := filepath.Join(t.TempDir(), "t.jsonl")
	writeFile(t, p, "x")
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	key := "lsof -t -- " + real
	self := strconv.Itoa(os.Getpid())
	r := &execx.FakeRunner{Responses: map[string]execx.Response{key: {Out: []byte(self + "\n4242\n")}}}
	lsofRunner = r
	if got := procOpenBy(p); got != 4242 {
		t.Fatalf("procOpenBy = %d (%v)", got, r.Calls)
	}
	r.Responses[key] = execx.Response{Err: errors.New("exit status 1")}
	if got := procOpenBy(p); got != 0 {
		t.Fatalf("none open: %d", got)
	}
	// The real lsof, where installed (macOS has it), sees a file this
	// process holds as nobody else's.
	if _, err := exec.LookPath("lsof"); err == nil {
		lsofRunner = execx.OSRunner{}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if got := procOpenBy(p); got != 0 {
			t.Fatalf("real lsof: own open file reported as process %d", got)
		}
	}
}

// TestWatchInstallRefusedOnMacOS: the watch unit is systemd-only; macOS
// gets a line saying what to do instead and nothing is written or run.
func TestWatchInstallRefusedOnMacOS(t *testing.T) {
	dir, r := launchdEnv(t)
	_, err := runHost(t, "", "agent", "watch", "install", "--yes")
	if err == nil || !strings.Contains(err.Error(), "cairn agent watch in a tmux window") || len(r.Calls) != 0 {
		t.Fatalf("%v %v", err, r.Calls)
	}
	if _, err := os.Stat(filepath.Join(dir, "config/systemd")); err == nil {
		t.Error("unit written")
	}
}
