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
	for _, a := range []Action{configDiffAction(id), configApplyAction(id), configTrustAction(id), configUntrustAction(id),
		planAction(id), applyAction(id, 1, true), openAction(id), editAction(id), adoptAction(id), captureAction(id),
		taskOpenAction(id), resumeAction(id), reviewAction(id), finishAction(id).WithFlag("--merge"), recordAction(id), archiveAction(id),
		undoAction(id, nil, false), restoreAction(id), confirmNoteAction(id), editNoteAction(id), archiveNoteAction(id)} {
		for _, argv := range [][]string{a.Argv, a.Preview, a.WebArgv()} {
			if argv == nil {
				continue
			}
			i := slices.Index(argv, id)
			if i < 0 {
				continue // config apply --item -x: a flag's value
			}
			if i > 0 && argv[i-1] == "--item" {
				continue // a flag's value: --item -x is read as one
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
