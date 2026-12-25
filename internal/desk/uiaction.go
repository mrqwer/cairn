package desk

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// The desk's actions (POST /ui/action/{id}): what the page's buttons run.
// GET /ui/action/{id} is the preview the page shows first: what it will do,
// in words. Each run ends at once; its outcome is a job (ui.go).

const (
	actNew           = "agents.new"
	actResume        = "agents.resume"
	actStop          = "agents.stop"
	actProjectAdd    = "project.add"
	actProjectRemove = "project.remove"
)

var errNoHost = errors.New("no terminal session host")

// rootFS reads files without a root prefix.
var rootFS = fsx.Root{}

// uiPreviewDoc is the page's preview of an action.
type uiPreviewDoc struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Command  string `json:"command"`
	Refuse   string `json:"refuse,omitempty"`
	Destroys bool   `json:"destructive"`
}

// action is one validated action, ready to run.
type action struct {
	label, command string
	destroys       bool
	run            func() (open string, lines []string, err error)
}

// actionOf validates id with params q into an action.
func (s *Server) actionOf(r *http.Request, id string, q url.Values) (action, error) {
	get := func(k string) string {
		if v := q[k]; len(v) == 1 {
			return strings.TrimSpace(v[0])
		}
		return ""
	}
	project := func() (Project, error) {
		p, ok := s.projectByUI(get("project"))
		if !ok {
			return Project{}, errors.New("parameter project: no such project")
		}
		return p, nil
	}
	conv := func() (convRow, error) { return s.rowOf(r.Context(), get("conv")) }
	switch id {
	case actNew:
		p, err := project()
		if err != nil {
			return action{}, err
		}
		tool, acct, model := get("tool"), get("account"), get("model")
		if tool != "claude" && tool != "codex" {
			return action{}, errors.New("parameter tool: claude or codex")
		}
		on := ""
		if acct != "" && acct != "main" {
			on = " on account " + acct
		}
		return action{label: "New " + tool + " conversation", command: "start " + tool + on + " in " + p.Path, run: func() (string, []string, error) {
			ss, err := s.sess.start(p, tool, "", model, acct)
			if err != nil {
				return "", nil, err
			}
			return ss.Key, []string{"started " + tool + " in " + p.Path}, nil
		}}, nil
	case actResume:
		row, err := conv()
		if err != nil {
			return action{}, err
		}
		switch {
		case row.sess != nil && row.c.State != "stopped", row.host != nil:
			return action{label: "Open", command: "open " + row.c.Label, run: func() (string, []string, error) {
				return row.c.ID, []string{"already running"}, nil
			}}, nil
		case row.saved == nil && row.sess == nil:
			return action{}, errors.New("this conversation cannot be resumed")
		}
		tool, native, acct, p := row.c.Tool, row.native, row.c.Account, row.project
		if row.sess != nil {
			acct = row.sess.Account
		}
		if native == "" || p.ID == "" {
			return action{}, errors.New("this conversation has no saved id to resume")
		}
		return action{label: "Resume", command: "resume " + tool + " " + native + " in " + p.Path, run: func() (string, []string, error) {
			ss, err := s.sess.start(p, tool, native, "", acct)
			if err != nil {
				return "", nil, err
			}
			if row.sess != nil {
				_ = s.sess.stop(row.sess) // the ended one: its row is the new one now
			}
			return ss.Key, []string{"resumed " + native}, nil
		}}, nil
	case actStop:
		row, err := conv()
		if err != nil {
			return action{}, err
		}
		if row.sess == nil {
			return action{}, errors.New("only a conversation the desk started can be stopped here; end a terminal one in its terminal")
		}
		if row.c.State == "stopped" {
			return action{}, errors.New("this conversation is not running")
		}
		return action{label: "Stop", command: "stop " + row.c.Label, destroys: true, run: func() (string, []string, error) {
			return "", []string{"stopped"}, s.sess.end(row.sess)
		}}, nil
	case actProjectAdd:
		path := get("path")
		return action{label: "Add project", command: "add the folder " + path, run: func() (string, []string, error) {
			p, err := s.store.add(path, s.now())
			if err != nil {
				return "", nil, err
			}
			return "", []string{"added " + p.Path}, nil
		}}, nil
	case actProjectRemove:
		p, err := project()
		if err != nil {
			return action{}, err
		}
		return action{label: "Remove project", command: "remove " + p.Path + " from the desk (the folder stays)", destroys: true, run: func() (string, []string, error) {
			for _, si := range s.sess.list(p.ID) {
				if si.Running {
					return "", nil, errors.New("stop this project's conversations first")
				}
			}
			return "", []string{"removed " + p.Path}, s.store.remove(p.ID)
		}}, nil
	case "todo.add", "todo.start", "todo.done", "todo.reopen", "todo.edit", "todo.rm":
		p, err := project()
		if err != nil {
			return action{}, err
		}
		bs, ok := s.board.(boardStore)
		if !ok {
			return action{}, fmt.Errorf("the board is not available: %v", s.boardErr)
		}
		tid, title := board.NormID(get("id")), get("title")
		if id != "todo.add" && tid == "" {
			return action{}, errors.New("parameter id: want a task id")
		}
		if id == "todo.add" || id == "todo.edit" {
			if err := board.CheckTitle(title); err != nil {
				return action{}, fmt.Errorf("parameter title: %w", err)
			}
		}
		verb := strings.TrimPrefix(id, "todo.")
		return action{label: "Task " + verb, command: "todo " + verb + " " + strings.TrimSpace(tid+" "+title), destroys: id == "todo.rm", run: func() (string, []string, error) {
			_, err := bs.s.Update(p.ID, func(f *board.File) (string, error) {
				now := time.Now()
				var err error
				switch id {
				case "todo.add":
					var t board.Task
					t, err = f.Add(title, "", now)
					return "add " + t.ID, err
				case "todo.start":
					_, err = f.SetStatus(tid, board.Doing, now)
				case "todo.done":
					_, err = f.SetStatus(tid, board.Done, now)
				case "todo.reopen":
					_, err = f.SetStatus(tid, board.Todo, now)
				case "todo.edit":
					_, err = f.Edit(tid, title, now)
				case "todo.rm":
					_, err = f.Remove(tid)
				}
				return verb + " " + tid, err
			})
			return "", nil, err
		}}, nil
	}
	return action{}, fmt.Errorf("cairn-desk does not run %s", ui.SafeLine(id))
}

// uiPreview answers GET /ui/action/{id}?…: what the action will do.
func (s *Server) uiPreview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a, err := s.actionOf(r, id, r.URL.Query())
	if err != nil {
		uiError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, uiPreviewDoc{ID: id, Label: ui.SafeLine(a.label), Command: ui.SafeLine(a.command), Destroys: a.destroys})
}

// uiRun answers POST /ui/action/{id} (its parameters in the form): the job.
func (s *Server) uiRun(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		uiError(w, http.StatusBadRequest, errors.New("an action takes its parameters from the form only"))
		return
	}
	a, err := s.actionOf(r, r.PathValue("id"), formOf(r))
	if err != nil {
		uiError(w, http.StatusBadRequest, err)
		return
	}
	open, lines, err := a.run()
	s.ui.changed()
	j := s.ui.done(s.now(), a.command, err, lines...)
	if err == nil {
		j.Open = open
	}
	writeJSON(w, http.StatusOK, j)
}

// uiNote answers POST /ui/note (project, base, text): the project's notes,
// unless they changed since the page read them (base: their revision).
func (s *Server) uiNote(w http.ResponseWriter, r *http.Request) {
	f := formOf(r)
	base, text := one(f, "base"), strings.ReplaceAll(one(f, "text"), "\r\n", "\n")
	p, ok := s.projectByUI(one(f, "project"))
	bs, bok := s.board.(boardStore)
	switch {
	case !ok:
		uiError(w, http.StatusBadRequest, errors.New("parameter project: no such project"))
		return
	case !board.ValidRev(base):
		uiError(w, http.StatusBadRequest, errors.New("parameter base: want the notes revision the page shows"))
		return
	case !bok:
		uiError(w, http.StatusServiceUnavailable, fmt.Errorf("the board is not available: %v", s.boardErr))
		return
	}
	if err := board.CheckNotes([]byte(text)); err != nil {
		uiError(w, http.StatusBadRequest, fmt.Errorf("parameter text: %w", err))
		return
	}
	stale := false
	_, err := bs.s.SetNotes(p.ID, "notes", func(old []byte) ([]byte, error) {
		if board.Rev(old) != base {
			stale = true
			return nil, errors.New("the notes changed since you opened them; your text is kept")
		}
		return []byte(text), nil
	})
	s.ui.changed()
	j := s.ui.done(s.now(), "save the notes of "+p.Name, err)
	if stale {
		j.Code = 3
	}
	writeJSON(w, http.StatusOK, j)
}
