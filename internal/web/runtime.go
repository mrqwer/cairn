package web

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// RuntimeInfo is the runtime file of a running cairn web: how a second
// launch (or cairn web --url) finds it.
type RuntimeInfo struct {
	PID     int       `json:"pid"`
	Port    int       `json:"port"`
	Token   string    `json:"token"`
	Started time.Time `json:"started"`
	Listen  string    `json:"listen"`
	// ReadOnly is whether the server refuses every write (--read-only or
	// a remote listen).
	ReadOnly bool `json:"read_only"`
}

// maxRuntimeFile bounds what ReadRuntime reads.
const maxRuntimeFile = 4 << 10

// liveDial is how long Live waits for the port to accept; liveProbe how
// long for the server's answer.
const (
	liveDial  = 200 * time.Millisecond
	liveProbe = 3 * time.Second
)

// RuntimePath is $XDG_RUNTIME_DIR/cairn/web.json (d.Runtime is already
// the cairn directory under XDG_RUNTIME_DIR).
func RuntimePath(d xdg.Dirs) string { return filepath.Join(d.Runtime, "web.json") }

// ReadRuntime reads the runtime file. A missing file is (_, false, nil).
// A file that cannot be trusted (not a regular 0600 file owned by this
// user, oversized, corrupt, without pid or port) is stale: (_, false, nil),
// and the next launch replaces it.
func ReadRuntime(d xdg.Dirs) (RuntimeInfo, bool, error) {
	b, ok, err := ReadPrivate(RuntimePath(d), maxRuntimeFile)
	if err != nil || !ok {
		return RuntimeInfo{}, false, err
	}
	var ri RuntimeInfo
	if json.Unmarshal(b, &ri) != nil || ri.PID <= 0 || ri.Port <= 0 || ri.Port > 65535 || ri.Token == "" {
		return RuntimeInfo{}, false, nil
	}
	return ri, true, nil
}

// WriteRuntime writes ri atomically as a 0600 file in a 0700 directory.
// A symlink at the path is replaced, never written through.
func WriteRuntime(d xdg.Dirs, ri RuntimeInfo) error {
	if err := os.MkdirAll(d.Runtime, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(d.Runtime, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(ri, "", "  ")
	if err != nil {
		return err
	}
	return fsx.Root{Dir: "/"}.WriteAtomic(RuntimePath(d), append(b, '\n'), 0o600)
}

// RemoveRuntime removes the runtime file when it is still ri's: a newer
// launch's file is left alone.
func RemoveRuntime(d xdg.Dirs, ri RuntimeInfo) error {
	cur, ok, err := ReadRuntime(d)
	if err != nil || !ok || cur.PID != ri.PID || cur.Port != ri.Port || !tokenEqual(cur.Token, ri.Token) {
		return err
	}
	return fsx.Root{Dir: "/"}.Remove(RuntimePath(d))
}

// Live reports whether the server ri describes still runs: its pid exists
// (kill 0), its port accepts a connection within 200 ms, and a GET of
// /api/v1/status with ri's token as the bearer answers 200 with cairn
// web's own CSP. Only this launch's server accepts the token, and an
// unrelated server that answers 200 to anything lacks the header, so a pid
// and a port both reused by something else are not mistaken for it. Anything else is a file left by
// a crash.
func (ri RuntimeInfo) Live() bool {
	if ri.PID <= 0 || ri.Port <= 0 || ri.Port > 65535 || ri.Token == "" {
		return false
	}
	if unix.Kill(ri.PID, 0) != nil {
		return false
	}
	addr := net.JoinHostPort(dialHost(ri.Listen), strconv.Itoa(ri.Port))
	c, err := net.DialTimeout("tcp", addr, liveDial)
	if err != nil {
		return false
	}
	_ = c.Close()
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/api/v1/status", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+ri.Token)
	resp, err := probeClient().Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK && resp.Header.Get("Content-Security-Policy") == csp
}

// probeClient never goes through a proxy: HTTP_PROXY would otherwise get
// the bearer token for a server on a non-loopback --listen address.
func probeClient() *http.Client {
	return &http.Client{
		Timeout:       liveProbe,
		Transport:     &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// LockRuntime takes an exclusive lock on <runtime>/web.lock (waiting for
// it), so that two launches cannot both find no live server and both
// serve. unlock releases it.
func LockRuntime(d xdg.Dirs) (unlock func(), err error) {
	if err := os.MkdirAll(d.Runtime, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(d.Runtime, "web.lock"), os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
	}, nil
}

// URL is the address the running server prints.
func (ri RuntimeInfo) URL() string { return baseURL(ri.Listen, ri.Port) + "/?t=" + ri.Token }

// Addr is the running server's address without the token.
func (ri RuntimeInfo) Addr() string { return baseURL(ri.Listen, ri.Port) }

// dialHost is where a local client reaches a server bound to listen.
func dialHost(listen string) string {
	ip := net.ParseIP(listen)
	switch {
	case ip == nil:
		return "127.0.0.1"
	case ip.IsUnspecified() && ip.To4() == nil:
		return "::1"
	case ip.IsUnspecified():
		return "127.0.0.1"
	}
	return listen
}

// ReadPrivate reads path when it is a regular file (never a symlink),
// mode exactly 0600, owned by this user and at most max bytes. A missing
// file or a symlink is (nil, false, nil); a file that fails the checks is
// (nil, false, nil) too, and the caller decides (replace or refuse).
func ReadPrivate(path string, max int64) ([]byte, bool, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ELOOP) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || fi.Size() > max || !ok || int(st.Uid) != os.Getuid() {
		return nil, false, nil
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(b)) > max {
		return nil, false, nil
	}
	return b, true, nil
}
