package tui_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/ui/term"
	"github.com/mrqwer/cairn/v4/internal/ui/tui"
	"github.com/mrqwer/cairn/v4/internal/view"
)

func boardModel(t *testing.T) (*tui.Model, *clock) {
	t.Helper()
	f := dataFake()
	done := t0.Add(-24 * time.Hour)
	f.Boards = map[string]view.BoardView{"api": {Key: "api", Open: 2, Todo: 1, All: 3,
		Doing: []board.Task{{ID: "1", Title: "pool sizing", Status: board.Doing}},
		Next:  []board.Task{{ID: "2", Title: "-retry budget", Status: board.Todo}},
		Done:  []board.Task{{ID: "3", Title: "ship login", Status: board.Done, DoneAt: &done}},
		Notes: "# api\nkeep the pool at 8\n"}}
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}), Tools: []string{"claude"}})
	run(t, m, c, m.Init())
	onProject(t, m, c, "api")
	return m, c
}

func TestBoardPreviewKeysAndPalette(t *testing.T) {
	m, c := boardModel(t)
	contains(t, frame(m, 160, 40), "doing:  #1 pool sizing", "next:  #2 -retry budget", "done:  #3 ship login", "notes:  # api", "keep the pool at 8")

	// T asks for the title; the title follows "--".
	keys(t, m, c, typed("T")...)
	contains(t, frame(m, 120, 40), "Add task")
	keys(t, m, c, key(term.KeyEnter))
	contains(t, frame(m, 120, 40), view.TitleEmpty)
	m.Key(term.Key{Code: term.KeyPaste, Paste: "-write docs"})
	e := keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(e.Run.Argv, []string{"todo", "add", "api", "--", "-write docs"}) {
		t.Fatalf("T: %+v", e.Run)
	}

	// E hands the terminal to cairn note.
	e = keys(t, m, c, typed("E")...)
	if e.Run == nil || e.Run.Mode != view.ModeHandoff || !slices.Equal(e.Run.Argv, []string{"note", "api"}) {
		t.Fatalf("E: %+v", e.Run)
	}

	// The palette starts, finishes, reopens; done runs at once.
	keys(t, m, c, key(term.KeyCtrlP))
	contains(t, frame(m, 160, 40), "mark task done · #1 pool sizing", "start task · #2 -retry budget", "reopen task · #3 ship login")
	keys(t, m, c, typed("mark task done")...)
	e = keys(t, m, c, key(term.KeyEnter))
	if e.Run == nil || !slices.Equal(e.Run.Argv, []string{"todo", "done", "api/1"}) {
		t.Fatalf("palette done: %+v", e.Run)
	}
}

// TestBoardPreviewHints: an empty board names the command that adds a
// task (-p), and a board that cannot be read says so instead of
// vanishing.
func TestBoardPreviewHints(t *testing.T) {
	f := dataFake()
	f.BoardErrs = map[string]error{"api": errors.New("board api: invalid character 'x'")}
	c := &clock{t: t0}
	m := tui.New(f, tui.Options{Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}), Tools: []string{"claude"}})
	run(t, m, c, m.Init())
	onProject(t, m, c, "api")
	contains(t, frame(m, 160, 40), "board:  cannot be read", "cairn todo ls api")

	f.BoardErrs = nil
	f.Boards = map[string]view.BoardView{"api": {Key: "api"}}
	m = tui.New(f, tui.Options{Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}), Tools: []string{"claude"}})
	run(t, m, c, m.Init())
	onProject(t, m, c, "api")
	contains(t, frame(m, 200, 40), "T adds one · cairn todo add -p api <title>")
}
