//go:build e2e

package e2e

import (
	"bufio"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/view/viewtest"
	"github.com/mrqwer/cairn/internal/xdg"
)

// RSS budgets of spec §9 with 2× slack, on the reference data set.
const (
	tuiRSSBudgetKiB = 2 * 40 << 10
	webRSSBudgetKiB = 2 * 50 << 10
)

// vmRSS is the resident set of pid in KiB (/proc/<pid>/status VmRSS).
func vmRSS(t *testing.T, pid int) int {
	t.Helper()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "VmRSS:" {
			n, err := strconv.Atoi(f[1])
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	t.Fatalf("no VmRSS for %d", pid)
	return 0
}

// populate fills e's home with the reference data set.
func (e *env) populate() {
	e.t.Helper()
	env := map[string]string{}
	for _, kv := range e.environ() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	dirs, err := xdg.Resolve(func(k string) string { return env[k] })
	if err != nil {
		e.t.Fatal(err)
	}
	viewtest.Populate(e.t, dirs, viewtest.Reference)
}

// TestUIWebRSS: the resident memory of cairn ui (in a pane of the private
// tmux server) and of an idle cairn web, on the reference data set. The
// numbers are always logged; the budgets are checked with CAIRN_PERF=1.
func TestUIWebRSS(t *testing.T) {
	perf := os.Getenv("CAIRN_PERF") == "1"
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	e.populate()

	e.tmux("new-session", "-d", "-s", "ui", "-x", "120", "-y", "40")
	e.tmux("send-keys", "-t", "ui", "TERM=xterm-256color "+binPath+" ui", "Enter")
	e.waitPane("the TUI with the reference data", []string{"project-00"})
	pid := e.uiPID()
	e.tmux("send-keys", "-t", "ui", "g", "k") // Knowledge: 2 000 notes
	e.waitPane("the Knowledge screen", []string{"Note about part"})
	time.Sleep(time.Second)
	rss := vmRSS(t, pid)
	t.Logf("PERF cairn ui RSS %d KiB (budget %d KiB)", rss, tuiRSSBudgetKiB)
	if perf && rss > tuiRSSBudgetKiB {
		t.Errorf("cairn ui RSS %d KiB, budget %d KiB", rss, tuiRSSBudgetKiB)
	}
	e.tmux("send-keys", "-t", "ui", "C-c")
	gone := func(pid string) func() bool {
		return func() bool {
			_, err := os.Stat("/proc/" + pid)
			return os.IsNotExist(err)
		}
	}
	waitFor(t, "cairn ui to exit", gone(strconv.Itoa(pid)))
	// The pane's shell writes its history into the temp home when it
	// ends: end it now, not while the home is removed.
	shell := strings.TrimSpace(e.tmux("display", "-p", "-t", "ui", "#{pane_pid}"))
	e.tmux("kill-session", "-t", "ui")
	waitFor(t, "the pane's shell to exit", gone(shell))

	srv := exec.Command(binPath, "web", "--no-open", "--port", "0")
	srv.Env, srv.Dir = e.environ(), e.home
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
	lines := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		lines <- strings.TrimSpace(line)
		_, _ = io.Copy(io.Discard, stdout)
	}()
	var printed string
	select {
	case printed = <-lines:
	case <-time.After(30 * time.Second):
		t.Fatal("cairn web printed no URL")
	}
	printed = tokenURL(t, e.environ(), e.home, printed)
	u, err := url.Parse(printed)
	if err != nil {
		t.Fatal(err)
	}
	// Serve each screen once, then stay idle with no client.
	for _, p := range []string{"/workspaces", "/tasks", "/knowledge", "/config", "/history", "/settings"} {
		req, err := http.NewRequest(http.MethodGet, "http://"+u.Host+p, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+u.Query().Get("t"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", p, resp.StatusCode)
		}
	}
	time.Sleep(2 * time.Second)
	rss = vmRSS(t, srv.Process.Pid)
	t.Logf("PERF cairn web idle RSS %d KiB (budget %d KiB)", rss, webRSSBudgetKiB)
	if perf && rss > webRSSBudgetKiB {
		t.Errorf("cairn web idle RSS %d KiB, budget %d KiB", rss, webRSSBudgetKiB)
	}
	assertDefaultUntouched(t, before, hadDefault)
}
