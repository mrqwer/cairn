package web_test

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/cli"
	"github.com/mrqwer/cairn/v3/internal/testenv"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
	"github.com/mrqwer/cairn/v3/internal/web"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// The API parity of spec §8.4 from outside both packages: each /api/v1
// document equals the stdout of cli.NewRootCmd() with the matching --json
// arguments on the same viewtest.Home. The CLI reaches tmux through its own
// driver, so both sides talk to one private tmux server (-L, TMUX_TMPDIR
// in the home) that is never started: a server that does not run is an
// empty snapshot. PATH holds only tmux, so no AI tool or ccusage is found
// on either side. doctor and host/plan read the machine through checks the
// cli owns; internal/cli's TestWebAPIMatchesCLIJSON covers them with its
// stubs.

// parityHome is a viewtest.Home with projects, conversations (live, stopped
// and archived), tasks, notes, a hub and history, and the env the web side
// reads it with: cli's seams as cairn web sets them.
func parityHome(t *testing.T) (*viewtest.Home, view.Env) {
	t.Helper()
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	h := viewtest.NewHome(t)
	bin := filepath.Join(h.Dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxBin, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	// Short: the socket path must fit its limit (104 bytes on macOS).
	t.Setenv("TMUX_TMPDIR", testenv.SocketDir(t))
	socket := "cairn-test-ui-" + strconv.Itoa(os.Getpid()) + "-parity"
	t.Setenv("CAIRN_TMUX_SOCKET", socket)
	t.Cleanup(func() { _ = exec.Command(tmuxBin, "-L", socket, "kill-server").Run() })

	root := filepath.Join(h.Dir, "src", "api")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	pane := workspace.Pane{Title: "shell", Restart: "never"}
	h.AddProject(workspace.Project{ID: "api", Root: root, Status: workspace.StatusActive,
		Windows: []workspace.Window{{Key: "main", Panes: []workspace.Pane{pane}}}})
	h.AddProject(workspace.Project{ID: "old", Root: root, Status: workspace.StatusActive,
		Windows: []workspace.Window{{Key: "main", Panes: []workspace.Pane{pane}}}})
	h.WriteFile(filepath.Join(h.Env.Dirs.Config, "projects", "broken.toml"), "id = \"broken\"\nroot = [\n")
	runCLI(t, "project", "archive", "old") // a history event too

	t0 := time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC)
	arch := t0.Add(-time.Hour)
	for _, c := range []conv.Conversation{
		{ID: "01JW00000000000000000000W1", Tool: "claude", Name: "fix login", Project: "api", Task: "01JT0000000000000000000FIX",
			State: conv.StateWaiting, WaitingReason: "permission: Bash", LastActivityAt: t0, CreatedAt: t0},
		{ID: "01JW00000000000000000000S1", Tool: "codex", Name: "idle", Project: "api", Risk: true, Tags: []string{"x"},
			State: conv.StateStopped, LastActivityAt: t0, CreatedAt: t0},
		{ID: "01JW00000000000000000000A1", Tool: "codex", Name: "spike", Project: "api", State: conv.StateStopped,
			LastActivityAt: arch, CreatedAt: arch, ArchivedAt: &arch},
	} {
		h.PutConv(c)
	}
	h.PutTask(task.Task{ID: "01JT0000000000000000000FIX", Title: "Fix login", Slug: "fix-login", Project: "api",
		Isolation: task.IsolationHere, Status: task.StatusOpen, CreatedAt: t0,
		Repos: []task.Repo{{Repo: root, Base: "main", BaseCommit: strings.Repeat("a", 40), Branch: "task/fix-login"}}})
	h.AddNote("api/pool.md", "---\ncairn: 1\nid: 01JDQ8ABCDEFGHJKMNPQRSTV01\ntitle: Pool size\ntype: decision\nproject: api\n"+
		"created: 2026-11-01T09:00:00Z\nupdated: 2026-11-01T09:00:00Z\n---\nKeep the login pool at eight.\n")
	h.AddNote("foreign.md", "# Foreign note\nlogin needle text\n")
	h.WriteFile(filepath.Join(h.Env.Dirs.Config, "hub", "hub.toml"),
		"version = 1\n\n[context.base]\ntools = [\"claude\"]\n\n[mcp.srv]\ncommand = \"srv-mcp\"\ntools = [\"codex\"]\n")
	h.WriteFile(filepath.Join(h.Env.Dirs.Config, "hub", "context", "base.md"), "Base\n")

	e := h.Env
	e.Socket = socket
	e.NewTmux = func(s string) (view.Tmux, error) {
		if _, err := exec.LookPath("tmux"); err != nil {
			return nil, err
		}
		return tmux.NewClient(s), nil
	}
	e.HubLookPath, e.UsageLookPath, e.Now = exec.LookPath, exec.LookPath, time.Now
	return h, e
}

// runCLI runs cairn args and returns stdout; an exit code is not an error
// (doctor and diff print their document and exit 3).
func runCLI(t *testing.T, args ...string) string {
	t.Helper()
	cmd := cli.NewRootCmd()
	var o, e bytes.Buffer
	cmd.SetOut(&o)
	cmd.SetErr(&e)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		var ee *cli.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("cairn %s: %v\n%s", strings.Join(args, " "), err, e.String())
		}
	}
	return o.String()
}

func TestAPIMatchesCLIJSON(t *testing.T) {
	cases := []struct {
		api  string
		args []string
	}{
		{"status", []string{"status", "--json"}},
		{"plan", []string{"plan", "--json"}},
		{"plan?project=api", []string{"plan", "api", "--json"}},
		{"plan?project=old", []string{"plan", "old", "--json"}},
		{"tasks", []string{"task", "ls", "--json"}},
		{"conversations", []string{"agents", "ls", "--json"}},
		{"conversations?archived=1", []string{"agents", "ls", "--archived", "--json"}},
		{"usage", []string{"agents", "usage", "--json"}},
		{"usage?by=task", []string{"agents", "usage", "--by", "task", "--json"}},
		{"knowledge", []string{"knowledge", "ls", "--json"}},
		{"knowledge?q=login", []string{"knowledge", "find", "login", "--json"}},
		{"config/status", []string{"config", "status", "--json"}},
		{"config/diff", []string{"config", "diff", "--json"}},
		{"history", []string{"history", "--json"}},
		{"history?limit=0", []string{"history", "-n", "0", "--json"}},
		{"settings", []string{"config", "explain", "--json"}},
	}
	_, e := parityHome(t)
	s, err := web.New(web.Options{}, web.Deps{Source: view.NewSource(e), Dirs: e.Dirs, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	for _, c := range cases {
		want := runCLI(t, c.args...)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/"+c.api, nil)
		req.Host = "127.0.0.1:" + strconv.Itoa(s.Port())
		req.Header.Set("Authorization", "Bearer "+s.Token())
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %s", c.api, rec.Code, rec.Body.String())
			continue
		}
		if got := rec.Body.String(); got != want {
			t.Errorf("/api/v1/%s differs from cairn %s:\n--- api\n%s\n--- cli\n%s", c.api, strings.Join(c.args, " "), got, want)
		}
	}
	// The conversations that are not live are counted (the waiting one
	// has no tool lock, so it is stopped too), as status --json counts them.
	if out := runCLI(t, "status", "--json"); !strings.Contains(out, `"stopped": 2`) {
		t.Errorf("fixture: status --json lacks the stopped conversation:\n%s", out)
	}
}
