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

	"github.com/mrqwer/cairn/internal/tmux"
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
		{"eacces", &fs.PathError{Op: "open", Path: "/c/p.toml", Err: syscall.EACCES}, "/c/p.toml"},
		{"read-only fs", &fs.PathError{Op: "open", Path: "/c/p.toml", Err: syscall.EROFS}, "/c/p.toml"},
		{"toml", fmt.Errorf("config: parse /c/cairn.toml: %w", tomlErr), "correct the file"},
		{"tmux server", fmt.Errorf("snapshot: %w", &tmux.Error{Cmd: "list-sessions", Err: errors.New("exit status 1"), Msg: "server exited unexpectedly"}), "cairn up"},
		{"network", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, "network"},
		{"already has a fix", fmt.Errorf("pane x is not running; see: cairn sync --plan demo: %w", &tmux.Error{Cmd: "x", Err: errors.New("e")}), ""},
		{"dns", &url.Error{Op: "Get", URL: "https://x", Err: &net.DNSError{Err: "no such host", Name: "x"}}, "network"},
		{"timeout is not the network", fmt.Errorf("wait: %w", context.DeadlineExceeded), ""},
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
