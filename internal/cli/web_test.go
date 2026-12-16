package cli

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/web"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// No test of this package ever finds a real xdg-open: tests that need the
// launcher point browserLookPath at a fake.
func init() {
	browserLookPath = func(string) (string, error) { return "", exec.ErrNotFound }
}

// webBuf is a buffer the serving command writes while the test reads.
type webBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *webBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *webBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// recordBrowser swaps openBrowser for a recorder; the result lists the
// URLs opened so far.
func recordBrowser(t *testing.T) func() []string {
	t.Helper()
	old := openBrowser
	t.Cleanup(func() { openBrowser = old })
	var mu sync.Mutex
	var urls []string
	openBrowser = func(u string) error {
		mu.Lock()
		defer mu.Unlock()
		urls = append(urls, u)
		return nil
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), urls...)
	}
}

// served is a cairn web running in the background.
type served struct {
	out, err *webBuf
	stop     func() error
	stopWait func(time.Duration) error // waits for the command to end on its own
	ri       web.RuntimeInfo
}

// serveWeb runs cairn web args until stop, and waits for its runtime file.
func serveWeb(t *testing.T, args ...string) *served {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := NewRootCmd()
	s := &served{out: &webBuf{}, err: &webBuf{}}
	cmd.SetOut(s.out)
	cmd.SetErr(s.err)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{"web"}, args...))
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()
	var once sync.Once
	var stopErr error
	s.stop = func() error {
		once.Do(func() {
			cancel()
			select {
			case stopErr = <-done:
			case <-time.After(10 * time.Second):
				stopErr = errors.New("cairn web did not stop")
			}
		})
		return stopErr
	}
	s.stopWait = func(d time.Duration) error {
		select {
		case err := <-done:
			once.Do(func() { stopErr = err })
			return err
		case <-time.After(d):
			return errors.New("cairn web did not end")
		}
	}
	t.Cleanup(func() { _ = s.stop() })
	d := webDirs(t)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("cairn web ended: %v\n%s%s", err, s.out, s.err)
		default:
		}
		if ri, ok, _ := web.ReadRuntime(d); ok && ri.PID == os.Getpid() && strings.Contains(s.out.String(), ri.Addr()+view.WebAddrHint) {
			s.ri = ri
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no runtime file\n%s%s", s.out, s.err)
	return nil
}

func webDirs(t *testing.T) xdg.Dirs {
	t.Helper()
	d, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRuntimeFile0600AndSecondInstancePrintsURL(t *testing.T) {
	dir, _ := wsTestEnv(t)
	urls := recordBrowser(t)
	s := serveWeb(t, "--no-open", "--port", "0")
	d := webDirs(t)
	if want := filepath.Join(dir, "run", "cairn", "web.json"); web.RuntimePath(d) != want {
		t.Fatalf("runtime path %q", web.RuntimePath(d))
	}
	fi, err := os.Stat(web.RuntimePath(d))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("runtime file %v %v", fi.Mode(), err)
	}
	if di, _ := os.Stat(d.Runtime); di.Mode().Perm() != 0o700 {
		t.Fatalf("runtime dir %v", di.Mode())
	}
	if s.out.String() != s.ri.Addr()+view.WebAddrHint+"\n" || strings.Contains(s.out.String(), s.ri.Token) ||
		!strings.HasPrefix(s.ri.URL(), "http://127.0.0.1:") || s.ri.Listen != "127.0.0.1" {
		t.Fatalf("printed %q, file %+v", s.out, s.ri)
	}
	if len(urls()) != 0 {
		t.Fatalf("--no-open opened %v", urls())
	}
	// The printed URL works: 303 and the cookie.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(s.ri.URL())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || len(resp.Cookies()) != 1 {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	// A second launch prints the running address and exits 0 without
	// serving or opening anything; --url prints the URL with the token.
	for _, args := range [][]string{{"web"}, {"web", "--no-open"}, {"web", "--port", strconv.Itoa(s.ri.Port)}, {"web", "--url"}} {
		out, errOut, err := runSplit(t, args...)
		want := s.ri.Addr() + view.WebAddrHint + "\n"
		if args[len(args)-1] == "--url" {
			want = s.ri.URL() + "\n"
		}
		if err != nil || out != want || errOut != "" {
			t.Fatalf("%v: %v %q %q", args, err, out, errOut)
		}
	}
	if len(urls()) != 0 {
		t.Fatalf("second launch opened %v", urls())
	}
	if ri, ok, _ := web.ReadRuntime(d); !ok || ri != s.ri {
		t.Fatalf("runtime file changed: %+v", ri)
	}
	// Ctrl-C: shut down, file removed, port closed.
	if err := s.stop(); err != nil {
		t.Fatalf("stop: %v\n%s", err, s.err)
	}
	if _, err := os.Stat(web.RuntimePath(d)); !os.IsNotExist(err) {
		t.Fatalf("runtime file left: %v", err)
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(s.ri.Port), time.Second); err == nil {
		_ = c.Close()
		t.Fatal("port still open")
	}
	if strings.Contains(s.err.String(), s.ri.Token) {
		t.Fatalf("token on stderr: %s", s.err)
	}
}

func TestStaleRuntimeFileReplaced(t *testing.T) {
	wsTestEnv(t)
	recordBrowser(t)
	d := webDirs(t)
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Skip(err)
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()
	open, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = open.Close() }()
	openPort := open.Addr().(*net.TCPAddr).Port
	// A crash left the file: the pid is dead (port open by someone else),
	// or the pid lives (reused) but nothing listens.
	for name, ri := range map[string]web.RuntimeInfo{
		"dead pid":    {PID: dead.Process.Pid, Port: openPort, Token: "old", Listen: "127.0.0.1"},
		"closed port": {PID: os.Getpid(), Port: closedPort, Token: "old", Listen: "127.0.0.1"},
	} {
		if err := web.WriteRuntime(d, ri); err != nil {
			t.Fatal(err)
		}
		out, errOut, err := runSplit(t, "web", "--url")
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Code != 1 || out != "" || errOut != view.WebNotRunning+"\n" {
			t.Fatalf("%s: --url %v %q %q", name, err, out, errOut)
		}
		s := serveWeb(t, "--no-open")
		if s.ri.Token == "old" || s.ri.Port == ri.Port && s.ri.PID == ri.PID {
			t.Fatalf("%s: not replaced: %+v", name, s.ri)
		}
		if err := s.stop(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestURLFlagNotRunning(t *testing.T) {
	wsTestEnv(t)
	urls := recordBrowser(t)
	out, errOut, err := runSplit(t, "web", "--url")
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 1 || out != "" || errOut != view.WebNotRunning+"\n" {
		t.Fatalf("%v %q %q", err, out, errOut)
	}
	if _, err := os.Stat(web.RuntimePath(webDirs(t))); !os.IsNotExist(err) {
		t.Fatalf("--url wrote a runtime file: %v", err)
	}
	if len(urls()) != 0 {
		t.Fatal("--url opened a browser")
	}
	// --url takes no other flag.
	if _, _, err := runSplit(t, "web", "--url", "--port", "1"); err == nil {
		t.Fatal("--url --port accepted")
	}
}

func TestNoBrowserLaunchedInTests(t *testing.T) {
	wsTestEnv(t)
	urls := recordBrowser(t)
	s := serveWeb(t)
	for deadline := time.Now().Add(5 * time.Second); len(urls()) == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if len(urls()) != 1 || !strings.HasPrefix(urls()[0], "http://127.0.0.1:"+strconv.Itoa(s.ri.Port)+"/?c=") || strings.Contains(urls()[0], s.ri.Token) {
		t.Fatalf("opened %v (token %q)", urls(), s.ri.Token)
	}
	_ = s.stop()
	// The real launcher: skipped without xdg-open, and otherwise it runs
	// what LookPath found with the URL as its one argument.
	restore := openBrowser
	t.Cleanup(func() { openBrowser = restore })
	openBrowser = launchBrowser
	if err := openBrowser("http://127.0.0.1:1/?t=x"); err != nil {
		t.Fatalf("absent xdg-open: %v", err)
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "args")
	fake := filepath.Join(dir, "xdg-open")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+marker+".tmp && mv "+marker+".tmp "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldLook := browserLookPath
	t.Cleanup(func() { browserLookPath = oldLook })
	browserLookPath = func(name string) (string, error) {
		if name != "xdg-open" {
			t.Errorf("looked up %q", name)
		}
		return fake, nil
	}
	if err := openBrowser("http://127.0.0.1:1/?t=x"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(marker)
		if err == nil {
			if string(b) != "http://127.0.0.1:1/?t=x\n" {
				t.Fatalf("args %q", b)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake xdg-open did not run")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWebPortFlagAndConfig(t *testing.T) {
	dir, _ := wsTestEnv(t)
	recordBrowser(t)
	free := func() int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()
		return ln.Addr().(*net.TCPAddr).Port
	}
	cfgFile := filepath.Join(dir, "config", "cairn", "cairn.toml")
	if err := os.MkdirAll(filepath.Dir(cfgFile), 0o755); err != nil {
		t.Fatal(err)
	}
	p := free()
	if err := os.WriteFile(cfgFile, []byte("[ui.web]\nport = "+strconv.Itoa(p)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := serveWeb(t, "--no-open")
	if s.ri.Port != p {
		t.Fatalf("config port %d, served %d", p, s.ri.Port)
	}
	_ = s.stop()
	// --port wins over the config.
	p2 := free()
	s = serveWeb(t, "--no-open", "--port", strconv.Itoa(p2))
	if s.ri.Port != p2 {
		t.Fatalf("--port %d, served %d", p2, s.ri.Port)
	}
	_ = s.stop()
	// Out of range: refused before anything listens.
	for _, args := range [][]string{{"web", "--no-open", "--port", "70000"}, {"web", "--no-open", "--port", "-1"}} {
		if _, _, err := runSplit(t, args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	if err := os.WriteFile(cfgFile, []byte("[ui.web]\nport = 70000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSplit(t, "web", "--no-open"); err == nil || !strings.Contains(err.Error(), "ui.web.port") {
		t.Fatalf("config 70000: %v", err)
	}
	if _, err := os.Stat(web.RuntimePath(webDirs(t))); !os.IsNotExist(err) {
		t.Fatalf("refused launch wrote a runtime file: %v", err)
	}
}

func TestWebListenNeedsInsecureRemote(t *testing.T) {
	wsTestEnv(t)
	urls := recordBrowser(t)
	_, _, err := runSplit(t, "web", "--listen", "192.0.2.1")
	if !errors.Is(err, web.ErrRemoteNeedsFlag) || err.Error() != "refusing to listen on 192.0.2.1: pass --insecure-remote (read-only, no TLS)" {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(web.RuntimePath(webDirs(t))); !os.IsNotExist(err) || len(urls()) != 0 {
		t.Fatalf("refused launch left state: %v %v", err, urls())
	}
	// Loopback needs no flag.
	s := serveWeb(t, "--no-open", "--listen", "127.0.0.1")
	_ = s.stop()
}

func TestConfigExplainUIWebPort(t *testing.T) {
	dir, _ := wsTestEnv(t)
	out, _, err := runSplit(t, "config", "explain", "ui.web.port")
	if err != nil || out != "0  defaults  (embedded)\n" {
		t.Fatalf("%v %q", err, out)
	}
	cfgFile := filepath.Join(dir, "config", "cairn", "cairn.toml")
	if err := os.MkdirAll(filepath.Dir(cfgFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgFile, []byte("[ui.web]\nport = 70000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := runSplit(t, "config", "validate")
	if err == nil || !strings.Contains(errOut, "ui.web.port") {
		t.Fatalf("validate: %v %q", err, errOut)
	}
}

// fakeXdgOpen points browserLookPath at a script that writes its argv to
// the returned file, and makes openBrowser the real launcher.
func fakeXdgOpen(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "args")
	fake := filepath.Join(dir, "xdg-open")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$0\" \"$@\" > "+marker+".tmp && mv "+marker+".tmp "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldLook, oldOpen := browserLookPath, openBrowser
	t.Cleanup(func() { browserLookPath, openBrowser = oldLook, oldOpen })
	browserLookPath = func(string) (string, error) { return fake, nil }
	openBrowser = launchBrowser
	return marker
}

func TestLauncherArgvHasNoToken(t *testing.T) {
	wsTestEnv(t)
	marker := fakeXdgOpen(t)
	s := serveWeb(t)
	var argv string
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(marker); err == nil {
			argv = string(b)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("launcher did not run")
		}
	}
	lines := strings.Split(strings.TrimSuffix(argv, "\n"), "\n")
	if len(lines) != 2 || strings.Contains(argv, s.ri.Token) || strings.Contains(argv, "t=") {
		t.Fatalf("launcher argv %q (token %q)", argv, s.ri.Token)
	}
	base := "http://127.0.0.1:" + strconv.Itoa(s.ri.Port) + "/?c="
	if !strings.HasPrefix(lines[1], base) || len(lines[1]) <= len(base) {
		t.Fatalf("launch URL %q", lines[1])
	}
	// The terminal gets the address, never the token.
	if s.out.String() != s.ri.Addr()+view.WebAddrHint+"\n" {
		t.Fatalf("printed %q", s.out)
	}
	// The code opens a session once.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i, want := range []int{http.StatusSeeOther, http.StatusUnauthorized} {
		resp, err := client.Get(lines[1])
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("use %d: %d", i+1, resp.StatusCode)
		}
		if i == 0 && (resp.Header.Get("Location") != "/" || len(resp.Cookies()) != 1 || resp.Cookies()[0].Value != s.ri.Token) {
			t.Fatalf("redeem %v", resp.Header)
		}
	}
}

func TestSecondLaunchWithOtherFlagsRefused(t *testing.T) {
	wsTestEnv(t)
	recordBrowser(t)
	s := serveWeb(t, "--no-open")
	p := strconv.Itoa(s.ri.Port)
	addr := "http://127.0.0.1:" + p
	for _, args := range [][]string{{"--read-only"}, {"--listen", "::1"}, {"--port", strconv.Itoa(s.ri.Port%60000 + 1)}} {
		out, errOut, err := runSplit(t, append([]string{"web", "--no-open"}, args...)...)
		want := view.WebAlreadyRunning(addr, "127.0.0.1", s.ri.Port, false)
		if err == nil || err.Error() != want || out != "" || strings.Contains(errOut+err.Error(), s.ri.Token) {
			t.Errorf("%v: %v %q %q", args, err, out, errOut)
		}
	}
	if !strings.Contains(view.WebAlreadyRunning(addr, "127.0.0.1", s.ri.Port, false), "read-only: no") {
		t.Fatal("mode not named")
	}
	for _, args := range [][]string{{"--listen", "127.0.0.1"}, {"--port", p}, {"--port", p, "--listen", "127.0.0.1"}} {
		out, _, err := runSplit(t, append([]string{"web", "--no-open"}, args...)...)
		if err != nil || out != s.ri.Addr()+view.WebAddrHint+"\n" {
			t.Errorf("%v: %v %q", args, err, out)
		}
	}
	_ = s.stop()
	ro := serveWeb(t, "--no-open", "--read-only")
	if !ro.ri.ReadOnly {
		t.Fatalf("runtime file %+v", ro.ri)
	}
	if out, _, err := runSplit(t, "web", "--read-only"); err != nil || out != ro.ri.Addr()+view.WebAddrHint+"\n" {
		t.Fatalf("same flags: %v %q", err, out)
	}
	if _, _, err := runSplit(t, "web", "--read-only=false"); err == nil || !strings.Contains(err.Error(), "read-only: yes") {
		t.Fatalf("writable over read-only: %v", err)
	}
}

func TestConcurrentLaunchesServeOnce(t *testing.T) {
	wsTestEnv(t)
	recordBrowser(t)
	type res struct {
		out *webBuf
		err error
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan res, 2)
	for range 2 {
		cmd := NewRootCmd()
		out := &webBuf{}
		cmd.SetOut(out)
		cmd.SetErr(&webBuf{})
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"web", "--no-open"})
		go func() { done <- res{out, cmd.ExecuteContext(ctx)} }()
	}
	var first res
	select {
	case first = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("both launches serve")
	}
	ri, ok, _ := web.ReadRuntime(webDirs(t))
	if first.err != nil || !ok || first.out.String() != ri.Addr()+view.WebAddrHint+"\n" {
		t.Fatalf("second launch: %v %q %+v", first.err, first.out, ri)
	}
	select {
	case r := <-done:
		t.Fatalf("the serving launch ended: %v", r.err)
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	if r := <-done; r.err != nil {
		t.Fatal(r.err)
	}
}

func TestSIGHUPRemovesRuntimeFile(t *testing.T) {
	wsTestEnv(t)
	recordBrowser(t)
	s := serveWeb(t, "--no-open")
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	ch := make(chan error, 1)
	go func() { ch <- s.stopWait(10 * time.Second) }()
	if err := <-ch; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(web.RuntimePath(webDirs(t))); !os.IsNotExist(err) {
		t.Fatalf("runtime file left after SIGHUP: %v", err)
	}
}
