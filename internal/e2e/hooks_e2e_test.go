//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/events"
)

// TestTmuxHooksPokeAndKeep: cairn sync sets the hooks at index 77 on the
// private server (the user's hook at another index stays); a hand rename
// of a managed window reaches the bus through them, shows as drift, and
// import --keep writes it into the config; hooks off removes only cairn's.
func TestTmuxHooksPokeAndKeep(t *testing.T) {
	e := newEnv(t)
	// The built binary is under the test's temp dir, where cairn refuses
	// to point hooks; another TMPDIR makes it an installed one.
	e.extra = []string{"TMPDIR=" + e.home + "/tmp"}
	rt := e.home + "/run/cairn"
	e.cairn("project", "add", "demo", "--root", e.root)
	e.cairn("sync", "demo")
	e.tmux("set-hook", "-g", "window-renamed[3]", "display-message mine")
	hooks := e.tmux("show-hooks", "-g") + e.tmux("show-hooks", "-gw")
	for _, h := range []string{"session-renamed[77]", "window-renamed[77]", "pane-exited[77]", "window-renamed[3]"} {
		if !strings.Contains(hooks, h) {
			t.Fatalf("hooks lack %s:\n%s", h, hooks)
		}
	}
	cs, _, err := events.Since(rt, 0)
	if err != nil || len(cs) == 0 {
		t.Fatal(cs, err)
	}
	seq := cs[len(cs)-1].Seq
	start := time.Now()
	e.tmux("rename-window", "-t", "=demo:main", "hand")
	for {
		cs, _, err := events.Since(rt, seq)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(cs, func(c events.Change) bool { return c.Kind == events.ChangeTmux }) {
			break
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal("the rename did not reach the bus through the hook")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m := strings.TrimSpace(e.tmux("display-message", "-p", "-t", "=demo:hand", "#{pane_in_mode}")); m != "0" {
		t.Fatalf("pane in mode %q after a hook ran", m)
	}
	if out := e.cairn("sync", "--plan", "demo"); !strings.Contains(out, `window main renamed in tmux: "main"→"hand"`) {
		t.Fatalf("plan:\n%s", out)
	}
	// A rename and a window made by hand, kept in one go under the
	// revision the UI showed.
	e.tmux("new-window", "-d", "-t", "=demo:", "-n", "extra")
	var rows []struct{ ID, Rev string }
	if err := json.Unmarshal([]byte(e.cairn("project", "ls", "--json")), &rows); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	e.cairn("project", "import", "demo", "--keep", "--yes", "--expect-rev", rows[0].Rev)
	if b, _ := os.ReadFile(e.projectFile("demo")); !strings.Contains(string(b), `name = "hand"`) || !strings.Contains(string(b), `name = "extra"`) {
		t.Fatalf("file:\n%s", b)
	}
	e.cairn("system", "tmux", "hooks", "off")
	hooks = e.tmux("show-hooks", "-g") + e.tmux("show-hooks", "-gw")
	if strings.Contains(hooks, "[77]") || !strings.Contains(hooks, "window-renamed[3]") {
		t.Fatalf("after off:\n%s", hooks)
	}
}
