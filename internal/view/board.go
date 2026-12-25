package view

import (
	"context"
	"sync"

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

// Board reads board key (an empty board when it has none).
func (s realSource) Board(_ context.Context, key string) (BoardView, error) {
	return BoardOf(board.Store{Root: s.e.Root, Dir: board.Dir(s.e.Dirs.State)}, key)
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

// BoardKey is hp's board key: an implicit project's is that of its root
// as found (rawRoot, Root before it was made printable), symlinks
// resolved by board.KeyOf as the CLI resolves its directory.
func BoardKey(hp HomeProject) string {
	if hp.Implicit {
		root := hp.rawRoot
		if root == "" {
			root = hp.Root
		}
		return board.KeyOf("", root)
	}
	return hp.ID
}

// loadBoards reads the board of every project of h, side by side; a
// board that cannot be read is left out.
func loadBoards(ctx context.Context, src Source, h *Home) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, gitAtOnce)
	for _, ps := range [][]HomeProject{h.Projects, h.Implicit} {
		for i := range ps {
			hp := &ps[i]
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if b, err := src.Board(ctx, BoardKey(*hp)); err == nil {
					hp.Board = &b
				} else if ctx.Err() == nil {
					hp.BoardErr = ui.SafeLine(err.Error())
				}
			}()
		}
	}
	wg.Wait()
}
