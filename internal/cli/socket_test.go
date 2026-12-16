package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/modules"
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

// TestOutsideTmuxSocketUsedHome: cairn's own server only on a home never
// used before. A damaged, empty, {} or cut stamp, or one rewritten as
// fresh (even beside a .damaged copy) over a home with projects, keeps the
// default server, and a recorded default never flips.
func TestOutsideTmuxSocketUsedHome(t *testing.T) {
	for _, body := range []string{"", "{}", `{"fr`, "\x00garbage", `{"from":"fresh"}`} {
		t.Run(body, func(t *testing.T) {
			dir, fd := wsTestEnv(t)
			oldSet, oldStamp, oldRule, oldSys := moduleSet, stampBaseline, outsideTmuxSocket, sysRoot
			t.Cleanup(func() { moduleSet, stampBaseline, outsideTmuxSocket, sysRoot = oldSet, oldStamp, oldRule, oldSys })
			moduleSet, stampBaseline, outsideTmuxSocket = detectModules, writeBaseline, firstRunSocket
			sysRoot = fsx.Root{Dir: t.TempDir()}
			addProject(t, "api", dir)
			stampFile := filepath.Join(dir, "state/cairn", modules.BaselineFile)
			if err := os.WriteFile(stampFile, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				fd.socket = "unset"
				if out := mustRun(t, "", "sync"); fd.socket != "" || strings.Contains(out, "attach with") {
					t.Fatalf("stamp %q on a used home: socket %q\n%s", body, fd.socket, out)
				}
			}
			if body == `{"from":"fresh"}` {
				if b, _ := os.ReadFile(stampFile); !strings.Contains(string(b), `"socket":"default"`) {
					t.Fatalf("default not recorded: %s", b)
				}
				// Recorded, it holds even once the projects are gone.
				if err := os.RemoveAll(filepath.Join(dir, "config/cairn/projects")); err != nil {
					t.Fatal(err)
				}
				fd.socket = "unset"
				if mustRun(t, "", "sync"); fd.socket != "" {
					t.Fatalf("a recorded default flipped to %q", fd.socket)
				}
			}
		})
	}
	// Fresh on an otherwise empty home, beside a damaged stamp kept aside.
	dir, _ := wsTestEnv(t)
	oldSet, oldSys := moduleSet, sysRoot
	t.Cleanup(func() { moduleSet, sysRoot = oldSet, oldSys })
	moduleSet, sysRoot = detectModules, fsx.Root{Dir: t.TempDir()}
	state := filepath.Join(dir, "state/cairn")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, modules.BaselineFile), []byte(`{"from":"fresh"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := firstRunSocket(); got != cairnSocket {
		t.Fatalf("an unused fresh home: %q, want cairn", got)
	}
	if err := os.WriteFile(filepath.Join(state, modules.BaselineFile), []byte(`{"from":"fresh"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, modules.BaselineFile+".damaged"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := firstRunSocket(); got != "" {
		t.Fatalf("fresh beside a damaged stamp: %q, want the default server", got)
	}
}

// TestOutsideTmuxSocketUnreadableProjects: a projects dir that cannot be
// read may hold projects: the first stamp records the default server.
func TestOutsideTmuxSocketUnreadableProjects(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}
	dir, _ := wsTestEnv(t)
	oldSet, oldSys := moduleSet, sysRoot
	t.Cleanup(func() { moduleSet, sysRoot = oldSet, oldSys })
	moduleSet, sysRoot = detectModules, fsx.Root{Dir: t.TempDir()}
	projects := filepath.Join(dir, "config/cairn/projects")
	if err := os.MkdirAll(projects, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projects, "api.toml"), []byte("id = \"api\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(projects, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(projects, 0o700) })
	writeBaseline()
	b, _ := os.ReadFile(filepath.Join(dir, "state/cairn", modules.BaselineFile))
	if !strings.Contains(string(b), `"socket":"default"`) {
		t.Fatalf("stamp over an unreadable projects dir: %s", b)
	}
	if got := firstRunSocket(); got != "" {
		t.Fatalf("socket %q, want the default server", got)
	}
}
