package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// TestUINoteCyrillicBody: Russian notes cost 6 bytes a character once
// URL-encoded; POST /ui/note has its own body cap (3×MaxNotes + 1 KiB),
// so notes up to MaxNotes save from the phone, while every other route
// keeps the 64 KiB cap.
func TestUINoteCyrillicBody(t *testing.T) {
	if noteMaxBody < 3*board.MaxNotes+1<<10 {
		t.Fatalf("noteMaxBody %d", noteMaxBody)
	}
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, needsFake(), f)
	rev := board.Rev(nil)
	text := strings.Repeat("Заметка про пул соединений\n", 2400) // ~120 KiB of UTF-8, ~360 KiB encoded
	resp, body := l.post(t, "/ui/note", url.Values{"project": {"api"}, "base": {rev}, "text": {text}})
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil {
		t.Fatalf("cyrillic note: %d %s", resp.StatusCode, body)
	}
	waitAppJob(t, l, job.ID)
	if b, _ := os.ReadFile(filepath.Join(f.dir, "stdin")); string(b) != text {
		t.Fatalf("stdin: %d bytes", len(b))
	}
	// The phone must read the 413, not a reset of its upload: repeated,
	// since the reset was a race.
	over := url.Values{"project": {"api"}, "base": {rev}, "text": {strings.Repeat("я", noteMaxBody/6+10)}}
	for i := range 50 {
		if resp, _ := l.post(t, "/ui/note", over); resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("over the note cap (try %d): %d", i, resp.StatusCode)
		}
	}
	if resp, _ := l.post(t, "/ui/prompt", url.Values{"conv": {strings.Repeat("x", 70<<10)}}); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("another route over 64 KiB: %d", resp.StatusCode)
	}
}

// TestUINoteBase: the page's notes revision goes to cairn note as
// --base; a missing or malformed one runs nothing.
func TestUINoteBase(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, needsFake(), f)
	rev := board.Rev([]byte("old\n"))
	resp, body := l.post(t, "/ui/note", url.Values{"project": {"api"}, "base": {rev}, "text": {"new\n"}})
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil || job.Command != "cairn note api --stdin --base "+rev {
		t.Fatalf("note: %d %s", resp.StatusCode, body)
	}
	waitAppJob(t, l, job.ID)
	for name, form := range map[string]url.Values{
		"no base":  {"project": {"api"}, "text": {"x"}},
		"bad base": {"project": {"api"}, "text": {"x"}, "base": {"--yes"}},
		"2 bases":  {"project": {"api"}, "text": {"x"}, "base": {rev, rev}},
	} {
		if resp, body := l.post(t, "/ui/note", form); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	if runs := f.runs(); !slices.Equal(runs, []string{"note api --stdin --base " + rev}) {
		t.Fatalf("ran %q", runs)
	}
}

// TestStateCarriesRawNotesAndRev: the page gets the notes as written
// (its editor starts from them) and their revision.
func TestStateCarriesRawNotesAndRev(t *testing.T) {
	f := dataFake()
	f.Boards = map[string]view.BoardView{"api": {Key: "api", Notes: "ab\n", NotesRaw: "a\tb\n", NotesRev: "0123456789abcdef"}}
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
		if p.ID == "api" {
			if p.Board == nil || p.Board.Notes != "a\tb\n" || p.Board.NotesRev != "0123456789abcdef" {
				t.Fatalf("board %+v", p.Board)
			}
			return
		}
	}
	t.Fatal("no api")
}

// TestBoardJSKnowsTheNoteCap: the page refuses, with a message, notes
// whose encoded form would pass the route's cap (the same number).
func TestBoardJSKnowsTheNoteCap(t *testing.T) {
	b, err := staticFS.ReadFile("static/js/board.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"NOTE_BODY_MAX = " + strconv.Itoa(noteMaxBody), "NOTES_MAX = " + strconv.Itoa(board.MaxNotes), "notes changed elsewhere"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("board.js lacks %q", want)
		}
	}
}

// TestBoardPanelKeepsTyping: the board's rebuild signature leaves out the
// conversations (their ages change every minute: a rebuild interrupted
// typing on the phone), the panel is not rebuilt while one of its fields
// has the focus, and the task-title form keeps a draft.
func TestBoardPanelKeepsTyping(t *testing.T) {
	b, err := staticFS.ReadFile("static/js/board.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	i := strings.Index(js, "const sig = JSON.stringify(")
	if i < 0 {
		t.Fatal("no signature")
	}
	sig := js[i : i+strings.Index(js[i:], "\n")]
	for _, bad := range []string{"age(", "convOf", "convs"} {
		if strings.Contains(sig, bad) {
			t.Errorf("signature holds %q: %s", bad, sig)
		}
	}
	for _, want := range []string{"sig === B.sig || typing()", "B.convs.replaceWith(", "B.editDraft = v", "titleForm(B.editDraft,"} {
		if !strings.Contains(js, want) {
			t.Errorf("board.js lacks %q", want)
		}
	}
}
