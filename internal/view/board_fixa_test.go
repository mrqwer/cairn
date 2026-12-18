package view_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/board"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// TestBoardViewRawNotesAndRev: the view keeps the notes as written (the
// web edits those) besides the sanitised text, and their revision.
func TestBoardViewRawNotesAndRev(t *testing.T) {
	state := t.TempDir()
	st := board.Store{Dir: board.Dir(state)}
	raw := "a\tb \x1b[1mbold\n"
	if _, err := st.SetNotes("api", "x", func([]byte) ([]byte, error) { return []byte(raw), nil }); err != nil {
		t.Fatal(err)
	}
	src := view.NewSource(view.Env{Dirs: xdg.Dirs{State: state}, Root: fsx.Root{Dir: "/"}})
	b, err := src.Board(context.Background(), "api")
	if err != nil {
		t.Fatal(err)
	}
	if b.NotesRaw != raw || b.NotesRev != board.Rev([]byte(raw)) || strings.ContainsRune(b.Notes, 0x1b) {
		t.Fatalf("raw %q rev %q notes %q", b.NotesRaw, b.NotesRev, b.Notes)
	}
	if e, _ := src.Board(context.Background(), "web"); e.NotesRev != board.Rev(nil) {
		t.Fatalf("empty rev %q", e.NotesRev)
	}
}

// TestBoardKeyResolvesSymlinks: an implicit project seen through a
// symlinked cwd has the board key the CLI computes from the real root.
func TestBoardKeyResolvesSymlinks(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(real)
	if got := view.BoardKey(view.HomeProject{ID: "real", Root: link, Implicit: true}); got != board.KeyOf("", resolved) {
		t.Fatalf("key %q", got)
	}
}

// TestHomeMarksUnreadableBoard: a board that cannot be read is named on
// its project (the terminal UI shows a hint), not silently dropped.
func TestHomeMarksUnreadableBoard(t *testing.T) {
	f := homeFake()
	f.BoardErrs = map[string]error{"api": errors.New("board api: invalid character")}
	s, err := view.Load(context.Background(), f, view.ScreenHome, view.Params{})
	if err != nil {
		t.Fatal(err)
	}
	if hp := s.Home.Projects[0]; hp.Board != nil || !strings.Contains(hp.BoardErr, "invalid character") {
		t.Fatalf("board %+v err %q", hp.Board, hp.BoardErr)
	}
}
