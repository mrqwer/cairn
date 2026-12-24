//go:build !windows

package desk

import (
	"time"

	"github.com/mrqwer/cairn/v4/internal/board"
)

// ponytail: once internal/board builds on Windows, drop the build tags and
// board_windows.go.
func newBoard(state string) (Board, error) {
	return boardStore{board.Store{Dir: board.Dir(state)}}, nil
}

type boardStore struct{ s board.Store }

func (b boardStore) Tasks(key string) ([]Task, error) {
	f, err := b.s.Load(key)
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(f.Tasks))
	for _, t := range f.Tasks {
		out = append(out, Task{ID: t.ID, Title: t.Title, Status: t.Status})
	}
	return out, nil
}

func (b boardStore) Add(key, title string) (Task, error) {
	var t board.Task
	_, err := b.s.Update(key, func(f *board.File) (string, error) {
		var err error
		t, err = f.Add(title, "", time.Now())
		return "add " + t.ID, err
	})
	return Task{ID: t.ID, Title: t.Title, Status: t.Status}, err
}

func (b boardStore) SetStatus(key, id, status string) error {
	_, err := b.s.Update(key, func(f *board.File) (string, error) {
		_, err := f.SetStatus(id, status, time.Now())
		return "status " + id, err
	})
	return err
}

func (b boardStore) Remove(key, id string) error {
	_, err := b.s.Update(key, func(f *board.File) (string, error) {
		_, err := f.Remove(id)
		return "remove " + id, err
	})
	return err
}

func (b boardStore) Notes(key string) (string, error) {
	n, _, err := b.s.Notes(key, board.MaxNotes)
	return string(n), err
}

func (b boardStore) SetNotes(key, notes string) error {
	_, err := b.s.SetNotes(key, "notes", func([]byte) ([]byte, error) { return []byte(notes), nil })
	return err
}
