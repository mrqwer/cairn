package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/board"
)

func todoLs(t *testing.T, args ...string) []todoJSON {
	t.Helper()
	var out []todoJSON
	s := mustRun(t, "", append([]string{"todo", "ls", "--json"}, args...)...)
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("json: %v\n%s", err, s)
	}
	return out
}

func boardEnv(t *testing.T) (dir, repo string) {
	t.Helper()
	dir, repo, _ = taskTestEnv(t)
	old := boardNow
	boardNow = func() time.Time { return time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { boardNow = old })
	return dir, repo
}

func TestTodoLifecycleAndUndo(t *testing.T) {
	_, repo := boardEnv(t)
	t.Chdir(repo)
	if out := mustRun(t, "", "todo", "add", "write", "the", "docs"); out != "added api#1: write the docs\n" {
		t.Fatalf("add: %q", out)
	}
	if out := mustRun(t, "", "todo", "add", "api", "--conv", "conv-1", "--", "-c"); !strings.Contains(out, "added api#2: -c") {
		t.Fatalf("add with a project: %q", out)
	}
	if out := mustRun(t, "", "todo", "start", "1"); out != "api#1: todo → doing  write the docs\n" {
		t.Fatalf("start: %q", out)
	}
	mustRun(t, "", "todo", "done", "api/#1")
	mustRun(t, "", "todo", "edit", "2", "fix", "login")
	b := todoLs(t)
	if len(b) != 1 || b[0].Project != "api" || b[0].Open != 1 || len(b[0].Tasks) != 1 || b[0].Tasks[0].Title != "fix login" || b[0].Tasks[0].Conv != "conv-1" {
		t.Fatalf("ls: %+v", b)
	}
	if all := todoLs(t, "--all"); len(all[0].Tasks) != 2 || all[0].Tasks[0].Status != board.Done || all[0].Tasks[0].DoneAt == nil {
		t.Fatalf("ls --all: %+v", all)
	}
	if out := mustRun(t, "", "todo", "rm", "2"); !strings.Contains(out, "removed api#2: fix login (cairn undo brings it back)") {
		t.Fatalf("rm: %q", out)
	}
	// Every change is a history event; undo brings the task back.
	evs := histEvents(t)
	if len(evs) < 5 || evs[0].Kind != board.KindTask || evs[0].Summary != "todo rm api#2" {
		t.Fatalf("history: %+v", evs[0])
	}
	mustRun(t, "", "undo")
	if b := todoLs(t); len(b[0].Tasks) != 1 || b[0].Tasks[0].ID != "2" {
		t.Fatalf("after undo: %+v", b)
	}
	st, err := os.Stat(filepath.Join(testDirs(t).State, "board", "api.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode after undo: %v %v", st.Mode().Perm(), err)
	}
	text := mustRun(t, "", "todo", "ls", "--all")
	for _, want := range []string{"api  (1 open)", "#1    done   write the docs", "#2    todo   fix login"} {
		if !strings.Contains(text, want) {
			t.Fatalf("ls text lacks %q:\n%s", want, text)
		}
	}
}

func TestTodoErrors(t *testing.T) {
	_, repo := boardEnv(t)
	t.Chdir(t.TempDir())
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"todo", "add", "x"}, "no project contains"},
		{[]string{"todo", "add", "-p", "api", strings.Repeat("x", 201)}, "at most 200"},
		{[]string{"todo", "done", "9"}, "no task 9"},
		{[]string{"todo", "ls", "nope"}, `no project "nope"`},
		{[]string{"todo", "add", "-p", "api", "t", "--conv", "a b"}, "not a conversation id"},
		{[]string{"note", "api", "--print", "--stdin"}, "exclude each other"},
	} {
		out, err := runHost(t, "", c.args...)
		if err == nil || !strings.Contains(out+err.Error(), c.want) {
			t.Errorf("%v: %v %q, want %q", c.args, err, out, c.want)
		}
	}
	// Outside a project, ls lists every board with open tasks.
	mustRun(t, "", "todo", "add", "-p", "api", "one")
	if b := todoLs(t); len(b) != 1 || b[0].Key != "api" {
		t.Fatalf("ls outside: %+v", b)
	}
	// The same id on two boards is ambiguous outside both.
	other := filepath.Join(filepath.Dir(repo), "web")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	addProject(t, "web", other)
	mustRun(t, "", "todo", "add", "web", "--", "two")
	if out, err := runHost(t, "", "todo", "done", "1"); err == nil || !strings.Contains(err.Error(), "api/1, web/1") {
		t.Fatalf("ambiguous: %v %q", err, out)
	}
	mustRun(t, "", "todo", "done", "web/1")
}

func TestTodoImplicitRepo(t *testing.T) {
	boardEnv(t)
	repo := filepath.Join(t.TempDir(), "loose")
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "init", "-q")
	t.Chdir(filepath.Join(repo, "sub"))
	mustRun(t, "", "todo", "add", "loose", "end")
	b := todoLs(t)
	real, _ := filepath.EvalSymlinks(repo)
	if len(b) != 1 || b[0].Root != real || b[0].Key != board.KeyOf("", real) || b[0].Tasks[0].Title != "loose end" {
		t.Fatalf("implicit: %+v", b)
	}
	if out := mustRun(t, "", "note", "--append", "first line"); !strings.Contains(out, "saved the notes of "+real) {
		t.Fatalf("note: %q", out)
	}
}

func TestNoteAppendStdinPrintEditUndo(t *testing.T) {
	_, repo := boardEnv(t)
	t.Chdir(repo)
	mustRun(t, "", "note", "--append", "# api")
	mustRun(t, "", "note", "api", "--append", "- pool size is 20")
	if out := mustRun(t, "", "note", "--print"); out != "# api\n- pool size is 20\n" {
		t.Fatalf("print: %q", out)
	}
	if out := mustRun(t, "", "note", "api", "--stdin"); !strings.Contains(out, "saved the notes of api (0 bytes)") {
		// empty stdin replaces with nothing
		t.Fatalf("stdin empty: %q", out)
	}
	mustRun(t, "line one\r\nline two\n", "note", "api", "--stdin")
	if out := mustRun(t, "", "note", "--print"); out != "line one\nline two\n" {
		t.Fatalf("stdin: %q", out)
	}
	if out, err := runHost(t, strings.Repeat("x", board.MaxNotes+1), "note", "--stdin"); err == nil {
		t.Fatalf("over 256 KiB accepted: %q", out)
	}
	runEditor = func(argv []string) error {
		p := argv[len(argv)-1]
		b, _ := os.ReadFile(p)
		return os.WriteFile(p, append(b, "edited\n"...), 0o600)
	}
	t.Setenv("VISUAL", "myed")
	if out := mustRun(t, "", "note"); !strings.Contains(out, "saved the notes of api") {
		t.Fatalf("edit: %q", out)
	}
	if out := mustRun(t, "", "note", "--print"); out != "line one\nline two\nedited\n" {
		t.Fatalf("after edit: %q", out)
	}
	if evs := histEvents(t); evs[0].Kind != board.KindNote {
		t.Fatalf("history: %+v", evs[0])
	}
	mustRun(t, "", "undo")
	if out := mustRun(t, "", "note", "--print"); out != "line one\nline two\n" {
		t.Fatalf("after undo: %q", out)
	}
	// Terminal escapes in the notes never reach the terminal.
	mustRun(t, "\x1b]52;c;aGk=\x07ok\n", "note", "--stdin")
	if out := mustRun(t, "", "note", "--print"); strings.ContainsRune(out, 0x1b) {
		t.Fatalf("escape printed: %q", out)
	}
}

func TestBoardInHelp(t *testing.T) {
	boardEnv(t)
	out := mustRun(t, "", "--help")
	if !strings.Contains(out, "todo") || !strings.Contains(out, "note") {
		t.Fatalf("help lacks the board:\n%s", out)
	}
}
