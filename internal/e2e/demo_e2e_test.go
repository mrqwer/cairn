//go:build e2e

package e2e

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// demoEnv is the environment of a person running cairn system demo from
// inside their own tmux, with cairn variables of their own set: the demo
// must ignore all of it.
func demoEnv(home string) []string {
	return []string{
		"PATH=" + fakeBin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"XDG_RUNTIME_DIR=" + filepath.Join(home, "run"),
		"TMUX_TMPDIR=" + sockDir,
		"TMUX=" + filepath.Join(sockDir, "not-yours") + ",1,0",
		"CAIRN_TMUX_SOCKET=" + sock,
		"CAIRN_UI_WEB_PORT=1",
		"CLAUDE_CONFIG_DIR=" + filepath.Join(home, "claude-real"),
		"TERM=xterm-256color",
	}
}

// startTestDemo builds a demo in a new directory below the test's temp
// dir and returns the directory; the demo is removed at the end.
func startTestDemo(t *testing.T, caller string) string {
	t.Helper()
	needTmux(t)
	dir := filepath.Join(t.TempDir(), "demo")
	out, errOut, err := runWith(t, demoEnv(caller), caller, "system", "demo", "--no-attach", "--dir", dir)
	if err != nil {
		t.Fatalf("system demo: %v\n%s%s", err, out, errOut)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(dir); err == nil {
			_, _, _ = runWith(t, demoEnv(caller), caller, "system", "demo", "--clean", dir)
		}
	})
	for _, w := range []string{"150 made-up conversations (claude 120 · codex 30) in 6 repos", dir + "/in-demo cairn web", "--clean " + dir} {
		if !strings.Contains(out, w) {
			t.Fatalf("output lacks %q:\n%s", w, out)
		}
	}
	return dir
}

// demoLeft are the processes of the demo in dir still running (command
// line, working directory or HOME in it), read from /proc; the pids of
// spare (decoys a test started) are left out.
func demoLeft(t *testing.T, dir string, spare ...int) []string {
	t.Helper()
	es, err := os.ReadDir("/proc")
	if err != nil {
		t.Skipf("no /proc: %v", err)
	}
	var left []string
	for _, e := range es {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || slices.Contains(spare, pid) {
			continue
		}
		base := filepath.Join("/proc", e.Name())
		cmdline, _ := os.ReadFile(filepath.Join(base, "cmdline"))
		env, _ := os.ReadFile(filepath.Join(base, "environ"))
		cwd, _ := os.Readlink(filepath.Join(base, "cwd"))
		if strings.Contains(string(cmdline), dir+"/") || strings.Contains("\x00"+string(env), "\x00HOME="+dir+"/home\x00") ||
			cwd == dir || strings.HasPrefix(cwd, dir+"/") {
			left = append(left, e.Name()+" "+strings.ReplaceAll(string(cmdline), "\x00", " "))
		}
	}
	return left
}

// assertDemoGone fails when the demo dir or any process of it is left, now
// or a second later (spare: decoys that must stay).
func assertDemoGone(t *testing.T, dir string, spare ...int) {
	t.Helper()
	for range 2 {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("the demo dir is still there: %v", err)
		}
		if left := demoLeft(t, dir, spare...); len(left) > 0 {
			t.Fatalf("demo processes outlived the demo:\n%s", strings.Join(left, "\n"))
		}
		time.Sleep(time.Second)
	}
}

// inDemo runs argv inside the demo.
func inDemo(t *testing.T, dir string, argv ...string) string {
	t.Helper()
	c := exec.Command(filepath.Join(dir, "in-demo"), argv...)
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "TMUX=bogus", "CAIRN_TMUX_SOCKET=" + sock}
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("in-demo %v: %v\n%s", argv, err, out)
	}
	return string(out)
}

// TestSystemDemo: spec v3 §9.4. The demo builds 150 made-up conversations
// in 6 repositories with two claude accounts on a tmux server of its own,
// shows a permission prompt in Needs you that y approves, ignores the
// caller's tmux and cairn variables, writes nothing in the caller's home
// beyond the upgrade stamp, and --clean removes it (and nothing it did not
// make).
func TestSystemDemo(t *testing.T) {
	before, hadDefault := defaultSessions()
	caller := t.TempDir()
	dir := startTestDemo(t, caller)

	ids := strings.Fields(inDemo(t, dir, "cairn", "agent", "ls", "--ids", "--all"))
	if len(ids) < 150 {
		t.Fatalf("%d words in agent ls --ids", len(ids))
	}
	if out := inDemo(t, dir, "cairn", "account", "ls"); !strings.Contains(out, "work") {
		t.Fatalf("accounts:\n%s", out)
	}
	sessions := inDemo(t, dir, "tmux", "-L", "demo", "list-sessions", "-F", "#{session_name}")
	for _, s := range []string{"api", "web", "cairn"} {
		if !strings.Contains(sessions, s+"\n") {
			t.Fatalf("sessions:\n%s", sessions)
		}
	}
	pane := func() string { return inDemo(t, dir, "tmux", "-L", "demo", "capture-pane", "-p", "-t", "cairn") }
	waitFor(t, "Needs you with the prompt", func() bool {
		p := pane()
		return strings.Contains(p, "Needs you (1)") && strings.Contains(p, "rm -rf build") && strings.Contains(p, "Working (1)")
	})
	inDemo(t, dir, "tmux", "-L", "demo", "send-keys", "-t", "cairn", "y")
	time.Sleep(500 * time.Millisecond)
	inDemo(t, dir, "tmux", "-L", "demo", "send-keys", "-t", "cairn", "Y")
	waitFor(t, "the approval", func() bool { return !strings.Contains(pane(), "rm -rf build") })

	// Nothing of the caller: their home holds only the stamp, their tmux
	// server (the private default of this test) has no session.
	var written []string
	_ = filepath.Walk(caller, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			written = append(written, strings.TrimPrefix(p, caller+"/"))
		}
		return nil
	})
	if len(written) > 1 || len(written) == 1 && written[0] != "state/cairn/modules-baseline.json" {
		t.Fatalf("the demo wrote in the caller's home: %v", written)
	}
	if out, err := exec.Command("tmux", "-L", sock, "list-sessions").CombinedOutput(); err == nil {
		t.Fatalf("the caller's tmux server got sessions:\n%s", out)
	}

	// --clean refuses a directory the demo did not make, and a link to a
	// demo.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, errOut, err := runWith(t, demoEnv(caller), caller, "system", "demo", "--clean", link); err == nil || !strings.Contains(errOut, "no cairn demo") {
		t.Fatalf("--clean of a link: %v %s", err, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "in-demo")); err != nil {
		t.Fatalf("--clean of a link removed the demo: %v", err)
	}
	other := t.TempDir()
	if _, errOut, err := runWith(t, demoEnv(caller), caller, "system", "demo", "--clean", other); err == nil || !strings.Contains(errOut, "no cairn demo") {
		t.Fatalf("--clean of another dir: %v %s", err, errOut)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
	// Not the demo's, so --clean leaves them running: a command line that
	// only names a demo path (also inside a longer one), a viewer of a
	// demo file, a process whose working directory is in the demo.
	readme := filepath.Join(dir, "home", "code", "README")
	decoys := []*exec.Cmd{
		exec.Command("sh", "-c", "sleep 300; :", "decoy", dir+"/home/code/x"),
		exec.Command("sh", "-c", "sleep 300; :", "decoy", "/elsewhere"+dir+"/file"),
		exec.Command("tail", "-f", readme),
		exec.Command("sleep", "301"),
	}
	decoys[3].Dir = filepath.Join(dir, "home")
	var spare []int
	gone := make([]chan struct{}, len(decoys))
	for i, d := range decoys {
		d.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + caller}
		d.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // its sleep goes with it
		if err := d.Start(); err != nil {
			t.Fatal(err)
		}
		spare = append(spare, d.Process.Pid)
		gone[i] = make(chan struct{})
		go func(i int) { _ = decoys[i].Wait(); close(gone[i]) }(i)
		t.Cleanup(func() { _ = syscall.Kill(-d.Process.Pid, syscall.SIGKILL); <-gone[i] })
	}
	// --clean, run by a shell whose working directory is in the demo and
	// given a relative path, stops the demo's tmux server, spares that
	// shell and the decoys.
	pid, err := strconv.Atoi(strings.TrimSpace(inDemo(t, dir, "tmux", "-L", "demo", "display-message", "-p", "#{pid}")))
	if err != nil {
		t.Fatal(err)
	}
	sh := exec.Command("sh", "-c", `cd "$1/home/code" && "$2" system demo --clean ../..; echo "survived $?"`, "sh", dir, binPath)
	sh.Env, sh.Dir = demoEnv(caller), caller
	if out, err := sh.CombinedOutput(); err != nil || !strings.Contains(string(out), "survived 0") {
		t.Fatalf("--clean from inside the demo: %v\n%s", err, out)
	}
	waitFor(t, "the demo's tmux server to exit", func() bool { return syscall.Kill(pid, 0) != nil })
	assertDemoGone(t, dir, spare...)
	for i, d := range decoys {
		select {
		case <-gone[i]:
			t.Fatalf("--clean killed a process that is not the demo's: %v", d.Args)
		default:
		}
	}
	assertDefaultUntouched(t, before, hadDefault)
}

// TestDemoShots renders the web app of the demo for the README
// (CAIRN_DEMO_SHOTS=<dir>; skipped otherwise): home on a laptop and on a
// phone. Only demo data shows: made-up repositories and conversations.
func TestDemoShots(t *testing.T) {
	out := os.Getenv("CAIRN_DEMO_SHOTS")
	if out == "" {
		t.Skip("CAIRN_DEMO_SHOTS not set")
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := startTestDemo(t, t.TempDir())
	srv := exec.Command(filepath.Join(dir, "in-demo"), "cairn", "web", "--no-open", "--port", "0")
	srv.Env = []string{"PATH=" + os.Getenv("PATH")}
	stdout, err := srv.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- srv.Wait() }()
	t.Cleanup(func() {
		_ = srv.Process.Signal(os.Interrupt)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
		}
	})
	if _, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	printed := strings.TrimSpace(inDemo(t, dir, "cairn", "web", "--url"))
	if u, err := url.Parse(printed); err != nil || u.Host == "" {
		t.Fatalf("printed %q", printed)
	}
	c := dialCDP(t, startChromium(t))
	c.call("Page.enable", nil)
	shot := func(name string, w, h int, mobile bool) {
		c.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": h, "deviceScaleFactor": 1, "mobile": mobile})
		time.Sleep(800 * time.Millisecond)
		var r struct {
			Data string `json:"data"`
		}
		_ = json.Unmarshal(c.call("Page.captureScreenshot", map[string]any{"format": "png"}), &r)
		b, err := base64.StdEncoding.DecodeString(r.Data)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, name+".png"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": 1280, "height": 800, "deviceScaleFactor": 1, "mobile": false})
	c.call("Page.navigate", map[string]any{"url": printed})
	c.waitEval("the app", `!!document.querySelector('.app') && !document.querySelector('.skel') && document.querySelectorAll('tbody tr').length > 0`)
	shot("demo-web-home", 1280, 800, false)
	shot("demo-web-phone", 390, 844, true)
}
