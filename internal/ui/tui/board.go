package tui

import (
	"strings"

	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/ui/term"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// The project board in the terminal UI (docs/guide/board.md): a
// project's preview shows its tasks and notes; T adds a task, E edits the
// notes, the palette starts, finishes, reopens, renames and removes.

// boardNoteLines bounds the notes lines a preview shows.
const boardNoteLines = 12

// boardAdd is T: the add-task form of the selected project.
func (m *Model) boardAdd() Effect {
	hp, ok := m.selProject()
	if !ok {
		m.footer, m.warn = view.NoProject, true
		return Effect{}
	}
	return m.run(view.TodoAddAction(hp.ID))
}

// boardNotes is E: the selected project's notes in $EDITOR (cairn note,
// with the terminal).
func (m *Model) boardNotes() Effect {
	hp, ok := m.selProject()
	if !ok {
		m.footer, m.warn = view.NoProject, true
		return Effect{}
	}
	return m.run(view.NoteEditAction(hp.ID))
}

// boardForm opens the title form of an add or edit; false for another
// action.
func (m *Model) boardForm(a view.Action) bool {
	if a.ID != view.ActionTodoAdd && a.ID != view.ActionTodoEdit {
		return false
	}
	m.form = &form{title: a.Label, act: a, titled: true, fields: []field{{label: view.FieldTitle, text: true}}}
	m.mode = modeForm
	return true
}

// boardPalette is the palette's board entries of project hp: add a task
// (T), edit the notes (E), then the task actions.
func (m *Model) boardPalette(hp view.HomeProject, add func(a view.Action, object, key string)) {
	add(view.TodoAddAction(hp.ID), hp.ID, view.KeyTodoAdd)
	add(view.NoteEditAction(hp.ID), hp.ID, view.KeyNoteEdit)
	as, objs := view.BoardActions(hp.ID, hp.Board)
	for i, a := range as {
		add(a, objs[i], "")
	}
}

// boardLines are the board part of a project's preview: in progress,
// next, the last done with their dates, and the notes' first lines.
func (m *Model) boardLines(hp view.HomeProject, w int) []line {
	b := hp.Board
	if b == nil {
		if hp.BoardErr == "" {
			return nil
		}
		key := hp.ID
		if hp.Implicit {
			key = view.BoardKey(hp)
		}
		return []line{{{"board:  ", m.th.muted}, {"cannot be read · cairn todo ls " + clean(key) + " says why", m.th.warn}}}
	}
	label := func(k string) seg { return seg{k + "  ", m.th.muted} }
	pad := func(k string) seg { return seg{strings.Repeat(" ", ui.Width(k)+2), term.Style{}} }
	var out []line
	group := func(name string, ts []board.Task, when func(board.Task) string) {
		for i, t := range ts {
			k := label(name)
			if i > 0 {
				k = pad(name)
			}
			l := line{k, {"#" + t.ID + " ", m.th.muted}, {clean(t.Title), term.Style{}}}
			if when != nil {
				l = append(l, seg{"  " + when(t), m.th.muted})
			}
			out = append(out, l)
		}
	}
	if b.All == 0 && b.Notes == "" {
		if hp.Implicit { // T and E act on declared projects; here the CLI does, in the repository
			return []line{{label("board:"), {"no tasks yet · in " + clean(hp.Root) + ": cairn todo add <title>", m.th.muted}}}
		}
		return []line{{label("board:"), {"no tasks yet · T adds one · cairn todo add -p " + clean(hp.ID) + " <title>", m.th.muted}}}
	}
	group("doing:", b.Doing, nil)
	group("next:", b.Next, nil)
	if more := b.Todo - len(b.Next); more > 0 {
		out = append(out, line{pad("next:"), {"+" + ui.Plural(more, "more todo", "more todos"), m.th.muted}})
	}
	group("done:", b.Done, func(t board.Task) string {
		if t.DoneAt == nil {
			return ""
		}
		return t.DoneAt.Local().Format("Jan 2")
	})
	if b.Notes != "" {
		ls := strings.Split(strings.TrimRight(b.Notes, "\n"), "\n")
		for i, nl := range ls {
			if i == boardNoteLines {
				out = append(out, line{pad("notes:"), {"… E edits all " + ui.Plural(len(ls), "line", "lines"), m.th.muted}})
				break
			}
			k := label("notes:")
			if i > 0 {
				k = pad("notes:")
			}
			out = append(out, line{k, {ui.Truncate(cleanCode(nl), max(w-9, 10)), term.Style{}}})
		}
	}
	return out
}
