package proc

import (
	"context"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/execx"
)

// psDarwin is macOS ps output for PSArgs: right-aligned numbers, the
// executable's full path (with spaces), a login shell's "-zsh".
const psDarwin = `    1     0     1     0     0 /sbin/launchd
  501     1   501   501   501 -zsh
  502   501   502   501   501 /opt/homebrew/bin/nvim
  610     1   610     0   501 /Applications/Visual Studio Code.app/Contents/MacOS/Electron
  611     1   611     0   501 tmux: server (/private/tmp/tmux-501/default)
  613     1   613     0   501 ./bin/claude
garbage line
  612     x   612     0   501 /bin/sleep
`

func TestParse(t *testing.T) {
	got := Parse([]byte(psDarwin))
	want := []Proc{
		{1, 0, 1, 0, 0, "launchd"},
		{501, 1, 501, 501, 501, "-zsh"},
		{502, 501, 502, 501, 501, "nvim"},
		{610, 1, 610, 0, 501, "Electron"},
		{611, 1, 611, 0, 501, "tmux: server (/private/tmp/tmux-501/default)"},
		{613, 1, 613, 0, 501, "claude"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if p, ok := Find(got, 502); !ok || p.Comm != "nvim" {
		t.Errorf("Find: %+v %v", p, ok)
	}
	if _, ok := Find(got, 9); ok {
		t.Error("found a missing pid")
	}
	if c := Children(got, 501); len(c) != 1 || c[0].PID != 502 {
		t.Errorf("Children: %+v", c)
	}
}

func TestList(t *testing.T) {
	key := "ps " + strings.Join(PSArgs, " ")
	if key != "ps -axww -o pid=,ppid=,pgid=,tpgid=,uid=,comm=" {
		t.Fatalf("argv %q", key)
	}
	r := &execx.FakeRunner{Responses: map[string]execx.Response{key: {Out: []byte(psDarwin)}}}
	ps, err := List(context.Background(), r)
	if err != nil || len(ps) != 6 {
		t.Fatalf("%v %+v", err, ps)
	}
	r.Responses[key] = execx.Response{Err: errors.New("exit status 1")}
	if _, err := List(context.Background(), r); err == nil {
		t.Error("a failed ps is no error")
	}
}

// TestListRealPS runs the system ps (procps here, BSD on the macOS CI
// runner) to prove both accept PSArgs and list this test.
func TestListRealPS(t *testing.T) {
	ps, err := List(context.Background(), execx.OSRunner{})
	if err != nil {
		if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
			t.Skipf("no usable ps: %v", err)
		}
		t.Fatalf("ps does not accept %q: %v", PSArgs, err)
	}
	if _, err := Scripts(context.Background(), execx.OSRunner{}); err != nil {
		t.Fatalf("ps does not accept %q: %v", ArgsPS, err)
	}
	if p, ok := Find(ps, os.Getpid()); !ok || p.PPID != os.Getppid() || p.UID != os.Getuid() {
		t.Fatalf("ps does not list this test right: %+v %v (%d processes)", p, ok, len(ps))
	}
}

func TestParseScripts(t *testing.T) {
	got := ParseScripts([]byte(`  10 /opt/homebrew/bin/node /opt/homebrew/lib/node_modules/@openai/codex/bin/codex.js --yolo
  11 node --no-warnings /usr/local/bin/gemini
  12 /usr/bin/python3.12 -u /home/u/bin/agy-helper
  13 /bin/zsh -l
  14 node
  x bad line here
`))
	want := map[int]string{10: "codex.js", 11: "gemini", 12: "agy-helper"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("pid %d: %q (all %v)", k, got[k], got)
		}
	}
}
