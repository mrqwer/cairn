package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/mrqwer/cairn/internal/ui/tui"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/run"
)

// fakeUI swaps the terminal check and the TUI itself: term says whether
// stdin and stdout are terminals; the options the TUI would open with are
// recorded and nothing is drawn.
func fakeUI(t *testing.T, terminal bool) *[]tui.Options {
	t.Helper()
	oldTerm, oldRun := uiTerminal, uiRun
	t.Cleanup(func() { uiTerminal, uiRun = oldTerm, oldRun })
	var runs []tui.Options
	uiTerminal = func() bool { return terminal }
	uiRun = func(_ context.Context, e view.Env, o tui.Options) error {
		if e.Socket != o.Server {
			t.Errorf("env socket %q, header server %q", e.Socket, o.Server)
		}
		runs = append(runs, o)
		return nil
	}
	return &runs
}

func TestRootNoArgsHelpWhenNotTTY(t *testing.T) {
	wsTestEnv(t)
	runs := fakeUI(t, false)
	out, errOut, err := runSplit(t)
	if err != nil {
		t.Fatalf("cairn: %v\n%s", err, errOut)
	}
	// The help as it was before cairn ui existed (captured from that
	// binary), with only the new commands' lines (ui, web, nvim, accounts) added.
	golden, err := os.ReadFile(filepath.Join("testdata", "root_help_before_ui.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, l := range strings.SplitAfter(out, "\n") {
		if !strings.HasPrefix(l, "  ui  ") && !strings.HasPrefix(l, "  web  ") && !strings.HasPrefix(l, "  nvim  ") && !strings.HasPrefix(l, "  accounts  ") {
			kept = append(kept, l)
		}
	}
	if got := strings.Join(kept, ""); got != string(golden) {
		t.Fatalf("cairn without a terminal is not today's help\n got:\n%s\nwant:\n%s", got, golden)
	}
	for _, want := range []string{"Usage:\n", "  cairn [command]\n", "Available Commands:", "  ui          ", "  web         ", "Flags:"} {
		if !strings.Contains(out, want) {
			t.Errorf("help lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "cairn [flags]") {
		t.Errorf("help gained a usage line:\n%s", out)
	}
	if len(*runs) != 0 {
		t.Fatalf("TUI ran without a terminal: %+v", *runs)
	}
}

func TestRootNoArgsRunsUIOnTerminal(t *testing.T) {
	wsTestEnv(t)
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	runs := fakeUI(t, true)
	out, errOut, err := runSplit(t)
	if err != nil || out != "" || errOut != "" {
		t.Fatalf("cairn on a terminal: %v\n%s%s", err, out, errOut)
	}
	if len(*runs) != 1 {
		t.Fatalf("TUI runs %d, want 1", len(*runs))
	}
	if o := (*runs)[0]; o.Start != "" || o.Project != "" || o.Server != "" || !o.Color {
		t.Fatalf("defaults: %+v", o)
	}
}

func TestUITmuxBindingLine(t *testing.T) {
	wsTestEnv(t)
	runs := fakeUI(t, false) // printed without a terminal too
	out, errOut, err := runSplit(t, "ui", "--tmux-binding")
	if err != nil || errOut != "" {
		t.Fatalf("%v %s", err, errOut)
	}
	want := `bind-key C display-popup -E -w 90% -h 85% -d "#{pane_current_path}" "cairn ui --popup"` + "\n" +
		`bind-key -n M-p display-popup -E -w 90% -h 85% -d "#{pane_current_path}" "cairn ui --pick --popup"` + "\n"
	if out != want {
		t.Fatalf("got %q\nwant %q", out, want)
	}
	if len(*runs) != 0 {
		t.Fatal("--tmux-binding opened the TUI")
	}
}

func TestUIScreenFlagValidated(t *testing.T) {
	wsTestEnv(t)
	t.Setenv("TERM", "xterm")
	runs := fakeUI(t, true)
	_, _, err := runSplit(t, "ui", "--screen", "nope")
	if err == nil {
		t.Fatal("unknown screen accepted")
	}
	for _, name := range []string{"workspaces", "tasks", "knowledge", "config", "host", "history", "doctor", "settings"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not list %s: %v", name, err)
		}
	}
	if len(*runs) != 0 {
		t.Fatal("TUI ran with a bad screen")
	}
	if _, _, err := runSplit(t, "ui", "--screen", "Knowledge"); err != nil {
		t.Fatal(err)
	}
	if got := (*runs)[0].Start; got != view.ScreenKnowledge {
		t.Fatalf("start %q", got)
	}
}

func TestUIProjectFlag(t *testing.T) {
	dir, _ := wsTestEnv(t)
	t.Setenv("TERM", "xterm")
	runs := fakeUI(t, true)
	_, _, err := runSplit(t, "ui", "--project", "ghost")
	if err == nil || !strings.Contains(err.Error(), `project "ghost" is not in the config`) {
		t.Fatalf("unknown project: %v", err)
	}
	addProject(t, "api", dir)
	if _, _, err := runSplit(t, "ui", "--project", "api", "--socket", "cairn-test-ui"); err != nil {
		t.Fatal(err)
	}
	if len(*runs) != 1 {
		t.Fatalf("runs %d", len(*runs))
	}
	if o := (*runs)[0]; o.Project != "api" || o.Start != view.ScreenWorkspaces || o.Server != "cairn-test-ui" {
		t.Fatalf("options %+v", o)
	}
}

func TestUINeedsTerminal(t *testing.T) {
	wsTestEnv(t)
	t.Setenv("TERM", "xterm")
	runs := fakeUI(t, false)
	out, errOut, err := runSplit(t, "ui")
	if hubExit(err) != 1 || out != "" || errOut != "cairn ui needs a terminal\n" {
		t.Fatalf("no terminal: exit %d out %q err %q", hubExit(err), out, errOut)
	}
	if len(*runs) != 0 {
		t.Fatal("TUI ran without a terminal")
	}
	// TERM=dumb is no terminal either, even on a tty.
	runs = fakeUI(t, true)
	t.Setenv("TERM", "dumb")
	_, errOut, err = runSplit(t, "ui")
	if hubExit(err) != 1 || errOut != "cairn ui needs a terminal\n" {
		t.Fatalf("TERM=dumb: exit %d err %q", hubExit(err), errOut)
	}
	if len(*runs) != 0 {
		t.Fatal("TUI ran without a terminal")
	}
	// On a dumb terminal plain cairn is the help, as without one.
	out, errOut, err = runSplit(t)
	if err != nil || errOut != "" || !strings.Contains(out, "Available Commands:") {
		t.Fatalf("TERM=dumb root: %v %q\n%s", err, errOut, out)
	}
}

func TestUIProjectWithOtherScreenRefused(t *testing.T) {
	dir, _ := wsTestEnv(t)
	t.Setenv("TERM", "xterm")
	runs := fakeUI(t, true)
	addProject(t, "api", dir)
	_, _, err := runSplit(t, "ui", "--project", "api", "--screen", "tasks")
	if err == nil || !strings.Contains(err.Error(), "--project") || !strings.Contains(err.Error(), "--screen tasks") {
		t.Fatalf("--project with --screen tasks: %v", err)
	}
	if len(*runs) != 0 {
		t.Fatal("TUI ran")
	}
	if _, _, err := runSplit(t, "ui", "--project", "api", "--screen", "workspaces"); err != nil {
		t.Fatalf("--screen workspaces with --project: %v", err)
	}
}

func TestUISignalExitCodes(t *testing.T) {
	wsTestEnv(t)
	t.Setenv("TERM", "xterm")
	fakeUI(t, true)
	for sig, want := range map[syscall.Signal]int{syscall.SIGTERM: 143, syscall.SIGHUP: 129, syscall.SIGINT: 130} {
		uiRun = func(context.Context, view.Env, tui.Options) error { return &tui.SignalError{Signal: sig} }
		out, errOut, err := runSplit(t, "ui")
		if got := hubExit(err); got != want || out != "" || errOut != "" {
			t.Errorf("%v: exit %d (want %d) out %q err %q", sig, got, want, out, errOut)
		}
	}
	uiRun = func(context.Context, view.Env, tui.Options) error { return nil }
	if _, _, err := runSplit(t, "ui"); err != nil {
		t.Fatalf("q: %v", err)
	}
}

// The TUI gets a runner of this binary (resolved once, at start) and the
// agent tools a new task can start.
func TestUIWiresRunner(t *testing.T) {
	wsTestEnv(t)
	t.Setenv("TERM", "xterm")
	runs := fakeUI(t, true)
	if _, errOut, err := runSplit(t, "ui"); err != nil {
		t.Fatalf("%v %s", err, errOut)
	}
	o := (*runs)[0]
	if _, ok := o.Runner.(*run.Runner); !ok {
		t.Fatalf("runner %T, want *run.Runner", o.Runner)
	}
	for _, tool := range []string{"claude", "codex"} {
		if !slices.Contains(o.Tools, tool) {
			t.Errorf("tools %q lack %s", o.Tools, tool)
		}
	}
}

// TestUIPickAndPopup: --pick and cairn open with no project start home in
// filter mode; --popup, or a tmux client with no pane, is popup mode.
func TestUIPickAndPopup(t *testing.T) {
	wsTestEnv(t)
	t.Setenv("TERM", "xterm")
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	runs := fakeUI(t, true)
	mustRun(t, "", "ui", "--pick", "--popup")
	mustRun(t, "", "open")
	mustRun(t, "", "ui")
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	mustRun(t, "", "ui") // a popup's job: TMUX without TMUX_PANE
	t.Setenv("TMUX_PANE", "%3")
	mustRun(t, "", "ui") // a pane
	want := []struct{ pick, popup bool }{{true, true}, {true, false}, {false, false}, {false, true}, {false, false}}
	if len(*runs) != len(want) {
		t.Fatalf("runs %d, want %d", len(*runs), len(want))
	}
	for i, w := range want {
		if o := (*runs)[i]; o.Pick != w.pick || o.Popup != w.popup {
			t.Errorf("run %d: pick %v popup %v, want %+v", i, o.Pick, o.Popup, w)
		}
	}
	if _, err := runHost(t, "", "ui", "--pick", "--screen", "doctor"); err == nil {
		t.Fatal("--pick with --screen accepted")
	}
}
