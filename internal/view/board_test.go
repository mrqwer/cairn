package view_test

import (
	"context"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

func TestHomeCarriesTheBoard(t *testing.T) {
	f := homeFake()
	f.Boards = map[string]view.BoardView{"api": {Key: "api", Open: 2}}
	s, err := view.Load(context.Background(), f, view.ScreenHome, view.Params{})
	if err != nil {
		t.Fatal(err)
	}
	if b := s.Home.Projects[0].Board; b == nil || b.Open != 2 {
		t.Fatalf("board: %+v", b)
	}
}

func TestRealSourceBoard(t *testing.T) {
	state := t.TempDir()
	st := board.Store{Dir: board.Dir(state)}
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	if _, err := st.Update("api", func(f *board.File) (string, error) {
		for i, title := range []string{"one", "two", "three"} {
			tk, _ := f.Add(title, "", at)
			if i == 1 {
				_, _ = f.SetStatus(tk.ID, board.Done, at)
			}
		}
		_, err := f.SetStatus("3", board.Doing, at)
		return "x", err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetNotes("api", "x", func([]byte) ([]byte, error) { return []byte("<b>hi</b>\x1b]52;c;x\x07\n"), nil }); err != nil {
		t.Fatal(err)
	}
	src := view.NewSource(view.Env{Dirs: xdg.Dirs{State: state}, Root: fsx.Root{Dir: "/"}})
	b, err := src.Board(context.Background(), "api")
	if err != nil {
		t.Fatal(err)
	}
	if b.Open != 2 || len(b.Doing) != 1 || len(b.Next) != 1 || len(b.Done) != 1 || b.Next[0].Title != "one" {
		t.Fatalf("board: %+v", b)
	}
	for _, r := range b.Next[0].Title + b.Notes {
		if r == 0x1b || r == 0x07 {
			t.Fatalf("control character kept: %q %q", b.Next[0].Title, b.Notes)
		}
	}
	if b.Notes == "" || b.NotesCut {
		t.Fatalf("notes: %q %v", b.Notes, b.NotesCut)
	}
	if e, err := src.Board(context.Background(), "web"); err != nil || e.All != 0 {
		t.Fatalf("missing board: %+v %v", e, err)
	}
}
