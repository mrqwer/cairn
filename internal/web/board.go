package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/board"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
)

// The project board on the web (docs/guide/board.md): /ui/state carries
// each project's board; its actions are cairn todo (the allowlist) and
// POST /ui/note, which saves the notes with cairn note <p> --stdin.

type uiTask struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	At     int64  `json:"at"` // done: when; else last change (Unix ms)
	Conv   string `json:"conv,omitempty"`
}

type uiBoard struct {
	Open     int      `json:"open"`
	Todo     int      `json:"todo"`
	All      int      `json:"all"`
	Doing    []uiTask `json:"doing"`
	Next     []uiTask `json:"next"`
	Done     []uiTask `json:"done"`
	Notes    string   `json:"notes"` // as written: the page sets it as text, never markup
	NotesRev string   `json:"notesRev"`
	NotesCut bool     `json:"notesCut"`
}

func uiTasks(ts []board.Task) []uiTask {
	out := make([]uiTask, 0, len(ts))
	for _, t := range ts {
		at := t.Updated
		if t.DoneAt != nil {
			at = *t.DoneAt
		}
		out = append(out, uiTask{ID: t.ID, Title: line(t.Title), Status: t.Status, At: unixMs(at), Conv: line(t.Conv)})
	}
	return out
}

// boardOf is b as the page gets it (nil: none).
func boardOf(b *view.BoardView) *uiBoard {
	if b == nil {
		return nil
	}
	return &uiBoard{Open: b.Open, Todo: b.Todo, All: b.All, Doing: uiTasks(b.Doing), Next: uiTasks(b.Next), Done: uiTasks(b.Done),
		Notes: b.NotesRaw, NotesRev: b.NotesRev, NotesCut: b.NotesCut}
}

// noteSpec is POST /ui/note's parameter besides the text.
var noteSpec = ActionSpec{ID: view.ActionNoteEdit, Params: []ParamSpec{{Name: "project", Kind: ParamProject}}}

// uiNote answers POST /ui/note (project, base, text): it saves a
// project's notes by running cairn note <project> --stdin --base <base>
// as a job with the text as its stdin; the argv is fixed and the text
// never reaches it. base is the notes revision the page edited: notes
// changed since are not overwritten (the job exits 3 and the page keeps
// the draft). The page shows that command on its Save button. A write: read-only, Origin,
// Sec-Fetch-Site and the CSRF field are checked by the middleware.
func (s *Server) uiNote(w http.ResponseWriter, r *http.Request) {
	if !s.uiGate(w) {
		return
	}
	form := formOf(r)
	texts, bases := form["text"], form["base"]
	delete(form, "text")
	delete(form, "base")
	if len(bases) != 1 || !board.ValidRev(bases[0]) {
		jsonError(w, http.StatusBadRequest, view.WebBadParam("base", "want the notes revision the page shows"), "")
		return
	}
	if len(texts) != 1 {
		jsonError(w, http.StatusBadRequest, view.WebBadParam("text", "want one text"), "")
		return
	}
	text := strings.ReplaceAll(texts[0], "\r\n", "\n")
	if err := board.CheckNotes([]byte(text)); err != nil {
		jsonError(w, http.StatusBadRequest, view.WebBadParam("text", err.Error()), "")
		return
	}
	if ui.SafeText(text) != text {
		jsonError(w, http.StatusBadRequest, view.WebBadParam("text", "holds a control character"), "")
		return
	}
	p, err := ValidateParams(r.Context(), noteSpec, form, s.d.Source)
	if err != nil {
		jsonError(w, http.StatusBadRequest, line(err.Error()), "")
		return
	}
	job, err := s.d.Runner.StartInput(s.jobCtx, []string{"note", p["project"], "--stdin", "--base", bases[0]}, []byte(text))
	switch {
	case errors.Is(err, run.ErrBusy), errors.Is(err, run.ErrBinaryChanged):
		jsonError(w, http.StatusConflict, line(err.Error()), "")
		return
	case err != nil:
		s.errLog.Printf("note: %v", err)
		jsonError(w, http.StatusInternalServerError, view.WebServerError, "")
		return
	}
	writeJSON(w, http.StatusOK, s.uiJobOf(job))
}
