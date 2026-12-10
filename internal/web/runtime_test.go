package web

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestRuntimeFileRoundTrip0600(t *testing.T) {
	d := testDirs(t)
	if got := RuntimePath(d); got != filepath.Join(d.Runtime, "web.json") {
		t.Fatalf("path %q", got)
	}
	if _, ok, err := ReadRuntime(d); ok || err != nil {
		t.Fatalf("missing file: %v %v", ok, err)
	}
	ri := RuntimeInfo{PID: 4242, Port: 8123, Token: "tok", Started: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC), Listen: "127.0.0.1", ReadOnly: true}
	if err := WriteRuntime(d, ri); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(RuntimePath(d))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v %v", fi.Mode(), err)
	}
	di, err := os.Stat(d.Runtime)
	if err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v %v", di.Mode(), err)
	}
	got, ok, err := ReadRuntime(d)
	if err != nil || !ok || got != ri {
		t.Fatalf("read %+v %v %v", got, ok, err)
	}
	if got.URL() != "http://127.0.0.1:8123/?t=tok" {
		t.Fatalf("URL %q", got.URL())
	}
	// Removing a file another launch rewrote leaves it.
	other := ri
	other.Token = "other"
	if err := RemoveRuntime(d, other); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := ReadRuntime(d); !ok {
		t.Fatal("removed another launch's file")
	}
	if err := RemoveRuntime(d, ri); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(RuntimePath(d)); !os.IsNotExist(err) {
		t.Fatalf("not removed: %v", err)
	}
	// An existing loose directory is tightened.
	if err := os.Chmod(d.Runtime, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteRuntime(d, ri); err != nil {
		t.Fatal(err)
	}
	if di, _ := os.Stat(d.Runtime); di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode())
	}
}

func TestRuntimeFileUntrustedIsStale(t *testing.T) {
	d := testDirs(t)
	if err := os.MkdirAll(d.Runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	p := RuntimePath(d)
	// Corrupt, loose, oversized or a symlink: not a running server.
	for name, setup := range map[string]func(){
		"corrupt": func() { _ = os.WriteFile(p, []byte("{"), 0o600) },
		"loose":   func() { _ = os.WriteFile(p, []byte(`{"pid":1,"port":80,"token":"x"}`), 0o644); _ = os.Chmod(p, 0o644) },
		"big":     func() { _ = os.WriteFile(p, make([]byte, 64<<10), 0o600) },
		"symlink": func() {
			target := filepath.Join(d.Home, "elsewhere.json")
			_ = os.WriteFile(target, []byte(`{"pid":1,"port":80,"token":"x"}`), 0o600)
			_ = os.Symlink(target, p)
		},
		"no port": func() { _ = os.WriteFile(p, []byte(`{"pid":1,"port":0,"token":"x"}`), 0o600) },
		"no pid":  func() { _ = os.WriteFile(p, []byte(`{"pid":0,"port":80,"token":"x"}`), 0o600) },
	} {
		_ = os.Remove(p)
		setup()
		if ri, ok, err := ReadRuntime(d); ok || err != nil {
			t.Errorf("%s: %+v %v %v", name, ri, ok, err)
		}
	}
	// WriteRuntime replaces a symlink, never writes through it.
	_ = os.Remove(p)
	target := filepath.Join(d.Home, "target.json")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	if err := WriteRuntime(d, RuntimeInfo{PID: 1, Port: 2, Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Fatalf("wrote through a symlink: %q", b)
	}
}

func TestRuntimeLive(t *testing.T) {
	l := start(t, Options{}, nil)
	if !(RuntimeInfo{PID: os.Getpid(), Port: l.port, Token: l.s.token, Listen: "127.0.0.1"}).Live() {
		t.Fatal("a running server with its token is not live")
	}
	// The pid and the port reused by something else: a listener that is
	// not this server, or this server under another token.
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	go func() {
		for {
			c, err := other.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = c.Read(make([]byte, 4096))
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}"))
			}()
		}
	}()
	otherPort := other.Addr().(*net.TCPAddr).Port
	for name, ri := range map[string]RuntimeInfo{
		"foreign 200": {PID: os.Getpid(), Port: otherPort, Token: l.s.token},
		"other token": {PID: os.Getpid(), Port: l.port, Token: "stale"},
	} {
		if ri.Live() {
			t.Errorf("%s: live", name)
		}
	}
	port := l.port
	// A dead pid (a child that exited) is stale even with the server up.
	c := exec.Command("true")
	if err := c.Run(); err != nil {
		t.Skip(err)
	}
	if (RuntimeInfo{PID: c.Process.Pid, Port: port, Token: l.s.token}).Live() {
		t.Fatal("dead pid is live")
	}
	// pid 0 and negative pids would signal process groups: never live.
	for _, pid := range []int{0, -1, -os.Getpid()} {
		if (RuntimeInfo{PID: pid, Port: port, Token: l.s.token}).Live() {
			t.Fatalf("pid %d live", pid)
		}
	}
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()
	start := time.Now()
	if (RuntimeInfo{PID: os.Getpid(), Port: closed, Token: l.s.token}).Live() {
		t.Fatal("closed port is live")
	}
	if (RuntimeInfo{PID: os.Getpid(), Port: 0}).Live() || (RuntimeInfo{PID: os.Getpid(), Port: 70000}).Live() {
		t.Fatal("bad port live")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("Live took %v", time.Since(start))
	}
}

func TestRuntimeLockExcludes(t *testing.T) {
	d := testDirs(t)
	unlock, err := LockRuntime(d)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan struct{})
	go func() {
		u2, err := LockRuntime(d)
		if err != nil {
			t.Error(err)
			close(got)
			return
		}
		close(got)
		u2()
	}()
	select {
	case <-got:
		t.Fatal("second lock taken while the first is held")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("second lock never taken")
	}
	fi, err := os.Stat(filepath.Join(d.Runtime, "web.lock"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock file %v %v", fi, err)
	}
}

// The Live probe carries the bearer token, so it must ignore HTTP_PROXY.
func TestLiveProbeIgnoresProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	tr, ok := probeClient().Transport.(*http.Transport)
	if !ok || tr.Proxy != nil {
		t.Fatal("probe client may use a proxy")
	}
}
