package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/modules"
)

// TestOutsideTmuxSocket: spec v3 §9.2. Outside tmux a fresh home's
// sessions go to socket cairn (sync prints how to attach); inside tmux
// the server it runs in, an explicit socket wins, and a home upgraded
// from v2 or with the host module keeps the default server.
func TestOutsideTmuxSocket(t *testing.T) {
	dir, fd := wsTestEnv(t)
	oldSet, oldStamp, oldRule, oldSys := moduleSet, stampBaseline, outsideTmuxSocket, sysRoot
	t.Cleanup(func() { moduleSet, stampBaseline, outsideTmuxSocket, sysRoot = oldSet, oldStamp, oldRule, oldSys })
	moduleSet, stampBaseline, outsideTmuxSocket = detectModules, writeBaseline, firstRunSocket
	sysRoot = fsx.Root{Dir: t.TempDir()} // no system host state
	addProject(t, "api", dir)            // the first command stamps the home fresh
	sync := func() string {
		t.Helper()
		fd.socket = "unset"
		return mustRun(t, "", "sync")
	}
	if out := sync(); fd.socket != cairnSocket || !strings.Contains(out, "attach with: tmux -L cairn attach") {
		t.Fatalf("fresh home outside tmux: socket %q\n%s", fd.socket, out)
	}
	stampFile := filepath.Join(dir, "state/cairn", modules.BaselineFile)
	if b, _ := os.ReadFile(stampFile); !strings.Contains(string(b), `"socket":"cairn"`) {
		t.Fatalf("the choice is not recorded: %s", b)
	}
	// Recorded, it holds: the host module turned on later moves nothing.
	if err := os.MkdirAll(filepath.Join(dir, "state/cairn/host"), 0o700); err != nil {
		t.Fatal(err)
	}
	if sync(); fd.socket != cairnSocket {
		t.Fatalf("the recorded choice flipped to %q", fd.socket)
	}
	if err := os.RemoveAll(filepath.Join(dir, "state/cairn/host")); err != nil {
		t.Fatal(err)
	}
	// up (and a sync with nothing to do) say where the sessions are too.
	fd.socket = "unset"
	if out := mustRun(t, "", "up"); fd.socket != cairnSocket || !strings.Contains(out, "attach with: tmux -L cairn attach") {
		t.Fatalf("up: socket %q\n%s", fd.socket, out)
	}
	t.Setenv("CAIRN_TMUX_SOCKET", "mine")
	if out := sync(); fd.socket != "mine" || strings.Contains(out, "attach with") {
		t.Fatalf("$CAIRN_TMUX_SOCKET: socket %q\n%s", fd.socket, out)
	}
	t.Setenv("CAIRN_TMUX_SOCKET", "")
	t.Setenv("TMUX", "/tmp/tmux-1000/default,1,0")
	if sync(); fd.socket != "" {
		t.Fatalf("inside tmux: socket %q, want the server it runs in", fd.socket)
	}
	t.Setenv("TMUX", "")
	if err := os.WriteFile(stampFile, []byte(`{"from":"v2"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := sync(); fd.socket != "" || strings.Contains(out, "attach with") {
		t.Fatalf("v2 home: socket %q\n%s", fd.socket, out)
	}
	if err := os.WriteFile(stampFile, []byte(`{"from":"fresh"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "state/cairn/host"), 0o700); err != nil {
		t.Fatal(err)
	}
	if sync(); fd.socket != "" {
		t.Fatalf("host module on: socket %q, want the default server its tmux service starts", fd.socket)
	}
}
