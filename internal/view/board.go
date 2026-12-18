package view

import (
	"context"
	"sync"

	"github.com/mrqwer/cairn/v3/internal/board"
	"github.com/mrqwer/cairn/v3/internal/ui"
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
// project id, or "~…" for an implicit project).
type BoardView struct {
	Key               string
	Doing, Next, Done []board.Task
	Open, Todo, All   int
	Notes             string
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
	return BoardView{Key: key, Doing: clean(s.Doing), Next: clean(s.Next), Done: clean(s.Done),
		Open: s.Open, Todo: s.Todo, All: s.All, Notes: ui.SafeText(string(notes)), NotesCut: cut}
}

// Board reads board key (an empty board when it has none).
func (s realSource) Board(_ context.Context, key string) (BoardView, error) {
	st := board.Store{Root: s.e.Root, Dir: board.Dir(s.e.Dirs.State)}
	f, err := st.Load(key)
	if err != nil {
		return BoardView{Key: key}, err
	}
	notes, cut, err := st.Notes(key, BoardNotesMax)
	if err != nil {
		return BoardView{Key: key}, err
	}
	return boardView(key, f, notes, cut), nil
}

// BoardKey is hp's board key.
func BoardKey(hp HomeProject) string {
	if hp.Implicit {
		return board.KeyOf("", hp.Root)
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
				}
			}()
		}
	}
	wg.Wait()
}
