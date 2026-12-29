package viewdoc

import (
	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// The project board in the views (docs/guide/board.md): a project's
// doing and next tasks, the last done, and its notes.

// Board bounds: the todos and done tasks a project shows, and the notes
// a view holds (longer notes are cut, NotesCut set).
const (
	BoardNext     = 8
	BoardLastDone = 5
	BoardNotesMax = 48 << 10
)

// BoardView is a project's board as the views show it: titles and notes
// sanitised (ui.SafeLine, ui.SafeText). Key is the board's key (the
// project id, or "~…" for an implicit project). NotesRaw are the notes as
// written (the web's editor starts from them and shows them as text, never
// markup; a terminal must print Notes) and NotesRev their revision
// (board.Rev of the whole file), which a web save passes back as --base.
type BoardView struct {
	Key               string
	Doing, Next, Done []board.Task
	Open, Todo, All   int
	Notes             string
	NotesRaw          string
	NotesRev          string
	NotesCut          bool
}

// boardView is the view of f and its notes.
func boardView(key string, f board.File, notes []byte, cut bool) BoardView {
	s := board.Summarize(f, BoardNext, BoardLastDone)
	clean := func(ts []board.Task) []board.Task {
		out := make([]board.Task, len(ts))
		for i, t := range ts {
			t.Title, t.Conv = ui.SafeLine(t.Title), ui.SafeLine(t.Conv)
			out[i] = t
		}
		return out
	}
	rev := board.Rev(notes)
	if len(notes) > BoardNotesMax {
		notes, cut = notes[:BoardNotesMax], true
	}
	return BoardView{Key: key, Doing: clean(s.Doing), Next: clean(s.Next), Done: clean(s.Done),
		Open: s.Open, Todo: s.Todo, All: s.All, Notes: ui.SafeText(string(notes)), NotesRaw: string(notes), NotesRev: rev, NotesCut: cut}
}

// BoardOf reads board key of st (an empty board when it has none).
func BoardOf(st board.Store, key string) (BoardView, error) {
	f, err := st.Load(key)
	if err != nil {
		return BoardView{Key: key}, err
	}
	notes, cut, err := st.Notes(key, 0)
	if err != nil {
		return BoardView{Key: key}, err
	}
	return boardView(key, f, notes, cut), nil
}
