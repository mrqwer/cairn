//go:build windows

package desk

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/mrqwer/cairn/v4/internal/desk/winterm"
)

// fakeTerm is a tool in a terminal: it writes its account and then every line
// it is sent to DESK_TERM_OUT; "bye" ends it with code 7.
func fakeTerm() int {
	if state := os.Getenv("DESK_NEST"); state != "" { // cairn-desk run in a real console
		_ = os.Unsetenv("DESK_NEST")
		dir, _ := os.Getwd()
		code, err := RunTerm(TermOptions{State: state, Tool: "claude", Binary: os.Args[0], Dir: dir, Log: io.Discard})
		if err != nil {
			return 6
		}
		return code
	}
	in := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if windows.GetConsoleMode(in, &mode) != nil {
		return 3
	}
	_ = windows.SetConsoleMode(in, windows.ENABLE_VIRTUAL_TERMINAL_INPUT)
	f, err := os.Create(os.Getenv("DESK_TERM_OUT"))
	if err != nil {
		return 4
	}
	_, _ = f.WriteString("account=" + filepath.Base(os.Getenv("CLAUDE_CONFIG_DIR")) + "\n")
	_, _ = os.Stdout.WriteString("ready\n")
	var line []byte
	b := make([]byte, 256)
	for {
		n, err := os.Stdin.Read(b)
		if err == io.EOF { // how Go reads Ctrl+Z
			line = append(line, 0x1a)
			continue
		}
		if err != nil {
			return 5
		}
		for _, c := range b[:n] {
			if c != '\r' {
				line = append(line, c)
				continue
			}
			_, _ = f.WriteString(string(line) + "\n")
			if strings.Contains(string(line), "bye") {
				return 7
			}
			line = nil
		}
	}
}

func TestRunTerm(t *testing.T) {
	ts := newServer(t)
	home := t.TempDir()
	ts.hist.home = home
	p := ts.addProject()
	work := filepath.Join(home, ".claude-work")
	writeLines(t, filepath.Join(work, "projects", claudeDirName(p.Path), "c-1.jsonl"), claudeLine("c-1", p.Path, "hi"))
	ts.must(201, "POST", "/api/accounts", Account{Tool: "claude", Name: "work", Dir: work}, nil)
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("DESK_FAKE", "term")
	t.Setenv("DESK_TERM_OUT", out)
	o := TermOptions{State: ts.o.State, Home: home, Tool: "claude", Binary: os.Args[0], Account: "nope", Dir: p.Path, Log: io.Discard}
	if _, err := RunTerm(o); err == nil || !strings.Contains(err.Error(), "main, work") {
		t.Errorf("unknown account: %v", err)
	}

	in, inW := io.Pipe()
	defer func() { _ = inW.Close() }()
	o.Account, o.Stdin, o.Stdout = "WORK", in, io.Discard
	type result struct {
		code int
		err  error
	}
	ended := make(chan result, 1)
	go func() { c, err := RunTerm(o); ended <- result{c, err} }()
	wait := func(want string) {
		t.Helper()
		var b []byte
		for range 100 {
			if b, _ = os.ReadFile(out); strings.Contains(string(b), want) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("got %q, want %q in it", b, want)
	}
	wait("account=.claude-work\n")
	var x winterm.File
	for _, x = range winterm.Files(termDir(ts.o.State)) {
	}
	if x.PID == 0 {
		t.Fatal("no terminal registered")
	}
	old := startedHere
	startedHere = func(int) bool { return false }
	t.Cleanup(func() { startedHere = old })
	status := func(s string) {
		writeLines(t, filepath.Join(work, "sessions", "1.json"),
			map[string]any{"pid": x.PID, "sessionId": "c-1", "kind": "interactive", "status": s, "procStart": x.Started})
	}
	send := func(code int, text string) {
		t.Helper()
		ts.must(code, "POST", "/api/projects/"+p.ID+"/type", map[string]string{"tool": "claude", "id": "c-1", "prompt": text}, nil)
	}
	for _, s := range []string{"waiting", "busy", ""} {
		status(s)
		send(409, "not now")
	}
	status("idle")
	var now openNow
	ts.must(200, "GET", "/api/projects/"+p.ID+"/open?tool=claude&id=c-1", nil, &now)
	if !now.Reply || now.Size == 0 {
		t.Errorf("open = %+v", now)
	}
	if _, err := inW.Write([]byte("typed here\r")); err != nil {
		t.Fatal(err)
	}
	wait("typed here\n")
	send(200, "привет \x1b[201~\rиз desk")
	wait("привет [201~из desk")
	send(200, "bye")
	select {
	case r := <-ended:
		if r.err != nil || r.code != 7 {
			t.Errorf("ended: %+v", r)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still running")
	}
	if n := len(winterm.Files(termDir(ts.o.State))); n != 0 {
		t.Errorf("%d terminals left registered", n)
	}
	if b, _ := os.ReadFile(out); strings.Contains(string(b), "not now") {
		t.Errorf("typed while busy: %q", b)
	}
}

// The keys of a real console reach the tool: a terminal in a terminal.
func TestRunTermConsole(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("DESK_FAKE", "term")
	t.Setenv("DESK_TERM_OUT", out)
	t.Setenv("DESK_NEST", t.TempDir())
	in, inW := io.Pipe()
	defer func() { _ = inW.Close() }()
	ended := make(chan int, 1)
	o := TermOptions{State: t.TempDir(), Tool: "claude", Binary: os.Args[0], Dir: t.TempDir(), Stdin: in, Stdout: io.Discard, Log: io.Discard}
	go func() {
		c, err := RunTerm(o)
		if err != nil {
			t.Error(err)
		}
		_ = in.Close() // a write to an ended terminal fails instead of blocking
		ended <- c
	}()
	for range 100 {
		if b, _ := os.ReadFile(out); len(b) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, k := range []string{"привет 🙂\r", "\x1a", "\x03", "after\r", "bye\r"} {
		if _, err := inW.Write([]byte(k)); err != nil {
			t.Errorf("type %q: %v", k, err)
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	select {
	case c := <-ended:
		if c != 7 {
			t.Errorf("code = %d", c)
		}
	case <-time.After(10 * time.Second):
		t.Error("still running")
	}
	if b, _ := os.ReadFile(out); !strings.Contains(string(b), "привет 🙂\n\x1a\x03after\n") {
		t.Errorf("got %q", b)
	}
}
