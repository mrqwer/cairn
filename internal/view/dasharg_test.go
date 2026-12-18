package view

import (
	"slices"
	"testing"
)

// TestActionsEndFlagsBeforeDashArgs: every action that takes an id puts
// "--" before an id starting with "-", in its argv and its preview, so
// the id is never read as a flag; a form's flag goes before the "--".
func TestActionsEndFlagsBeforeDashArgs(t *testing.T) {
	const id = "-x"
	for _, a := range []Action{planAction(id), applyAction(id, 1, true), openAction(id), editAction(id), adoptAction(id), captureAction(id),
		taskOpenAction(id), resumeAction(id), reviewAction(id), finishAction(id).WithFlag("--merge"), archiveAction(id),
		undoAction(id), restoreAction(id)} {
		for _, argv := range [][]string{a.Argv, a.Preview, a.WebArgv()} {
			if argv == nil {
				continue
			}
			i := slices.Index(argv, id)
			if i < 0 {
				continue
			}
			if i == 0 || argv[i-1] != "--" {
				t.Errorf("%s: %q has %s without -- before it", a.ID, argv, id)
			}
			for _, w := range argv[i+1:] {
				if len(w) > 1 && w[0] == '-' {
					t.Errorf("%s: %q has flag %s after --", a.ID, argv, w)
				}
			}
		}
	}
}
