package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/mrqwer/cairn/v4/internal/history"
	"github.com/mrqwer/cairn/v4/internal/tmux"
)

// TestExplain: every environment failure reads as one line ending in a fix
// that names cairn doctor; an error that already names a cairn command,
// and a usage error, are left as they are.
func TestExplain(t *testing.T) {
	var tomlErr error
	var v map[string]any
	if tomlErr = toml.Unmarshal([]byte("a = ["), &v); tomlErr == nil {
		t.Fatal("bad TOML decoded")
	}
	cases := []struct {
		name string
		err  error
		want string // substring of the line; "" = unchanged
	}{
		{"no tmux", errNoTmux, "install tmux"},
		{"missing binary", fmt.Errorf("start: %w", &exec.Error{Name: "git", Err: exec.ErrNotFound}), "install git"},
		{"full disk", fmt.Errorf("save: %w", &fs.PathError{Op: "write", Path: "/s/x.tmp", Err: syscall.ENOSPC}), "free space"},
		{"quota", &fs.PathError{Op: "write", Path: "/s/x", Err: syscall.EDQUOT}, "free space"},
		{"eacces on a temp file names its directory", &fs.PathError{Op: "open", Path: "/c/.p.toml.tmp123", Err: syscall.EACCES}, "chmod u+rwx /c "},
		{"read-only fs", &fs.PathError{Op: "open", Path: "/c/.p.toml.tmp1", Err: syscall.EROFS}, "the file system of /c is mounted read-only: remount it read-write, or set XDG_CONFIG_HOME"},
		{"a directory where a file belongs", &fs.PathError{Op: "read", Path: "/s/history.jsonl", Err: syscall.EISDIR}, "mv /s/history.jsonl /s/history.jsonl.old"},
		{"damaged history event", fmt.Errorf("%w: 000003 (x)", history.ErrDamaged), "undo another event by id"},
		{"toml", fmt.Errorf("config: parse /c/cairn.toml: %w", tomlErr), "correct the file"},
		{"tmux server", fmt.Errorf("snapshot: %w", &tmux.Error{Cmd: "list-sessions", Err: errors.New("exit status 1"), Msg: "server exited unexpectedly"}), "cairn up"},
		{"network", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, "network"},
		{"already has a fix", fmt.Errorf("pane x is not running; see: cairn sync --plan demo: %w", &tmux.Error{Cmd: "x", Err: errors.New("e")}), ""},
		{"dns", &url.Error{Op: "Get", URL: "https://x", Err: &net.DNSError{Err: "no such host", Name: "x"}}, "network"},
		{"timeout is not the network", fmt.Errorf("wait: %w", context.DeadlineExceeded), ""},
		{"tmux socket dir not creatable", &tmux.Error{Cmd: "new-session", Err: errors.New("exit status 1"), Msg: "couldn't create directory /t/ro/tmux-1000 (Permission denied)"}, "make /t/ro writable"},
		{"tmux socket dir unsafe", &tmux.Error{Cmd: "list-sessions", Err: errors.New("exit status 1"), Msg: "directory /t/tmux-1000 has unsafe permissions"}, "chmod 700 /t/tmux-1000"},
		{"tmux socket unreachable", &tmux.Error{Cmd: "list-sessions", Err: errors.New("exit status 1"), Msg: "error connecting to /t/tmux-1000/x (Permission denied)"}, "chmod 700 /t/tmux-1000"},
		{"usage", errors.New(`unknown command "attach" for "cairn"`), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Explain(c.err)
			if strings.Contains(got, "\n") {
				t.Fatalf("not one line: %q", got)
			}
			if c.want == "" {
				if got != c.err.Error() {
					t.Fatalf("changed: %q", got)
				}
				return
			}
			if !strings.HasPrefix(got, c.err.Error()) || !strings.Contains(got, c.want) || !strings.Contains(got, "cairn doctor") {
				t.Fatalf("Explain = %q, want the message, %q and cairn doctor", got, c.want)
			}
		})
	}
}

// TestExplainPanic: a panic is one line naming doctor; the trace only with
// CAIRN_DEBUG.
func TestExplainPanic(t *testing.T) {
	line := ExplainPanic("index out of range [3] with length 1")
	if strings.Contains(line, "\n") || !strings.Contains(line, "internal error") || !strings.Contains(line, "cairn doctor") || !strings.Contains(line, "CAIRN_DEBUG=1") {
		t.Fatalf("ExplainPanic = %q", line)
	}
}
