package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/board"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// TestUINoteRunsFixedArgv: POST /ui/note runs exactly
// cairn note <project> --stdin with the text as the job's stdin; bad
// text, an unknown project and read-only run nothing.
func TestUINoteRunsFixedArgv(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, needsFake(), f)
	text := "# api\r\n\n- keep the <b>pool</b> at 8\n--yes"
	rev := board.Rev(nil)
	resp, body := l.post(t, "/ui/note", url.Values{"project": {"api"}, "base": {rev}, "text": {text}})
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil || job.Command != "cairn note api --stdin --base "+rev {
		t.Fatalf("note: %d %s", resp.StatusCode, body)
	}
	waitAppJob(t, l, job.ID)
	if runs := f.runs(); !slices.Equal(runs, []string{"note api --stdin --base " + rev}) {
		t.Fatalf("ran %q", runs)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "stdin")); string(b) != "# api\n\n- keep the <b>pool</b> at 8\n--yes" {
		t.Fatalf("stdin %q", b)
	}
	for name, form := range map[string]url.Values{
		"no text":   {"project": {"api"}, "base": {rev}},
		"two texts": {"project": {"api"}, "text": {"a", "b"}, "base": {rev}},
		"escape":    {"project": {"api"}, "text": {"a\x1b]52;c;eA==\x07b"}, "base": {rev}},
		"NUL":       {"project": {"api"}, "text": {"a\x00b"}, "base": {rev}},
		"unknown":   {"project": {"nope"}, "text": {"hi"}, "base": {rev}},
		"flag":      {"project": {"--yes"}, "text": {"hi"}, "base": {rev}},
		"path":      {"project": {"../x"}, "text": {"hi"}, "base": {rev}},
		"extra":     {"project": {"api"}, "text": {"hi"}, "conv": {"01C1"}, "base": {rev}},
	} {
		if resp, body := l.post(t, "/ui/note", form); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	if resp, _ := l.post(t, "/ui/note", url.Values{"project": {"api"}, "base": {rev}, "text": {strings.Repeat("x", board.MaxNotes+1)}}); resp.StatusCode < 400 {
		t.Errorf("over the notes cap: %d", resp.StatusCode)
	}
	ro := startActions(t, Options{ReadOnly: true}, needsFake(), f)
	if resp, _ := ro.post(t, "/ui/note", url.Values{"project": {"api"}, "base": {rev}, "text": {"hi"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("read-only: %d", resp.StatusCode)
	}
	if runs := f.runs(); len(runs) != 1 {
		t.Fatalf("a refused note ran %q", runs)
	}
}

// TestBoardActionsBuildTodoArgv: the board's web actions run cairn todo
// with the task as <project>/<id> and the title after "--".
func TestBoardActionsBuildTodoArgv(t *testing.T) {
	for _, c := range []struct {
		id   string
		p    map[string]string
		want []string
	}{
		{view.ActionTodoAdd, map[string]string{"project": "api", "title": "-x fix"}, []string{"todo", "add", "api", "--", "-x fix"}},
		{view.ActionTodoEdit, map[string]string{"project": "api", "id": "3", "title": "t"}, []string{"todo", "edit", "api/3", "--", "t"}},
		{view.ActionTodoStart, map[string]string{"project": "api", "id": "3"}, []string{"todo", "start", "api/3"}},
		{view.ActionTodoDone, map[string]string{"project": "api", "id": "3"}, []string{"todo", "done", "api/3"}},
		{view.ActionTodoReopen, map[string]string{"project": "api", "id": "3"}, []string{"todo", "reopen", "api/3"}},
		{view.ActionTodoRm, map[string]string{"project": "api", "id": "3"}, []string{"todo", "rm", "api/3"}},
	} {
		a, err := view.WebAction(t.Context(), needsFake(), c.id, c.p)
		if err != nil || !slices.Equal(a.WebArgv(), c.want) {
			t.Errorf("%s: %q %v, want %q", c.id, a.WebArgv(), err, c.want)
		}
	}
}

// TestStateCarriesTheBoard: /ui/state has each project's board.
func TestStateCarriesTheBoard(t *testing.T) {
	f := dataFake()
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	f.Boards = map[string]view.BoardView{"api": {Key: "api", Open: 1, Todo: 1, All: 2,
		Next: []board.Task{{ID: "2", Title: "<img src=x>", Status: board.Todo, Updated: at}},
		Done: []board.Task{{ID: "1", Title: "ship", Status: board.Done, DoneAt: &at}}, Notes: "# api\n", NotesRaw: "# api\n"}}
	l := start(t, Options{}, f)
	_, body := l.get(t, "/ui/state")
	var st struct {
		Projects []struct {
			ID    string   `json:"id"`
			Board *uiBoard `json:"board"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatal(err)
	}
	for _, p := range st.Projects {
		if p.ID != "api" {
			continue
		}
		if b := p.Board; b == nil || b.Open != 1 || len(b.Next) != 1 || b.Next[0].Title != "<img src=x>" || b.Done[0].At != at.UnixMilli() || b.Notes != "# api\n" {
			t.Fatalf("board: %+v", p.Board)
		}
		return
	}
	t.Fatalf("no api in %s", body)
}
