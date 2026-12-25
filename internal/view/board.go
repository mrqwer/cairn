package view

import (
	"context"
	"sync"

	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// The project board in the views (docs/guide/board.md): a project's
// doing and next tasks, the last done, and its notes.




// Board reads board key (an empty board when it has none).
func (s realSource) Board(_ context.Context, key string) (BoardView, error) {
	return BoardOf(board.Store{Root: s.e.Root, Dir: board.Dir(s.e.Dirs.State)}, key)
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
