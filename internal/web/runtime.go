package web

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/xdg"
)

// RuntimeInfo is the runtime file of a running cairn web: how a second
// launch (or cairn web --url) finds it.
type RuntimeInfo struct {
	PID     int       `json:"pid"`
	Port    int       `json:"port"`
	Token   string    `json:"token"`
	Started time.Time `json:"started"`
	Listen  string    `json:"listen"`
}

// maxRuntimeFile bounds what ReadRuntime reads.
const maxRuntimeFile = 4 << 10

// liveDial is how long Live waits for the port to accept.
const liveDial = 200 * time.Millisecond

// RuntimePath is $XDG_RUNTIME_DIR/cairn/web.json (d.Runtime is already
// the cairn directory under XDG_RUNTIME_DIR).
func RuntimePath(d xdg.Dirs) string { return filepath.Join(d.Runtime, "web.json") }

// ReadRuntime reads the runtime file. A missing file is (_, false, nil).
// A file that cannot be trusted (not a regular 0600 file owned by this
// user, oversized, corrupt, without pid or port) is stale: (_, false, nil),
// and the next launch replaces it.
func ReadRuntime(d xdg.Dirs) (RuntimeInfo, bool, error) {
	f, err := os.OpenFile(RuntimePath(d), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ELOOP) {
		return RuntimeInfo{}, false, nil
	}
	if err != nil {
		return RuntimeInfo{}, false, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return RuntimeInfo{}, false, err
	}
	st, ok := fi.Sys().(*unix.Stat_t)
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || fi.Size() > maxRuntimeFile || (ok && int(st.Uid) != os.Getuid()) {
		return RuntimeInfo{}, false, nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRuntimeFile+1))
	if err != nil {
		return RuntimeInfo{}, false, err
	}
	var ri RuntimeInfo
	if len(b) > maxRuntimeFile || json.Unmarshal(b, &ri) != nil || ri.PID <= 0 || ri.Port <= 0 || ri.Port > 65535 || ri.Token == "" {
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
// (kill 0) and its port accepts a connection within 200 ms. Anything else
// is a file left by a crash.
func (ri RuntimeInfo) Live() bool {
	if ri.PID <= 0 || ri.Port <= 0 || ri.Port > 65535 {
		return false
	}
	if unix.Kill(ri.PID, 0) != nil {
		return false
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort(dialHost(ri.Listen), strconv.Itoa(ri.Port)), liveDial)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// URL is the address the running server prints.
func (ri RuntimeInfo) URL() string { return launchURL(ri.Listen, ri.Port, ri.Token) }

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
