package host

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTyped(t *testing.T) {
	if got := typed("a\x1b[201~b\x03\r\nc\n\n", true); got != "\x1b[200~a[201~b\nc\x1b[201~" {
		t.Fatalf("%q", got)
	}
	if got := typed("a\nb\n", false); got != "a\rb" {
		t.Fatalf("%q", got)
	}
}

func TestOutWatchSplitSequence(t *testing.T) {
	h := &host{}
	var sink strings.Builder
	w := &outWatch{h: h, w: &sink}
	_, _ = w.Write([]byte("x\x1b[?20"))
	_, _ = w.Write([]byte("04hy"))
	if !h.paste || sink.String() != "x\x1b[?2004hy" {
		t.Fatalf("paste %v out %q", h.paste, sink.String())
	}
	_, _ = w.Write([]byte("\x1b[?2004l"))
	if h.paste {
		t.Fatal("still on")
	}
}

func TestClaudeSettingsQuoting(t *testing.T) {
	b, err := claudeSettings("/opt/it's/cairn-desk", "/s/hosts/0123456789abcdef.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	want := `'/opt/it'\''s/cairn-desk' hook --registry '/s/hosts/0123456789abcdef.json' PermissionRequest`
	if got := s.Hooks["PermissionRequest"][0].Hooks[0].Command; got != want {
		t.Fatalf("%s", got)
	}
	if len(s.Hooks) != len(claudeEvents) {
		t.Fatal(len(s.Hooks))
	}
	if _, err := claudeSettings("bad\npath", "x"); err == nil {
		t.Fatal("newline accepted")
	}
}

func TestListIgnoresStale(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(self)
	c.Env = append(os.Environ(), "HOST_TEST_ROLE=exit")
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	dir := HostsDir(state)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	me := os.Getpid()
	infos := []Info{
		{ID: "0000000000000001", PID: c.Process.Pid, ProcStart: "", Endpoint: "x", Secret: "s"},                      // dead
		{ID: "0000000000000002", PID: me, ProcStart: "bogus", Endpoint: "x", Secret: "s"},                            // pid reused
		{ID: "0000000000000003", PID: me, ProcStart: procStart(me), Endpoint: "x", Secret: "s", Started: time.Now()}, // live
	}
	for _, i := range infos {
		if err := writeInfo(dir, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "junk.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := List(state)
	if err != nil || len(got) != 1 || got[0].ID != "0000000000000003" {
		t.Fatalf("List = %+v, %v", got, err)
	}
	for _, id := range []string{"0000000000000001", "0000000000000002"} {
		if _, err := os.Stat(filepath.Join(dir, id+".json")); !os.IsNotExist(err) {
			t.Fatalf("stale %s kept: %v", id, err)
		}
	}
	if fi, err := os.Stat(filepath.Join(dir, "0000000000000003.json")); err != nil || fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("registry file mode: %v %v", fi, err)
	}
	if l, err := List(filepath.Join(state, "none")); err != nil || l != nil {
		t.Fatal(l, err)
	}
}

func TestInputParser(t *testing.T) {
	var p inputParser
	kinds := func(b string) []keyKind {
		var out []keyKind
		for _, e := range p.parse([]byte(b)) {
			out = append(out, e.kind)
		}
		return out
	}
	eq := func(got []keyKind, want ...keyKind) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %v want %v", got, want)
			}
		}
	}
	eq(kinds("aé\r"), keyText, keyText, keyEnter)
	eq(kinds("\x1b")) // waits for the rest of a sequence
	if !p.waiting() {
		t.Fatal("lone Esc not kept")
	}
	eq(func() []keyKind {
		var out []keyKind
		for _, e := range p.flush() {
			out = append(out, e.kind)
		}
		return out
	}(), keyEsc)
	// Sequences and characters cut by a read boundary are joined.
	eq(kinds("\x1b[65;30;9"))
	eq(kinds("7;1;0;1_"), keyText)
	eq(kinds("\x1b["))
	eq(kinds("Z"), keyOther)
	eq(kinds("\xd0"))
	eq(kinds("\xb6"), keyText)
	eq(kinds("\x1b[200~ab\x1b[20"), keyReport, keyText, keyText)
	eq(kinds("1~\r"), keyEnter)
	eq(kinds("\x1b[A\x1bOP\x1bx\t"), keyOther, keyOther, keyOther, keyOther)
	eq(kinds("\x1b[I\x1b[O\x1b[M !!\x1b[<0;1;2m\x1b[3;4R\x1b[?1;2c\x1b]10;rgb:1/2/3\x1b\\"),
		keyReport, keyReport, keyReport, keyReport, keyReport, keyReport, keyReport)
	eq(kinds("\x7f\x08\x15\x03"), keyBackspace, keyBackspace, keyClear, keyInterrupt)
	eq(kinds("\x1b[200~a\r"), keyReport, keyText, keyText)
	eq(kinds("b\x1b[201~\r"), keyText, keyEnter) // a paste spans reads; \r inside it is text
	// win32 input mode: 'a' down, 'a' up, Enter down, Ctrl alone.
	eq(kinds("\x1b[65;30;97;1;0;1_\x1b[65;30;97;0;0;1_\x1b[13;28;13;1;0;1_\x1b[17;29;0;1;8;1_"),
		keyText, keyReport, keyEnter, keyReport)
}
