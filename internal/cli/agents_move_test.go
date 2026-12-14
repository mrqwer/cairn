package cli

import (
	"path/filepath"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/conv"
)

// agents move puts conversations in a project by hand: a later
// import --reassign keeps it, and undo restores the old project.
func TestAgentsMoveIsStickyAndUndoable(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	w := filepath.Join(dir, "w")
	writeFile(t, filepath.Join(dir, "config/cairn/projects/api.toml"), `id = "api"
root = "`+w+`/api"
`)
	putConvs(t, dir,
		conv.Conversation{ID: "01A", Tool: "claude", NativeID: "a", Cwd: w + "/api/x", State: conv.StateStopped},
		conv.Conversation{ID: "01B", Tool: "claude", NativeID: "b", Cwd: "/elsewhere", State: conv.StateStopped},
	)
	projects := func() map[string]string {
		m := map[string]string{}
		l, _ := testStore(dir).List(conv.Filter{Archived: true})
		for _, c := range l {
			m[c.ID] = c.Project
		}
		return m
	}
	mustRun(t, "", "agents", "move", "01A", "01B", "--project", "demo")
	if p := projects(); p["01A"] != "demo" || p["01B"] != "demo" {
		t.Fatalf("after move %v", p)
	}
	mustRun(t, "", "agents", "import", "--reassign")
	if p := projects(); p["01A"] != "demo" {
		t.Fatalf("reassign overrode a manual move: %v", p)
	}
	mustRun(t, "", "agents", "move", "01B", "--project", "none")
	if p := projects(); p["01B"] != "" {
		t.Fatalf("move to none %v", p)
	}
	mustRun(t, "", "undo")
	mustRun(t, "", "undo")
	if p := projects(); p["01A"] != "" || p["01B"] != "" {
		t.Fatalf("after undo %v", p)
	}
	if _, err := runHost(t, "", "agents", "move", "01A", "--project", "nope"); err == nil {
		t.Fatal("unknown project accepted")
	}
}
