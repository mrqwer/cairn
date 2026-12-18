package cli

import (
	"strings"
	"testing"
)

// An undo says to run cairn sync only after a change of project or
// workspace config: a board task's undo does not.
func TestUndoNextStepOnlyForWorkspaceKinds(t *testing.T) {
	_, repo := boardEnv(t)
	t.Chdir(repo)
	mustRun(t, "", "todo", "add", "write", "the", "docs")
	if out := mustRun(t, "", "undo"); strings.Contains(out, "cairn sync") {
		t.Fatalf("undo of a board task:\n%s", out)
	}
	for kind, want := range map[string]bool{"project.add": true, "project.window.add": true, "adopt": true, "capture": true, "capture.drift": true,
		"settings": true, "settings.init": true, "board.task": false, "board.note": false, "agents.rename": false, "accounts.default": false} {
		if got := strings.Contains(nextStep(kind), "cairn sync"); got != want {
			t.Errorf("%s: sync hint %v", kind, got)
		}
	}
}
