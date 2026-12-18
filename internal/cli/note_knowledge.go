package cli

import "github.com/spf13/cobra"

// withKnowledgeNotes keeps the knowledge commands (find, ls, show, …)
// under cairn note next to the project notes until the knowledge module
// is removed (v4: the cut drops this file and registers newNoteCmd alone).
func withKnowledgeNotes(note *cobra.Command) *cobra.Command {
	k := newKnowledgeCmd()
	for _, c := range k.Commands() {
		k.RemoveCommand(c)
		note.AddCommand(c)
	}
	return note
}
