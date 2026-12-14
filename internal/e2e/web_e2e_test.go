//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Web e2e: the real binary serves a temp home over net/http, with no
// browser (--no-open). No tmux server is started: tmux, when installed,
// is only asked about the private socket, which has no server.

// webEnv is env without a tmux server.
func webEnv(t *testing.T) (*env, []string) {
	t.Helper()
	home := t.TempDir()
	for _, d := range []string{"run", "root"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e := &env{t: t, home: home, root: filepath.Join(home, "root")}
	return e, e.environ()
}

// run runs the binary with environ and returns stdout, stderr and the error.
// tokenURL checks that the line cairn web printed has no token, and
// returns the URL with it, from cairn web --url.
func tokenURL(t *testing.T, environ []string, dir, printed string) string {
	t.Helper()
	if strings.Contains(printed, "t=") || !strings.Contains(printed, "cairn web --url") {
		t.Fatalf("cairn web printed %q", printed)
	}
	out, errOut, err := runWith(t, environ, dir, "web", "--url")
	if err != nil {
		t.Fatalf("cairn web --url: %v\n%s", err, errOut)
	}
	return strings.TrimSpace(out)
}

func runWith(t *testing.T, environ []string, dir string, args ...string) (string, string, error) {
	t.Helper()
	c := exec.Command(binPath, args...)
	c.Env, c.Dir = environ, dir
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	done := make(chan error, 1)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		return out.String(), errb.String(), err
	case <-time.After(60 * time.Second):
		_ = c.Process.Kill()
		t.Fatalf("cairn %v timed out", args)
		return "", "", nil
	}
}

func TestWebReadOnlyFlow(t *testing.T) {
	e, environ := webEnv(t)
	if _, errOut, err := runWith(t, environ, e.home, "project", "add", "demo", "--root", e.root, "--template", "dev"); err != nil {
		t.Fatalf("project add: %v\n%s", err, errOut)
	}

	srv := exec.Command(binPath, "web", "--no-open", "--port", "0")
	srv.Env, srv.Dir = environ, e.home
	stdout, err := srv.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var srvErr bytes.Buffer
	srv.Stderr = &srvErr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- srv.Wait() }()
	t.Cleanup(func() {
		_ = srv.Process.Kill()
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
		t.Fatalf("cairn web printed no URL; stderr:\n%s", srvErr.String())
	}
	printed = tokenURL(t, environ, e.home, printed)
	u, err := url.Parse(printed)
	if err != nil || u.Scheme != "http" || u.Query().Get("t") == "" || !strings.HasPrefix(u.Host, "127.0.0.1:") {
		t.Fatalf("printed %q", printed)
	}
	base := "http://" + u.Host
	runtimeFile := filepath.Join(e.home, "run", "cairn", "web.json")
	if _, err := os.Stat(runtimeFile); err != nil {
		t.Fatalf("runtime file: %v", err)
	}

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       20 * time.Second,
	}
	// ?t= → 303 to a URL without the token, and the cookie.
	resp, err := client.Get(printed)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || strings.Contains(resp.Header.Get("Location"), "t=") {
		t.Fatalf("?t=: %d Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "cairn_"+u.Port() {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly {
		t.Fatalf("no HttpOnly cookie cairn_%s: %v", u.Port(), resp.Header.Values("Set-Cookie"))
	}
	get := func(path string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, b
	}

	// Without the cookie: 401.
	if resp, err := client.Get(base + "/workspaces"); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no cookie: %v %v", resp, err)
	}
	for _, screen := range []string{"workspaces", "tasks", "knowledge", "config", "host", "history", "doctor", "settings"} {
		resp, body := get("/" + screen)
		if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`id="main"`)) {
			t.Errorf("/%s: %d\n%s", screen, resp.StatusCode, body)
		}
	}
	if resp, body := get("/workspaces"); !bytes.Contains(body, []byte("demo")) {
		t.Errorf("/workspaces lacks the project: %d\n%s", resp.StatusCode, body)
	}

	// The API is the CLI's --json, byte for byte (status needs tmux on
	// PATH; the private socket has no server).
	if _, err := exec.LookPath("tmux"); err == nil {
		_, api := get("/api/v1/status")
		cli, errOut, err := runWith(t, environ, e.home, "status", "--json")
		if err != nil {
			t.Fatalf("status --json: %v\n%s", err, errOut)
		}
		if string(api) != cli {
			t.Fatalf("/api/v1/status differs from cairn status --json\napi:\n%s\ncli:\n%s", api, cli)
		}
	} else {
		t.Log("tmux not installed: status parity skipped")
	}

	// Live updates: a project added from the CLI is announced on /events.
	req, err := http.NewRequest(http.MethodGet, base+"/events?screen=workspaces", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	stream, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Body.Close() }()
	if stream.StatusCode != http.StatusOK || stream.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("/events: %d %q", stream.StatusCode, stream.Header.Get("Content-Type"))
	}
	events := make(chan string, 16)
	go func() {
		r := bufio.NewReader(stream.Body)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				close(events)
				return
			}
			events <- line
		}
	}()
	time.Sleep(1500 * time.Millisecond) // the poller's baseline
	if _, errOut, err := runWith(t, environ, e.home, "project", "add", "zeta", "--root", e.root, "--template", "dev"); err != nil {
		t.Fatalf("project add zeta: %v\n%s", err, errOut)
	}
	deadline := time.After(15 * time.Second)
	for seen := false; !seen; {
		select {
		case line, ok := <-events:
			if !ok {
				t.Fatal("/events ended")
			}
			if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"workspaces"`) {
				seen = true
			}
		case <-deadline:
			t.Fatal("no changed event for the new project")
		}
	}

	// A second cairn web prints the running address, cairn web --url the URL.
	for _, args := range [][]string{{"web", "--no-open"}, {"web", "--url"}} {
		out, errOut, err := runWith(t, environ, e.home, args...)
		addr, _, _ := strings.Cut(printed, "/?")
		ok := strings.TrimSpace(out) == printed
		if args[1] != "--url" {
			ok = strings.HasPrefix(out, addr+" ") && !strings.Contains(out, "t=") && strings.Contains(out, "cairn web --url")
		}
		if err != nil || !ok {
			t.Fatalf("cairn %v: %v %q, want %q\n%s", args, err, out, printed, errOut)
		}
	}

	// Ctrl-C: exit 0 with the open stream, and the runtime file is gone.
	if err := srv.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("cairn web after SIGINT: %v\n%s", err, srvErr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cairn web did not stop on SIGINT")
	}
	if _, err := os.Stat(runtimeFile); !os.IsNotExist(err) {
		t.Fatalf("runtime file after exit: %v", err)
	}
	if strings.Contains(srvErr.String(), u.Query().Get("t")) {
		t.Fatalf("the token reached stderr:\n%s", srvErr.String())
	}
}
