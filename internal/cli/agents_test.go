package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents"
	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/testtool"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/workspace"
)

const testSelf = "/opt/cairn/bin/cairn"

// agentsTestEnv is wsTestEnv plus a fake tool adapter "fake" (pre-assigned
// ids, native delete) and project demo rooted in the temp dir.
func agentsTestEnv(t *testing.T) (dir string, fd *fakeDriver, tool string) {
	t.Helper()
	dir, fd = wsTestEnv(t)
	old := exePath
	t.Cleanup(func() { exePath = old })
	exePath = func() (string, error) { return testSelf, nil }
	tool = writeFakeAdapter(t, dir, "")
	addProject(t, "demo", dir)
	return dir, fd, tool
}

func writeFakeAdapter(t *testing.T, dir, extra string) string {
	t.Helper()
	bin := t.TempDir()
	tool := testtool.Write(t, bin, testtool.Spec{Name: "fake"})
	toml := `name = "fake"
binary = "fake"

[capabilities]
preassign_id = true
resume_by_id = true
delete = true
hooks = "none"

[commands]
start = ["` + tool + `", "start", "{id}", "--name", "{name}"]
resume = ["` + tool + `", "resume", "{native_id}"]
delete = ["` + tool + `", "delete", "{native_id}"]
` + extra
	p := filepath.Join(dir, "config/cairn/tools/fake.toml")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return tool
}

func testStore(dir string) conv.Store {
	return conv.Store{Dir: filepath.Join(dir, "state/cairn/agents"), Root: fsx.Root{Dir: "/"}}
}

func onlyConv(t *testing.T, dir string) conv.Conversation {
	t.Helper()
	l, err := testStore(dir).List(conv.Filter{Archived: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 1 {
		t.Fatalf("want 1 conversation, got %+v", l)
	}
	return l[0]
}

func projectText(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "config/cairn/projects/demo.toml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func toolLog(t *testing.T, tool string) string {
	t.Helper()
	b, err := os.ReadFile(tool + ".log")
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNewCreatesRecordAndPane(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "up")
	before := len(historyEvents(t))
	out := mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "fix login")
	c := onlyConv(t, dir)
	if c.Name != "fix login" || c.Tool != "fake" || c.Project != "demo" || c.Cwd != dir || c.Pane != convPane(c.ID) {
		t.Fatalf("record %+v", c)
	}
	if len(c.NativeID) != 36 || c.State != conv.StateStarting {
		t.Fatalf("native id %q state %q", c.NativeID, c.State)
	}
	if !strings.Contains(projectText(t, dir), `agent = "`+c.ID+`"`) {
		t.Fatalf("binding missing:\n%s", projectText(t, dir))
	}
	evs := historyEvents(t)
	if len(evs) != before+1 || evs[0].Kind != "agents.new" {
		t.Fatalf("history %+v", evs)
	}
	if !fd.called("NewWindow ") {
		t.Fatalf("conversation window not created: %v", fd.calls)
	}
	p := fd.pane(convPane(c.ID))
	if p == nil || !slices.Equal(p.argv, []string{testSelf, "agents", "pane", c.ID}) {
		t.Fatalf("pane %+v\ncalls %v", p, fd.calls)
	}
	if w := fd.windowOf(convPane(c.ID)); w == nil || w.name != "✻ fix login" {
		t.Fatalf("window %+v", w)
	}
	if !strings.Contains(out, "fix login") {
		t.Fatalf("out:\n%s", out)
	}
	// A second agent gets a window of its own, after the first.
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "second")
	var second conv.Conversation
	l, _ := testStore(dir).List(conv.Filter{})
	for _, x := range l {
		if x.Name == "second" {
			second = x
		}
	}
	if fd.pane(convPane(second.ID)) == nil || fd.called("SplitPane ") {
		t.Fatalf("second pane: %v", fd.calls)
	}
	ws := fd.session(t, "demo").windows
	if n := len(ws); n < 3 || ws[n-1].name != "✻ second" || ws[n-2].name != "✻ fix login" {
		t.Fatalf("windows %+v", ws)
	}
}

// convPane is the pane key of conversation id in its own window of demo.
func convPane(id string) string {
	return "demo/agent-" + strings.ToLower(id) + "/1"
}

// legacyAgents moves every agent pane of demo's conversation windows into
// one "agents" window, as configs made before conversation windows have
// them, and records the new pane keys.
func legacyAgents(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "config/cairn/projects/demo.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := workspace.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	var keep []workspace.Window
	for _, w := range p.Windows {
		if !workspace.IsConvWindow(w.Key) {
			keep = append(keep, w)
			continue
		}
		for _, pn := range w.Panes {
			ids = append(ids, pn.Agent)
		}
	}
	p.Windows = keep
	for _, id := range ids {
		p.AddAgentPane(id)
	}
	out, err := workspace.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		key, _ := p.AgentPaneKey(id)
		if _, err := testStore(dir).Update(id, func(c *conv.Conversation) error { c.Pane = key; return nil }); err != nil {
			t.Fatal(err)
		}
	}
}

// A conversation's window goes with it: archive and rm close it.
func TestArchiveAndRmCloseConversationWindow(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "one")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "two")
	legacyAgents(t, dir)
	mustRun(t, "", "up")
	ids := map[string]string{}
	l, _ := testStore(dir).List(conv.Filter{})
	for _, c := range l {
		ids[c.Name] = c.ID
	}
	mustRun(t, "", "agents", "archive", "one")
	mustRun(t, "", "agents", "rm", "two")
	for _, id := range ids {
		if fd.windowOf(convPane(id)) != nil || fd.pane(convPane(id)) != nil {
			t.Fatalf("window of %s still open: %v", id, fd.calls)
		}
		if strings.Contains(projectText(t, dir), id) {
			t.Fatalf("still bound:\n%s", projectText(t, dir))
		}
	}
	if out := mustRun(t, "", "plan", "demo"); !strings.Contains(out, "nothing to do") {
		t.Fatalf("plan:\n%s", out)
	}
}

// Naming a conversation renames its window, in the config and live.
func TestNameRenamesConversationWindow(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "up")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo")
	c := onlyConv(t, dir)
	if w := fd.windowOf(convPane(c.ID)); w == nil || w.name != "✻ "+c.Name {
		t.Fatalf("window before: %+v", w)
	}
	mustRun(t, "", "agents", "name", c.ID, "fix login")
	if !strings.Contains(projectText(t, dir), `name = "✻ fix login"`) {
		t.Fatalf("config:\n%s", projectText(t, dir))
	}
	if w := fd.windowOf(convPane(c.ID)); w == nil || w.name != "✻ fix login" {
		t.Fatalf("live window not renamed: %+v %v", w, fd.calls)
	}
	mustRun(t, "", "undo")
	if strings.Contains(projectText(t, dir), "fix login") {
		t.Fatalf("undo kept the window name:\n%s", projectText(t, dir))
	}
}

// Without --project, new takes the project and directory of the current
// directory (a project dir counts); inside tmux it starts the tool at once
// and switches the client to the new window.
func TestNewFromCwdInTmux(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	t.Setenv("TMUX", "/tmp/tmux-0/lab,1,0")
	t.Setenv("TMUX_PANE", "%0")
	fd.socketPath = "/tmp/tmux-0/lab"
	mustRun(t, "", "--socket", "lab", "agents", "new", "fake")
	c := onlyConv(t, dir)
	if c.Project != "demo" || c.Cwd != sub {
		t.Fatalf("record %+v", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/agents/start", c.ID)); err != nil {
		t.Fatalf("no immediate start: %v", err)
	}
	p := fd.pane(convPane(c.ID))
	if p == nil || !fd.called("SelectPane "+p.id) || !fd.called("SwitchClientHere "+fd.session(t, "demo").id) {
		t.Fatalf("no switch to the new window: %v", fd.calls)
	}
	// --now=false keeps the lazy start.
	mustRun(t, "", "--socket", "lab", "agents", "new", "fake", "--name", "lazy", "--now=false")
	l, _ := testStore(dir).List(conv.Filter{})
	for _, x := range l {
		if x.Name == "lazy" {
			if _, err := os.Stat(filepath.Join(dir, "state/cairn/agents/start", x.ID)); err == nil {
				t.Fatal("--now=false started the tool")
			}
		}
	}
}

// --no-switch, CAIRN_NO_SWITCH=1 (agent panes) and a client of another
// tmux server never move a client; --client names the one to switch.
func TestNewSwitchOptOutsAndClient(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	t.Setenv("TMUX", "/tmp/tmux-0/lab,1,0")
	t.Setenv("TMUX_PANE", "%0")
	fd.socketPath = "/tmp/tmux-0/lab"
	started := func(name string) bool {
		l, _ := testStore(dir).List(conv.Filter{})
		for _, x := range l {
			if x.Name == name {
				_, err := os.Stat(filepath.Join(dir, "state/cairn/agents/start", x.ID))
				return err == nil
			}
		}
		t.Fatalf("no conversation %s", name)
		return false
	}
	// --no-switch: the session opens and the tool starts, the client stays.
	out := mustRun(t, "", "--socket", "lab", "agents", "new", "fake", "--project", "demo", "--name", "quiet", "--no-switch")
	if fd.called("SwitchClientHere") || fd.called("SelectPane") || !fd.called("NewSession") || !started("quiet") {
		t.Fatalf("calls %v", fd.calls)
	}
	if !strings.Contains(out, "cairn agents jump ") {
		t.Fatalf("out:\n%s", out)
	}
	// From an agent pane: the same without the flag.
	t.Setenv("CAIRN_NO_SWITCH", "1")
	mustRun(t, "", "--socket", "lab", "agents", "new", "fake", "--project", "demo", "--name", "from-agent")
	if fd.called("SwitchClientHere") || !started("from-agent") {
		t.Fatalf("calls %v", fd.calls)
	}
	t.Setenv("CAIRN_NO_SWITCH", "")
	// --client switches that client.
	mustRun(t, "", "--socket", "lab", "agents", "new", "fake", "--project", "demo", "--name", "bound", "--client", "/dev/pts/3")
	if !fd.called("SwitchClientHere " + fd.session(t, "demo").id + " -c /dev/pts/3 ") {
		t.Fatalf("calls %v", fd.calls)
	}
	// Inside another tmux server: refused before anything is made.
	fd.socketPath = "/tmp/tmux-0/other"
	before, _ := testStore(dir).List(conv.Filter{})
	cfg := projectText(t, dir)
	fd.calls = nil
	out, err := runHost(t, "", "--socket", "lab", "agents", "new", "fake", "--project", "demo", "--name", "nope")
	if err == nil || !strings.Contains(out+err.Error(), "another tmux server") || !strings.Contains(out+err.Error(), "--no-switch") {
		t.Fatalf("err %v out:\n%s", err, out)
	}
	if after, _ := testStore(dir).List(conv.Filter{}); len(after) != len(before) || projectText(t, dir) != cfg || !slices.Equal(fd.mutations(), []string{"SocketPath"}) {
		t.Fatalf("something was made: %d→%d convs, calls %v", len(before), len(after), fd.calls)
	}
	// --no-switch works there.
	mustRun(t, "", "--socket", "lab", "agents", "new", "fake", "--project", "demo", "--name", "elsewhere", "--no-switch")
}

// resume --no-switch opens and starts the conversation but stays put.
func TestResumeNoSwitch(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "up")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "one")
	c := onlyConv(t, dir)
	t.Setenv("TMUX", "/tmp/tmux-0/lab,1,0")
	fd.socketPath = "/tmp/tmux-0/lab"
	out := mustRun(t, "", "--socket", "lab", "agents", "resume", c.ID, "--no-switch")
	if fd.called("SwitchClientHere") || !strings.Contains(out, "cairn agents jump "+c.ID) {
		t.Fatalf("calls %v out:\n%s", fd.calls, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/agents/start", c.ID)); err != nil {
		t.Fatalf("not started: %v", err)
	}
}

func TestNewWithoutRunningSessionOnlyRecords(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	out := mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--now")
	if m := fd.mutations(); len(m) != 0 {
		t.Fatalf("tmux changed without a running session: %v", m)
	}
	if !strings.Contains(out, "cairn open demo") {
		t.Fatalf("out:\n%s", out)
	}
	c := onlyConv(t, dir)
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/agents/start", c.ID)); err != nil {
		t.Fatalf("--now did not request a start: %v", err)
	}
}

func TestNewRejectsUnknownToolAndProject(t *testing.T) {
	agentsTestEnv(t)
	if _, err := runHost(t, "", "agents", "new", "nope", "--project", "demo"); err == nil {
		t.Fatal("unknown tool accepted")
	}
	if _, err := runHost(t, "", "agents", "new", "fake", "--project", "nope"); err == nil {
		t.Fatal("unknown project accepted")
	}
}

func TestRmReversibleByUndo(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "keep me")
	c := onlyConv(t, dir)
	out := mustRun(t, "", "agents", "rm", c.ID)
	if !strings.Contains(out, "cairn undo") {
		t.Fatalf("out:\n%s", out)
	}
	if l, _ := testStore(dir).List(conv.Filter{Archived: true}); len(l) != 0 {
		t.Fatalf("still listed: %+v", l)
	}
	if strings.Contains(projectText(t, dir), c.ID) {
		t.Fatal("binding kept after rm")
	}
	if ls := mustRun(t, "", "agents", "ls"); strings.Contains(ls, "keep me") {
		t.Fatalf("ls shows removed:\n%s", ls)
	}
	mustRun(t, "", "undo")
	back := onlyConv(t, dir)
	if back.ID != c.ID || back.Name != "keep me" {
		t.Fatalf("after undo %+v", back)
	}
	if !strings.Contains(projectText(t, dir), c.ID) {
		t.Fatal("binding not restored by undo")
	}
}

func TestRmNativeNeedsConfirmation(t *testing.T) {
	dir, _, tool := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo")
	c := onlyConv(t, dir)
	out, err := runHost(t, "", "agents", "rm", c.ID, "--native")
	if err == nil {
		t.Fatalf("native delete ran without confirmation:\n%s", out)
	}
	if !strings.Contains(out, "not undoable") {
		t.Fatalf("not labelled:\n%s", out)
	}
	if strings.Contains(toolLog(t, tool), "delete") {
		t.Fatal("delete command ran")
	}
	onlyConv(t, dir) // still there
	if _, err := runHost(t, "", "agents", "rm", c.ID, "--transcript"); err == nil {
		t.Fatal("--transcript without --yes accepted")
	}
	out = mustRun(t, "", "agents", "rm", c.ID, "--native", "--yes")
	if !strings.Contains(toolLog(t, tool), "delete\n  "+c.NativeID) {
		t.Fatalf("delete not run:\n%s", toolLog(t, tool))
	}
	if !strings.Contains(out, "not undoable") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestRmNativeUnsupported(t *testing.T) {
	dir, _ := wsTestEnv(t)
	addProject(t, "demo", dir)
	mustRun(t, "", "agents", "new", "codex", "--project", "demo")
	c := onlyConv(t, dir)
	if out, err := runHost(t, "", "agents", "rm", c.ID, "--native", "--yes"); err == nil || !strings.Contains(out+err.Error(), "native delete") {
		t.Fatalf("err=%v out=%s", err, out)
	}
	onlyConv(t, dir)
}

func TestRmRefusesRunningConversation(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo")
	c := onlyConv(t, dir)
	rel, err := testStore(dir).AcquireLock("fake", c.NativeID)
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	for _, args := range [][]string{{"agents", "rm", c.ID}, {"agents", "archive", c.ID}} {
		if out, err := runHost(t, "", args...); err == nil || !strings.Contains(out+err.Error(), "in use") {
			t.Fatalf("%v: err=%v out=%s", args, err, out)
		}
	}
	onlyConv(t, dir)
}

func putConvs(t *testing.T, dir string, cs ...conv.Conversation) {
	t.Helper()
	s := testStore(dir)
	for _, c := range cs {
		if c.CreatedAt.IsZero() {
			c.CreatedAt = time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
		}
		if err := s.Put(c); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLsFilters(t *testing.T) {
	dir, _ := wsTestEnv(t)
	arch := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	putConvs(t, dir,
		conv.Conversation{ID: "01A", Name: "alpha", Tool: "claude", Project: "demo", State: conv.StateWorking, Tags: []string{"bug"}},
		conv.Conversation{ID: "01B", Name: "beta", Tool: "codex", Project: "api", Task: "t1", State: conv.StateWaiting},
		conv.Conversation{ID: "01C", Name: "gamma", Tool: "claude", Project: "api", State: conv.StateIdle, ArchivedAt: &arch},
	)
	names := func(args ...string) string {
		out := mustRun(t, "", append([]string{"agents", "ls"}, args...)...)
		var got []string
		for _, n := range []string{"alpha", "beta", "gamma"} {
			if strings.Contains(out, n) {
				got = append(got, n)
			}
		}
		return strings.Join(got, ",")
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "alpha,beta"},
		{[]string{"--project", "api"}, "beta"},
		{[]string{"--project", "api", "--archived"}, "beta,gamma"},
		{[]string{"--tool", "claude"}, "alpha"},
		{[]string{"--state", "waiting"}, "beta"},
		{[]string{"--tag", "bug"}, "alpha"},
		{[]string{"--task", "t1"}, "beta"},
	} {
		if got := names(c.args...); got != c.want {
			t.Errorf("ls %v = %q, want %q", c.args, got, c.want)
		}
	}
	var js []map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "", "agents", "ls", "--json", "--archived")), &js); err != nil {
		t.Fatal(err)
	}
	if len(js) != 3 || js[0]["id"] != "01A" || js[2]["archived"] != true {
		t.Fatalf("json %v", js)
	}
	if out := mustRun(t, "", "agents", "ls", "--json", "--project", "none"); strings.TrimSpace(out) != "[]" {
		t.Fatalf("empty json %q", out)
	}
}

func TestTagAddRemove(t *testing.T) {
	dir, _ := wsTestEnv(t)
	putConvs(t, dir, conv.Conversation{ID: "01A", Name: "alpha", Tool: "claude", Tags: []string{"old"}})
	mustRun(t, "", "agents", "tag", "alpha", "+bug", "+ui", "-old")
	if c := onlyConv(t, dir); !slices.Equal(c.Tags, []string{"bug", "ui"}) {
		t.Fatalf("tags %v", c.Tags)
	}
	mustRun(t, "", "agents", "tag", "01A", "-bug", "+ui")
	if c := onlyConv(t, dir); !slices.Equal(c.Tags, []string{"ui"}) {
		t.Fatalf("tags %v", c.Tags)
	}
	mustRun(t, "", "undo")
	if c := onlyConv(t, dir); !slices.Equal(c.Tags, []string{"bug", "ui"}) {
		t.Fatalf("after undo %v", c.Tags)
	}
	if _, err := runHost(t, "", "agents", "tag", "01A", "+a b"); err == nil {
		t.Fatal("tag with a space accepted")
	}
}

func TestNameSetAndUndo(t *testing.T) {
	dir, _ := wsTestEnv(t)
	putConvs(t, dir, conv.Conversation{ID: "01A", Name: "alpha", Tool: "claude"})
	mustRun(t, "", "agents", "name", "01A", "login fix", "--purpose", "fix the login redirect")
	if c := onlyConv(t, dir); c.Name != "login fix" || c.Purpose != "fix the login redirect" {
		t.Fatalf("%+v", c)
	}
	mustRun(t, "", "undo")
	if c := onlyConv(t, dir); c.Name != "alpha" || c.Purpose != "" {
		t.Fatalf("after undo %+v", c)
	}
}

func TestNameSuggestHeuristic(t *testing.T) {
	dir, _ := wsTestEnv(t)
	tr := filepath.Join(dir, "t.jsonl")
	lines := `{"type":"summary","summary":"x"}
{"type":"user","message":{"role":"user","content":"<command-name>/clear</command-name>"}}
{"type":"user","message":{"role":"user","content":[{"type":"text","text":"Please fix the login redirect loop on Safari. It started after the cookie change."}]}}
{"type":"assistant","message":{"role":"assistant","content":"ok"}}
`
	if err := os.WriteFile(tr, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	putConvs(t, dir, conv.Conversation{ID: "01A", Name: "claude-abc", Tool: "claude", TranscriptRef: tr})
	out := mustRun(t, "", "agents", "name", "01A")
	if !strings.Contains(out, "login redirect loop safari") || !strings.Contains(out, "--apply") {
		t.Fatalf("out:\n%s", out)
	}
	if c := onlyConv(t, dir); c.Name != "claude-abc" {
		t.Fatalf("applied without --apply: %+v", c)
	}
	mustRun(t, "", "agents", "name", "01A", "--apply")
	c := onlyConv(t, dir)
	if c.Name != "fix login redirect loop safari" || !strings.HasPrefix(c.Purpose, "fix the login redirect loop on Safari") {
		t.Fatalf("%+v", c)
	}
}

func TestArchiveHidesAndResumeRestores(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "arch")
	c := onlyConv(t, dir)
	mustRun(t, "", "agents", "archive", "arch")
	if l, _ := testStore(dir).List(conv.Filter{}); len(l) != 0 {
		t.Fatalf("archived still listed: %+v", l)
	}
	if strings.Contains(projectText(t, dir), c.ID) {
		t.Fatal("binding kept after archive")
	}
	mustRun(t, "", "up")
	mustRun(t, "", "agents", "resume", "arch")
	back := onlyConv(t, dir)
	if back.ArchivedAt != nil || !strings.Contains(projectText(t, dir), c.ID) {
		t.Fatalf("resume did not unarchive/rebind: %+v", back)
	}
	if fd.pane(back.Pane) == nil || !fd.called("SelectPane ") || !fd.called("exec tmux attach-session") {
		t.Fatalf("no jump: %v", fd.calls)
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/agents/start", c.ID)); err != nil {
		t.Fatalf("resume did not request a start: %v", err)
	}
	mustRun(t, "", "undo")
	if l, _ := testStore(dir).List(conv.Filter{}); len(l) != 0 {
		t.Fatal("undo of resume did not re-archive")
	}
}

func TestRmUnbindsLivePaneAndRekeys(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	// Two conversations in the legacy agents window.
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "one")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "two")
	legacyAgents(t, dir)
	mustRun(t, "", "up")
	// Ids made in the same millisecond do not sort by creation: pick by name.
	l, _ := testStore(dir).List(conv.Filter{})
	first, second := l[0], l[1]
	if first.Name != "one" {
		first, second = second, first
	}
	p2 := fd.pane("demo/agents/2")
	mustRun(t, "", "agents", "rm", first.ID)
	if fd.pane("demo/agents/2") != nil || fd.pane("demo/agents/1") != p2 {
		t.Fatalf("panes not rekeyed: %v", fd.calls)
	}
	if out := mustRun(t, "", "plan", "demo"); !strings.Contains(out, "nothing to do") {
		t.Fatalf("plan after rm:\n%s", out)
	}
	if c, _, _ := testStore(dir).Get(second.ID); c.Pane != "demo/agents/1" {
		t.Fatalf("record pane %q", c.Pane)
	}
}

// historyEvents lists the history newest first.
func historyEvents(t *testing.T) []struct{ Kind string } {
	t.Helper()
	s, err := openHistory()
	if err != nil {
		t.Fatal(err)
	}
	evs, err := s.List(0)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]struct{ Kind string }, len(evs))
	for i, e := range evs {
		out[i].Kind = e.Kind
	}
	return out
}

func TestResumeBoundTwiceKeepsOneBinding(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "once")
	c := onlyConv(t, dir)
	mustRun(t, "", "agents", "resume", "once")
	mustRun(t, "", "agents", "resume", c.ID)
	if n := strings.Count(projectText(t, dir), c.ID); n != 1 {
		t.Fatalf("bound %d times:\n%s", n, projectText(t, dir))
	}
}

// agentsByKey maps each live agents-window pane key to the conversation its
// wrapper runs (the last argv element).
func agentsByKey(fd *fakeDriver) map[string]string {
	out := map[string]string{}
	for _, s := range fd.sessions {
		for _, w := range s.windows {
			if w.key != "demo/agents" {
				continue
			}
			for _, p := range w.panes {
				out[p.key] = p.argv[len(p.argv)-1]
			}
		}
	}
	return out
}

// Review I2: up → new one → new two → rm one → undo → up must leave each
// configured pane running its own conversation.
func TestUndoRmKeepsPanesOnTheirConversations(t *testing.T) {
	dir, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "one")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "two")
	legacyAgents(t, dir)
	mustRun(t, "", "up")
	ids := map[string]string{}
	l, _ := testStore(dir).List(conv.Filter{})
	for _, c := range l {
		ids[c.Name] = c.ID
	}
	mustRun(t, "", "agents", "rm", "one")
	mustRun(t, "", "undo")
	mustRun(t, "", "up")
	got := agentsByKey(fd)
	want := map[string]string{"demo/agents/1": ids["one"], "demo/agents/2": ids["two"]}
	for k, id := range want {
		if got[k] != id {
			t.Fatalf("pane %s runs %s, want %s (all: %v)", k, got[k], id, got)
		}
	}
	if out := mustRun(t, "", "plan", "demo"); !strings.Contains(out, "nothing to do") {
		t.Fatalf("plan:\n%s", out)
	}
}

// Review I1: the lock key must not change when discovery fills in the
// native id while the tool runs.
func TestArchiveRefusedAfterDiscoveryWhileRunning(t *testing.T) {
	dir, _ := wsTestEnv(t)
	addProject(t, "demo", dir)
	mustRun(t, "", "agents", "new", "codex", "--project", "demo", "--name", "d")
	c := onlyConv(t, dir)
	s := testStore(dir)
	rel, err := agents.AcquireConvLocks(s, c) // the pane, before the id is known
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	if _, err := s.Update(c.ID, func(r *conv.Conversation) error { r.NativeID = "n-1"; return nil }); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"agents", "archive", c.ID}, {"agents", "rm", c.ID}} {
		if out, err := runHost(t, "", args...); err == nil {
			t.Fatalf("%v ran under a running tool:\n%s", args, out)
		}
	}
	onlyConv(t, dir)
}

// Review M1: if killing the removed pane fails, no two panes share a key.
func TestUnbindKillFailureLeavesUniqueKeys(t *testing.T) {
	_, fd, _ := agentsTestEnv(t)
	mustRun(t, "", "up")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "one")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "two")
	fd.failKill = true
	_, _ = runHost(t, "", "agents", "rm", "one")
	seen := map[string]bool{}
	for _, s := range fd.sessions {
		for _, w := range s.windows {
			for _, p := range w.panes {
				if seen[p.key] {
					t.Fatalf("duplicate key %s: %v", p.key, fd.calls)
				}
				seen[p.key] = true
			}
		}
	}
}

// Review M5: names starting with "-" could be read as tool flags.
func TestNamesStartingWithDashRejected(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	if _, err := runHost(t, "", "agents", "new", "fake", "--project", "demo", "--name=--danger"); err == nil {
		t.Fatal("new accepted a dash name")
	}
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "ok")
	c := onlyConv(t, dir)
	if _, err := runHost(t, "", "agents", "name", c.ID, "--", "-x"); err == nil {
		t.Fatal("name accepted a dash name")
	}
}

// Review M3: after undo of rm the listed pane matches the binding.
func TestLsPaneAfterUndo(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "p")
	c := onlyConv(t, dir)
	mustRun(t, "", "agents", "rm", c.ID)
	mustRun(t, "", "undo")
	var js []map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "", "agents", "ls", "--json")), &js); err != nil {
		t.Fatal(err)
	}
	if len(js) != 1 || js[0]["pane"] != convPane(c.ID) {
		t.Fatalf("ls %v", js)
	}
}

// Review I3: binding edits keep the user's comments and formatting.
func TestBindingEditsKeepComments(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	p := filepath.Join(dir, "config/cairn/projects/demo.toml")
	orig := "# my project, hand written\n" + projectText(t, dir) + "\n# trailing note\n"
	orig = strings.Replace(orig, "[[windows]]", "# the main window\n[[windows]]", 1)
	if err := os.WriteFile(p, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "a")
	if strings.Contains(out, "warning") {
		t.Fatalf("unexpected fallback:\n%s", out)
	}
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "b")
	text := projectText(t, dir)
	for _, want := range []string{"# my project, hand written", "# the main window", "# trailing note"} {
		if !strings.Contains(text, want) {
			t.Fatalf("lost %q:\n%s", want, text)
		}
	}
	l, _ := testStore(dir).List(conv.Filter{})
	for _, c := range l {
		mustRun(t, "", "agents", "rm", c.ID)
	}
	if got := projectText(t, dir); got != orig {
		t.Fatalf("after removing both agents the file differs:\n--- got\n%s\n--- want\n%s", got, orig)
	}
}

func TestConvLabelFallback(t *testing.T) {
	if got := convLabel(conv.Conversation{Tool: "codex", ID: "01JABCDEFGHJKMNPQRSTVWXYZ0"}); got != "codex-vwxyz0" {
		t.Fatalf("label %q", got)
	}
	if got := convLabel(conv.Conversation{Tool: "codex", ID: "01J", Name: "fix\x1blogin"}); strings.ContainsRune(got, 0x1b) {
		t.Fatalf("label %q", got)
	}
}
