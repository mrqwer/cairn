package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// writeAgyConversation writes a synthetic agy conversation under the test
// HOME (dir) for the built-in agy adapter's locator: a step list with a
// tool call and tool output, texts alternating user and assistant, and a
// prompt history row giving its directory.
func writeAgyConversation(t *testing.T, dir, native, cwd string, at time.Time, texts ...string) {
	t.Helper()
	ag := filepath.Join(dir, ".gemini/antigravity-cli")
	step := func(i int, typ string, extra map[string]any) string {
		m := map[string]any{"step_index": i, "source": "MODEL", "type": typ, "status": "DONE",
			"created_at": at.Add(time.Duration(i) * time.Second).UTC().Format(time.RFC3339)}
		for k, v := range extra {
			m[k] = v
		}
		b, _ := json.Marshal(m)
		return string(b) + "\n"
	}
	var b strings.Builder
	b.WriteString(step(0, "PLANNER_RESPONSE", map[string]any{"thinking": "zebra thoughts", "tool_calls": []any{map[string]any{"name": "run_command"}}}))
	b.WriteString(step(1, "RUN_COMMAND", map[string]any{"content": "zebra output from a tool"}))
	for i, tx := range texts {
		if i%2 == 0 {
			b.WriteString(step(i+2, "USER_INPUT", map[string]any{"content": "<USER_REQUEST>\n" + tx + "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\ninjected\n</ADDITIONAL_METADATA>"}))
		} else {
			b.WriteString(step(i+2, "PLANNER_RESPONSE", map[string]any{"content": tx}))
		}
	}
	p := filepath.Join(ag, "brain", native, ".system_generated/logs/transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	row, _ := json.Marshal(map[string]any{"display": texts[0], "timestamp": at.UnixMilli(), "workspace": cwd, "conversationId": native})
	f, err := os.OpenFile(filepath.Join(ag, "history.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write(append(row, '\n'))
	_ = f.Close()
}

// agy conversations are imported under the project of their directory,
// found by their text (not tool output or injected metadata) and shown
// with --tail.
func TestAgentsAgyImportFindShow(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	writeAgyConversation(t, dir, nativeUUID(1), filepath.Join(dir, "sub"), findT0, "untangle the billing retry with "+tok, "billing retry untangled")

	out := mustRun(t, "", "agent", "import", "--tool", "agy")
	if !strings.Contains(out, "imported 1") || strings.Contains(out, "unsupported") {
		t.Fatalf("import:\n%s", out)
	}
	c := onlyConv(t, dir)
	if c.Tool != "agy" || c.NativeID != nativeUUID(1) || c.Project != "demo" || c.State != conv.StateStopped || c.TranscriptParser != "agy-history@1" || c.Name != "" {
		t.Fatalf("record %+v", c)
	}
	if out := mustRun(t, "", "agent", "import"); !strings.Contains(out, "1 already recorded") || strings.Contains(out, "unsupported") {
		t.Fatalf("second import:\n%s", out)
	}

	out = mustRun(t, "", "agent", "find", "billing", "untangle")
	if !strings.Contains(out, "billing retry") || !strings.Contains(out, c.ID) || strings.Contains(out, tok) || strings.Contains(out, "skipped") {
		t.Fatalf("find:\n%s", out)
	}
	for _, w := range []string{"zebra", "injected"} {
		if out := mustRun(t, "", "agent", "find", w); !strings.Contains(out, "no matches") {
			t.Fatalf("%s indexed:\n%s", w, out)
		}
	}

	out = mustRun(t, "", "agent", "show", c.ID, "--tail", "5")
	if out != "user  untangle the billing retry with [redacted]\nassistant  billing retry untangled\n" {
		t.Fatalf("show:\n%q", out)
	}
}

func putConv(t *testing.T, dir string, c conv.Conversation) {
	t.Helper()
	if _, err := testStore(dir).InsertNew([]conv.Conversation{c}); err != nil {
		t.Fatal(err)
	}
}

// A conversation without a project resumes in this terminal: in its
// known directory, else --cwd, else HOME; never refused. The message says
// where and how to give it a project.
func TestAgentsResumeWithoutProject(t *testing.T) {
	dir, _, tool := agentsTestEnv(t)
	known := t.TempDir()
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(7), Cwd: known, LaunchArgv: []string{"fake"},
		State: conv.StateStopped, StateSource: conv.SourceNative, CreatedAt: findT0, LastActivityAt: findT0})
	c := onlyConv(t, dir)

	out := mustRun(t, "", "agent", "open", c.ID)
	if !strings.Contains(out, "no project") || !strings.Contains(out, known) || !strings.Contains(out, "cairn project add") {
		t.Fatalf("resume:\n%s", out)
	}
	log := toolLog(t, tool)
	if !strings.Contains(log, "resume\n  "+nativeUUID(7)) || !strings.Contains(log, "PWD="+known) {
		t.Fatalf("tool log:\n%s", log)
	}

	other := t.TempDir()
	out = mustRun(t, "", "agent", "open", c.ID, "--cwd", other)
	if !strings.Contains(out, other) || !strings.Contains(toolLog(t, tool), "PWD="+other) {
		t.Fatalf("--cwd:\n%s", out)
	}

	// --cwd inside a project's root attaches the conversation to it.
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "up")
	mustRun(t, "", "agent", "open", c.ID, "--cwd", sub)
	if got := onlyConv(t, dir); got.Project != "demo" || got.Cwd != sub || !got.ProjectManual {
		t.Fatalf("not attached by hand: %+v", got)
	}
}

// --cwd naming the conversation's own directory (what cairn ui passes
// outside tmux) attaches it to the project holding it, but as found, not
// by hand; a resume marks the conversation read (Needs you).
func TestAgentsResumeOwnCwdNotManual(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(9), Cwd: sub, LaunchArgv: []string{"fake"},
		State: conv.StateStopped, StateSource: conv.SourceNative, CreatedAt: findT0, LastActivityAt: findT0})
	c := onlyConv(t, dir)
	mustRun(t, "", "up")
	mustRun(t, "", "agent", "open", c.ID, "--cwd", sub)
	if got := onlyConv(t, dir); got.Project != "demo" || got.ProjectManual {
		t.Fatalf("own directory: %+v", got)
	}
	e, err := baseEnv()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := view.ReadSeen(e.Root, e.Dirs)[c.ID]; !ok {
		t.Fatal("the resume left no read mark")
	}
}

// --cwd on a conversation with a project chooses where this resume runs;
// its recorded directory stays.
func TestAgentsResumeCwdKeepsRecordedDir(t *testing.T) {
	dir, _, tool := agentsTestEnv(t)
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(8), Cwd: dir, Project: "demo",
		LaunchArgv: []string{"fake"}, State: conv.StateStopped, StateSource: conv.SourceNative, CreatedAt: findT0, LastActivityAt: findT0})
	c := onlyConv(t, dir)
	other := t.TempDir()
	out := mustRun(t, "", "agent", "open", c.ID, "--cwd", other)
	if !strings.Contains(out, other) || !strings.Contains(toolLog(t, tool), "PWD="+other) {
		t.Fatalf("resume:\n%s\n%s", out, toolLog(t, tool))
	}
	if got := onlyConv(t, dir); got.Cwd != dir || got.Project != "demo" {
		t.Fatalf("record changed: %+v", got)
	}
}

// Inside tmux, a resume without a project opens a window in the current
// session at the chosen directory (private tmux server).
func TestAgentsResumeWithoutProjectInTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	dir, _, _ := agentsTestEnv(t)
	sock := filepath.Join(t.TempDir(), "s")
	tm := func(args ...string) string {
		out, err := exec.Command("tmux", append([]string{"-S", sock, "-f", "/dev/null"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v %s", args, err, out)
		}
		return string(out)
	}
	tm("new-session", "-d", "-s", "priv", "sleep 30")
	tm("set-option", "-g", "remain-on-exit", "on") // the fake cairn path does not exist
	t.Cleanup(func() { _ = exec.Command("tmux", "-S", sock, "kill-server").Run() })
	t.Setenv("TMUX", sock+",1,0")
	t.Setenv("TMUX_PANE", strings.TrimSpace(tm("display-message", "-p", "-t", "priv", "#{pane_id}")))
	known := t.TempDir()
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(9), Cwd: known,
		LaunchArgv: []string{"fake"}, State: conv.StateStopped, StateSource: conv.SourceNative, CreatedAt: findT0, LastActivityAt: findT0})
	c := onlyConv(t, dir)
	out := mustRun(t, "", "agent", "open", c.ID)
	if !strings.Contains(out, "new tmux window") || !strings.Contains(out, known) {
		t.Fatalf("resume:\n%s", out)
	}
	wins := tm("list-windows", "-t", "priv", "-F", "#{pane_start_path}|#{pane_start_command}")
	if !strings.Contains(wins, known+"|") || !strings.Contains(wins, "agents pane") || !strings.Contains(wins, c.ID) {
		t.Fatalf("windows:\n%s", wins)
	}
}

// A directory name with tmux format syntax is passed literally: no
// command runs and the window opens in that directory.
func TestAgentsResumeTmuxEscapesFormats(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	dir, _, _ := agentsTestEnv(t)
	work := t.TempDir()
	sock := filepath.Join(t.TempDir(), "s")
	tm := func(args ...string) string {
		c := exec.Command("tmux", append([]string{"-S", sock, "-f", "/dev/null"}, args...)...)
		c.Dir = work
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v %s", args, err, out)
		}
		return string(out)
	}
	tm("new-session", "-d", "-s", "priv", "-c", work, "sleep 30")
	tm("set-option", "-g", "remain-on-exit", "on")
	t.Cleanup(func() { _ = exec.Command("tmux", "-S", sock, "kill-server").Run() })
	t.Setenv("TMUX", sock+",1,0")
	odd := filepath.Join(work, "a b #(touch PWNED) #{session_name}")
	if err := os.MkdirAll(odd, 0o755); err != nil {
		t.Fatal(err)
	}
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(10), Cwd: odd,
		LaunchArgv: []string{"fake"}, State: conv.StateStopped, StateSource: conv.SourceNative, CreatedAt: findT0, LastActivityAt: findT0})
	mustRun(t, "", "agent", "open", onlyConv(t, dir).ID)
	time.Sleep(300 * time.Millisecond)
	for _, d := range []string{work, odd, dir} {
		if _, err := os.Stat(filepath.Join(d, "PWNED")); err == nil {
			t.Fatalf("format command ran (PWNED in %s)", d)
		}
	}
	if wins := tm("list-windows", "-t", "priv", "-F", "#{pane_start_path}"); !strings.Contains(wins, odd+"\n") {
		t.Fatalf("windows:\n%s", wins)
	}
}
