package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func startFake(t *testing.T, tool, scenario string, mod func(*Spec)) (Session, string) {
	t.Helper()
	dir := t.TempDir()
	s := Spec{
		Tool:   tool,
		Dir:    dir,
		Binary: os.Args[0],
		Env: []string{
			"RUNNER_FAKE=" + tool, "RUNNER_SCENARIO=" + scenario, "RUNNER_FAKE_DIR=" + dir,
			"HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "XDG_STATE_HOME=" + dir, "XDG_CACHE_HOME=" + dir,
		},
	}
	if mod != nil {
		mod(&s)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := Start(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Stop() })
	return sess, dir
}

// next waits for the next event (fails the test on timeout or close).
func next(t *testing.T, s Session) Event {
	t.Helper()
	select {
	case e, ok := <-s.Events():
		if !ok {
			t.Fatal("events closed")
		}
		return e
	case <-time.After(10 * time.Second):
		t.Fatal("no event within 10s")
	}
	return Event{}
}

// until collects events up to and including the first of kind.
func until(t *testing.T, s Session, kind string) []Event {
	t.Helper()
	var got []Event
	for {
		e := next(t, s)
		got = append(got, e)
		if e.Kind == kind {
			return got
		}
	}
}

func kinds(evs []Event) string {
	var k []string
	for _, e := range evs {
		k = append(k, e.Kind)
	}
	return strings.Join(k, ",")
}

func send(t *testing.T, s Session, prompt string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Send(ctx, prompt); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestClaudeTurnStreamsTextThenTurnEnd(t *testing.T) {
	s, dir := startFake(t, "claude", "ok", func(sp *Spec) { sp.Model = "opus"; sp.MCPConfig = "/x/mcp.json" })
	send(t, s, "hi")
	evs := until(t, s, "turn-end")
	if kinds(evs) != "text,tool,turn-end" {
		t.Fatalf("events = %s", kinds(evs))
	}
	if evs[0].Text != "hello: hi" || evs[0].SessionID != "sess-new" {
		t.Errorf("text event = %+v", evs[0])
	}
	if evs[1].Tool != "Bash" || string(evs[1].Input) != `{"command":"ls"}` {
		t.Errorf("tool event = %+v", evs[1])
	}
	if s.ID() != "sess-new" {
		t.Errorf("ID = %q", s.ID())
	}
	args := readFile(t, filepath.Join(dir, "args"))
	want := "-p --input-format stream-json --output-format stream-json --verbose --model opus --mcp-config /x/mcp.json --permission-prompt-tool mcp__cairn__approve"
	if args != want {
		t.Errorf("args = %q\nwant %q", args, want)
	}
	// A second turn in the same process.
	send(t, s, "again")
	if evs := until(t, s, "turn-end"); evs[0].Text != "hello: again" {
		t.Errorf("second turn = %+v", evs)
	}
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	evs = until(t, s, "exit")
	if kinds(evs) != "exit" {
		t.Errorf("after stop = %s", kinds(evs))
	}
}

func TestClaudeResultErrorIsReported(t *testing.T) {
	s, _ := startFake(t, "claude", "error", nil)
	send(t, s, "hi")
	evs := until(t, s, "turn-end")
	if kinds(evs) != "error,turn-end" || evs[0].Text != "Not logged in" {
		t.Fatalf("events = %+v", evs)
	}
}

func TestClaudeResumePassesID(t *testing.T) {
	s, dir := startFake(t, "claude", "ok", func(sp *Spec) { sp.Resume = "sess-old" })
	if s.ID() != "sess-old" {
		t.Errorf("ID before first turn = %q", s.ID())
	}
	send(t, s, "hi")
	until(t, s, "turn-end")
	if args := readFile(t, filepath.Join(dir, "args")); !strings.Contains(args, "--resume sess-old") {
		t.Errorf("args = %q", args)
	}
	if strings.Contains(readFile(t, filepath.Join(dir, "args")), "--permission-prompt-tool") {
		t.Error("no MCP config, yet a prompt tool was passed")
	}
}

func TestClaudeApprovalRoundTrip(t *testing.T) {
	s, _ := startFake(t, "claude", "ok", nil)
	cs := s.(*ClaudeSession)
	for _, allow := range []bool{true, false} {
		res := make(chan bool, 1)
		go func() {
			ok, _ := cs.AwaitApproval(context.Background(), "Bash", json.RawMessage(`{"command":"rm x"}`))
			res <- ok
		}()
		e := next(t, s)
		if e.Kind != "approval" || e.Tool != "Bash" || e.ApprovalID == "" || string(e.Input) != `{"command":"rm x"}` {
			t.Fatalf("approval event = %+v", e)
		}
		if err := s.Approve(e.ApprovalID, allow); err != nil {
			t.Fatal(err)
		}
		if got := <-res; got != allow {
			t.Errorf("allow = %v, want %v", got, allow)
		}
		if err := s.Approve(e.ApprovalID, true); err == nil {
			t.Error("second answer to the same approval accepted")
		}
	}
}

func TestClaudeApprovalNeverAnsweredDenies(t *testing.T) {
	s, _ := startFake(t, "claude", "ok", nil)
	cs := s.(*ClaudeSession)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	res := make(chan bool, 1)
	go func() {
		ok, _ := cs.AwaitApproval(ctx, "Bash", nil)
		res <- ok
	}()
	if e := next(t, s); e.Kind != "approval" {
		t.Fatalf("event = %+v", e)
	}
	if got := <-res; got {
		t.Error("unanswered approval allowed")
	}
	if e := next(t, s); e.Kind != "error" || !strings.Contains(e.Text, "not answered") {
		t.Errorf("event = %+v", e)
	}
	// And a pending approval is denied when the session stops.
	go func() {
		ok, _ := cs.AwaitApproval(context.Background(), "Bash", nil)
		res <- ok
	}()
	next(t, s)
	_ = s.Stop()
	if got := <-res; got {
		t.Error("approval pending at stop allowed")
	}
}

func TestCodexTurnStreamsTextThenTurnEnd(t *testing.T) {
	mcp := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(mcp, []byte(`{"mcpServers":{"cairn":{"command":"C:\\cairn desk.exe","args":["mcp"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, dir := startFake(t, "codex", "ok", func(sp *Spec) { sp.Model = "gpt-x"; sp.MCPConfig = mcp })
	if s.ID() != "thr_new" {
		t.Errorf("ID = %q", s.ID())
	}
	send(t, s, "hi")
	evs := until(t, s, "turn-end")
	if kinds(evs) != "text,turn-end" || evs[0].Text != "hello: hi" || evs[0].SessionID != "thr_new" {
		t.Fatalf("events = %+v", evs)
	}
	args := readFile(t, filepath.Join(dir, "args"))
	want := `-c mcp_servers.cairn.command="C:\\cairn desk.exe" -c mcp_servers.cairn.args=["mcp"] app-server`
	if args != want {
		t.Errorf("args = %q\nwant %q", args, want)
	}
	if th := readFile(t, filepath.Join(dir, "thread")); !strings.Contains(th, `"model":"gpt-x"`) || !strings.Contains(th, `"cwd":`) {
		t.Errorf("thread/start params = %s", th)
	}
}

func TestCodexFailedTurnIsError(t *testing.T) {
	s, _ := startFake(t, "codex", "fail", nil)
	send(t, s, "hi")
	evs := until(t, s, "turn-end")
	if kinds(evs) != "error,turn-end" || evs[0].Text != "usage limit" {
		t.Fatalf("events = %+v", evs)
	}
}

func TestCodexResumePassesID(t *testing.T) {
	s, dir := startFake(t, "codex", "ok", func(sp *Spec) { sp.Resume = "thr_old" })
	if s.ID() != "thr_old" {
		t.Errorf("ID = %q", s.ID())
	}
	if th := readFile(t, filepath.Join(dir, "thread")); th != "resume thr_old" {
		t.Errorf("thread = %q", th)
	}
	send(t, s, "hi")
	until(t, s, "turn-end")
}

func TestCodexApprovalRoundTrip(t *testing.T) {
	for _, allow := range []bool{true, false} {
		s, _ := startFake(t, "codex", "approve", nil)
		send(t, s, "run ls")
		evs := until(t, s, "approval")
		a := evs[len(evs)-1]
		if kinds(evs) != "tool,approval" || a.Tool != "commandExecution" || !strings.Contains(string(a.Input), `"command":"ls"`) {
			t.Fatalf("events = %+v", evs)
		}
		if err := s.Approve(a.ApprovalID, allow); err != nil {
			t.Fatal(err)
		}
		want := "decision: decline"
		if allow {
			want = "decision: accept"
		}
		if evs := until(t, s, "turn-end"); evs[0].Text != want {
			t.Errorf("after approval = %+v, want %q", evs, want)
		}
	}
}

func TestChildCrashReportsErrorAndExit(t *testing.T) {
	for _, tool := range []string{"claude", "codex"} {
		t.Run(tool, func(t *testing.T) {
			s, _ := startFake(t, tool, "crash", nil)
			send(t, s, "hi")
			evs := until(t, s, "exit")
			n := len(evs)
			if n < 2 || evs[n-2].Kind != "error" || !strings.Contains(evs[n-2].Text, "out of cheese") || !strings.Contains(evs[n-2].Text, "exit status 3") {
				t.Fatalf("events = %+v", evs)
			}
			if _, ok := <-s.Events(); ok {
				t.Error("events not closed after exit")
			}
			if err := s.Send(context.Background(), "again"); err == nil {
				t.Error("send to an exited process succeeded")
			}
		})
	}
}

func TestStopKillsHungChildAndGroup(t *testing.T) {
	old := stopGrace
	stopGrace = 300 * time.Millisecond
	t.Cleanup(func() { stopGrace = old })
	for _, tool := range []string{"claude", "codex"} {
		t.Run(tool, func(t *testing.T) {
			s, dir := startFake(t, tool, "hang", nil)
			go func() { _ = s.Send(context.Background(), "hi") }() // codex waits for a reply that never comes
			var pids []int
			deadline := time.Now().Add(10 * time.Second)
			for _, f := range []string{"child.pid", "sleeper.pid"} {
				for {
					b, err := os.ReadFile(filepath.Join(dir, f))
					if err == nil && len(b) > 0 {
						pid, _ := strconv.Atoi(string(b))
						pids = append(pids, pid)
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("fake never wrote %s", f)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			start := time.Now()
			if err := s.Stop(); err != nil {
				t.Fatal(err)
			}
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("stop took %v", d)
			}
			for i, pid := range pids {
				if !processGone(pid, 3*time.Second, i == 0) {
					t.Errorf("pid %d still running after Stop", pid)
				}
			}
			evs := until(t, s, "exit")
			for _, e := range evs {
				if e.Kind == "error" {
					t.Errorf("stop reported as error: %+v", e)
				}
			}
		})
	}
}

func TestStartUnknownToolAndMissingBinary(t *testing.T) {
	if _, err := Start(context.Background(), Spec{Tool: "agy"}); err == nil {
		t.Error("unknown tool started")
	}
	if _, err := Start(context.Background(), Spec{Tool: "claude", Binary: filepath.Join(t.TempDir(), "nope")}); err == nil {
		t.Error("missing binary started")
	}
}

func TestCodexMCPArgsRejectsBadName(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mcp.json")
	_ = os.WriteFile(p, []byte(`{"mcpServers":{"a.b=c":{"command":"x"}}}`), 0o600)
	if _, err := codexMCPArgs(p); err == nil {
		t.Error("server name with TOML syntax accepted")
	}
}

func TestCodexApprovalPolicyPassed(t *testing.T) {
	_, dir := startFake(t, "codex", "ok", func(sp *Spec) { sp.ApprovalPolicy = "on-request" })
	if th := readFile(t, filepath.Join(dir, "thread")); !strings.Contains(th, `"approvalPolicy":"on-request"`) {
		t.Errorf("thread/start params = %s", th)
	}
	_, dir = startFake(t, "codex", "ok", func(sp *Spec) { sp.Resume = "thr_old"; sp.ApprovalPolicy = "on-request" })
	if p := readFile(t, filepath.Join(dir, "resume-params")); !strings.Contains(p, `"approvalPolicy":"on-request"`) {
		t.Errorf("thread/resume params = %s", p)
	}
	_, dir = startFake(t, "codex", "ok", nil)
	if th := readFile(t, filepath.Join(dir, "thread")); strings.Contains(th, "approvalPolicy") {
		t.Errorf("no policy set, but thread/start params = %s", th)
	}
}

// TestStopWithBlockedWrite: the child stops reading stdin while a prompt
// larger than the pipe buffer is being sent. Send blocks in the write; Stop
// must still close, wait the grace and kill, well under 5 s.
func TestStopWithBlockedWrite(t *testing.T) {
	dir := t.TempDir()
	sess, err := Start(context.Background(), Spec{Tool: "claude", Dir: dir, Binary: os.Args[0],
		Env: []string{"RUNNER_FAKE=deaf", "RUNNER_FAKE_DIR=" + dir, "HOME=" + dir}})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if _, err := os.Stat(filepath.Join(dir, "child.pid")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	sent := make(chan error, 1)
	go func() { sent <- sess.Send(context.Background(), strings.Repeat("x", MaxPrompt)) }()
	select {
	case err := <-sent:
		t.Fatalf("a 1 MiB send to a child that reads nothing returned: %v", err)
	case <-time.After(300 * time.Millisecond): // blocked in the write
	}
	start := time.Now()
	stopped := make(chan struct{})
	go func() { _ = sess.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop hung behind a blocked stdin write")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("stop took %v", d)
	}
	select {
	case err := <-sent:
		if err == nil {
			t.Error("the cut-off send reported success")
		}
	case <-time.After(5 * time.Second):
		t.Error("Send still blocked after Stop")
	}
}

func TestSendRefusesHugePrompt(t *testing.T) {
	for _, tool := range []string{"claude", "codex"} {
		s, _ := startFake(t, tool, "", nil)
		if err := s.Send(context.Background(), strings.Repeat("x", MaxPrompt+1)); err == nil {
			t.Errorf("%s: a prompt over MaxPrompt was sent", tool)
		}
	}
}
