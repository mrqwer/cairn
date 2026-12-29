//go:build linux || darwin

package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type session struct {
	t     *testing.T
	state string
	out   *syncBuf
	keys  *io.PipeWriter
	info  Info
	c     *Client
	done  chan int
	stop  context.CancelFunc
	err   error
}

// start hosts the fake tool.
func start(t *testing.T, kind string, turn time.Duration, quiet time.Duration, extraEnv ...string) *session {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	s := &session{t: t, state: filepath.Join(home, "state"), out: &syncBuf{}, done: make(chan int, 1)}
	pr, pw := io.Pipe()
	s.keys = pw
	ready := make(chan Info, 1)
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "HOST_TEST_ROLE=tool", "FAKE_KIND=" + kind,
		"FAKE_TURN=" + strconv.Itoa(int(turn/time.Millisecond))}
	env = append(env, extraEnv...)
	ctx, cancel := context.WithCancel(context.Background())
	s.stop = cancel
	t.Cleanup(func() {
		cancel()
		_ = pw.Close()
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
			t.Error("host did not end")
		}
	})
	go func() {
		code, err := Run(ctx, Options{State: s.state, Tool: kind, Bin: self, Env: env, Dir: home, Self: self,
			Stdin: pr, Stdout: s.out, Quiet: quiet, Settle: 20 * time.Millisecond, Grace: 5 * time.Second,
			Ready: func(i Info) { ready <- i }})
		s.err = err
		s.done <- code
	}()
	select {
	case s.info = <-ready:
	case code := <-s.done:
		t.Fatalf("host ended early: %d %v", code, s.err)
	case <-time.After(10 * time.Second):
		t.Fatal("host not ready")
	}
	s.c, err = Dial(s.info)
	if err != nil {
		t.Fatal(err)
	}
	s.waitOut("fake ready")
	return s
}

func (s *session) waitOut(sub string) {
	s.t.Helper()
	s.waitFor(sub, func() bool { return strings.Contains(s.out.String(), sub) })
}

func (s *session) waitFor(what string, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	s.t.Fatalf("timed out waiting for %s; output:\n%s", what, s.out.String())
}

func (s *session) key(k string) {
	s.t.Helper()
	if _, err := s.keys.Write([]byte(k)); err != nil {
		s.t.Fatal(err)
	}
}

func (s *session) send(text, from string) Item {
	s.t.Helper()
	it, _, err := s.c.Send(context.Background(), text, from)
	if err != nil {
		s.t.Fatal(err)
	}
	return it
}

func (s *session) state0() Status {
	s.t.Helper()
	st, err := s.c.Status(context.Background())
	if err != nil {
		s.t.Fatal(err)
	}
	return st
}

func TestTerminalPassthrough(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 100*time.Millisecond)
	s.key("hello\r")
	s.waitOut(`got: "hello"`)
	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	if st := s.state0(); st.Conversation != "sess-1" {
		t.Fatalf("conversation %q", st.Conversation)
	}
	infos, err := List(s.state)
	if err != nil || len(infos) != 1 || infos[0].Conversation != "sess-1" || infos[0].Child <= 0 {
		t.Fatalf("List = %+v, %v", infos, err)
	}
}

func TestQueueInOrderAfterIdle(t *testing.T) {
	s := start(t, "claude", 300*time.Millisecond, 100*time.Millisecond)
	s.send("one", "ui")
	s.send("two\nlines", "cli")
	_, pos, err := s.c.Send(context.Background(), "three", "ui")
	if err != nil || pos < 1 {
		t.Fatal(pos, err)
	}
	s.waitOut(`got: "three"`)
	out := s.out.String()
	i1, i2, i3 := strings.Index(out, `got: "one"`), strings.Index(out, `got: "two\nlines"`), strings.Index(out, `got: "three"`)
	if i1 < 0 || i2 < i1 || i3 < i2 || strings.Contains(out, "OVERLAP") {
		t.Fatalf("order or overlap wrong:\n%s", out)
	}
}

func TestQueueWaitsForQuietTerminal(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, time.Second)
	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	s.key("ab\x7f\x7f") // typed and erased: the line is empty again
	at := time.Now()
	s.send("queued", "cli")
	s.waitOut(`got: "queued"`)
	if d := time.Since(at); d < 900*time.Millisecond {
		t.Fatalf("typed %v after a keystroke, want ≥ 1s", d)
	}
}

// A half-typed draft is never merged with a queued message: the queue is
// held (and says so) until the line is sent or emptied.
func TestQueueHeldWhileDraft(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 100*time.Millisecond)
	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	s.key("please do not ")
	s.send("rm -rf build", "cli")
	time.Sleep(600 * time.Millisecond)
	if st := s.state0(); !strings.HasPrefix(st.Held, heldDraft+" (14 characters typed at ") || st.QueueLen != 1 || strings.Contains(s.out.String(), "rm -rf") {
		t.Fatalf("not held: %+v\n%s", st, s.out.String())
	}
	s.key("\r") // the person sends the draft
	s.waitOut(`got: "please do not "`)
	s.waitOut(`got: "rm -rf build"`)

	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	s.key("x\x1b[A") // an arrow (history?): unsure, hold
	s.send("second", "ui")
	time.Sleep(400 * time.Millisecond)
	if st := s.state0(); st.Held == "" || strings.Contains(s.out.String(), "second") {
		t.Fatalf("not held after an arrow: %+v", st)
	}
	s.key("\x15") // ^U empties the line
	s.waitOut(`got: "second"`)
	if st := s.state0(); st.Held != "" {
		t.Fatalf("still held: %+v", st)
	}
}

// Keys that do not edit the input line (Shift+Tab, ^O, Tab, arrows) do
// not hold the queue; Esc Esc (claude empties the line) releases it.
func TestNonEditingKeysDoNotHold(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond)
	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	s.key("\x1b[Z")
	s.key("\x0f")
	s.key("\t\x1b[A\x1b[B")
	if st := s.state0(); st.Held != "" {
		t.Fatalf("held by non-editing keys: %+v", st)
	}
	s.send("from phone", "ui")
	s.waitOut("from phone")

	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	s.key("abc")
	s.send("x2", "ui")
	s.waitFor("held", func() bool { return s.state0().Held != "" })
	s.key("\x1b")
	time.Sleep(100 * time.Millisecond)
	s.key("\x1b")
	s.waitOut(`got: "x2"`)
}

// claude's backslash-Enter is a newline: the draft stays.
func TestBackslashEnterKeepsDraft(t *testing.T) {
	var p inputParser
	h := &host{}
	for _, e := range p.parse([]byte("please do not \\\r")) {
		h.fold(e, time.Now())
	}
	if h.held() == "" {
		t.Fatalf("draft after backslash-Enter not held (draft=%d)", h.draft)
	}
	for _, e := range p.parse([]byte("x\r")) {
		h.fold(e, time.Now())
	}
	if h.held() != "" {
		t.Fatal("Enter did not send the line")
	}
}

// "Type anyway": the person releases a held queue from the UI or CLI.
func TestReleaseTypesDespiteDraft(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond)
	ctx := context.Background()
	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	if err := s.c.Release(ctx); err == nil {
		t.Fatal("release of an empty queue worked")
	}
	s.key("keep ")
	s.send("one", "cli")
	s.send("two", "cli")
	s.waitFor("held", func() bool { return s.state0().Held != "" })
	if err := s.c.Release(ctx); err != nil {
		t.Fatal(err)
	}
	s.waitOut(`got: "keep one"`) // the person chose to send the line with it
	s.waitOut(`got: "two"`)      // the line is empty after that Enter
}

// Terminal reports are not the person: they neither answer a prompt nor
// start a draft nor reset the quiet timer.
func TestTerminalReportsIgnored(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 100*time.Millisecond)
	ctx := context.Background()
	s.send("perm ls", "ui")
	var ap []Approval
	s.waitFor("approval", func() bool { ap, _ = s.c.Approvals(ctx); return len(ap) == 1 })
	s.key("\x1b[O\x1b[I\x1b[<0;10;5M\x1b[12;40R\x1b[?62;22c\x1b]11;rgb:0000/0000/0000\x07")
	if l, _ := s.c.Approvals(ctx); len(l) != 1 {
		t.Fatalf("reports hid the card: %+v", l)
	}
	if err := s.c.Answer(ctx, ap[0].ID, true); err != nil {
		t.Fatal(err)
	}
	s.waitOut("allowed")
	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	if st := s.state0(); st.Held != "" {
		t.Fatalf("reports made a draft: %+v", st)
	}
}

// claude's prompt answered "No" in the terminal with "3" (or arrows and
// Enter): no Stop hook runs, yet the queue goes on after the grace.
func TestTerminalNoDoesNotBlockQueue(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond)
	ctx := context.Background()
	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	bash := map[string]any{"session_id": "sess-1", "tool_name": "Bash", "tool_input": map[string]any{"command": "rm x"}}
	s.hookEv("PreToolUse", bash)
	s.hookEv("PermissionRequest", bash)
	ap, _ := s.c.Approvals(ctx)
	if len(ap) != 1 {
		t.Fatalf("approvals %+v", ap)
	}
	s.key("\x1b[B") // an arrow: the prompt is the terminal's now
	if err := s.c.Answer(ctx, ap[0].ID, true); !errors.Is(err, ErrAnswered) {
		t.Fatalf("answer after a terminal key: %v", err)
	}
	s.key("\r")
	if st := s.state0(); st.State != StateWorking || st.Held != "" {
		t.Fatalf("state after the terminal answered: %+v", st)
	}
	s.send("after", "ui")
	s.waitOut(`got: "after"`) // after Grace (5 s) without a hook
}

// Parallel calls: an auto-allowed Read finishing leaves the Bash prompt.
func TestPostToolUseClosesOnlyItsPrompt(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond)
	ctx := context.Background()
	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	bash := map[string]any{"session_id": "sess-1", "tool_name": "Bash", "tool_input": map[string]any{"command": "make"}}
	s.hookEv("PreToolUse", map[string]any{"session_id": "sess-1", "tool_name": "Read", "tool_input": map[string]any{"file_path": "/a"}})
	s.hookEv("PreToolUse", bash)
	s.hookEv("PermissionRequest", bash)
	s.hookEv("PostToolUse", map[string]any{"session_id": "sess-1", "tool_name": "Read", "tool_input": map[string]any{"file_path": "/a"}})
	if l, _ := s.c.Approvals(ctx); len(l) != 1 || s.state0().State != StateWaits {
		t.Fatalf("Bash prompt gone: %+v %+v", l, s.state0())
	}
	s.hookEv("PostToolUse", bash)
	if l, _ := s.c.Approvals(ctx); len(l) != 0 || s.state0().State != StateWorking {
		t.Fatalf("Bash prompt kept: %+v %+v", l, s.state0())
	}
}

func (s *session) hookEv(ev string, in map[string]any) {
	s.t.Helper()
	b, _ := json.Marshal(in)
	if _, err := s.c.call(context.Background(), request{Op: "hook", Event: ev, Payload: b}); err != nil {
		s.t.Fatal(err)
	}
}

func TestDropAndMove(t *testing.T) {
	s := start(t, "claude", 1500*time.Millisecond, 50*time.Millisecond)
	s.send("first", "ui")
	s.waitOut(`got: "first"`)
	a, b, c := s.send("a", "ui"), s.send("b", "cli"), s.send("c", "ui")
	ctx := context.Background()
	if err := s.c.Drop(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.c.Move(ctx, c.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.c.Move(ctx, a.ID, 5); err == nil {
		t.Fatal("move past the end worked")
	}
	if err := s.c.Drop(ctx, b.ID); err == nil {
		t.Fatal("second drop worked")
	}
	q, err := s.c.Queue(ctx)
	if err != nil || len(q) != 2 || q[0].ID != c.ID || q[1].ID != a.ID || q[0].From != "ui" {
		t.Fatalf("queue %+v %v", q, err)
	}
	s.waitOut(`got: "a"`)
	out := s.out.String()
	if strings.Index(out, `got: "c"`) > strings.Index(out, `got: "a"`) || strings.Contains(out, `got: "b"`) {
		t.Fatalf("wrong order:\n%s", out)
	}
}

func TestApprovalFromAPI(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond)
	ctx := context.Background()
	s.send("perm ls -la", "ui")
	var ap []Approval
	s.waitFor("approval", func() bool { ap, _ = s.c.Approvals(ctx); return len(ap) == 1 })
	if ap[0].Tool != "Bash" || ap[0].Summary != "ls -la" || s.state0().State != StateWaits {
		t.Fatalf("approval %+v state %v", ap, s.state0())
	}
	s.send("after", "cli") // waits for the prompt to be answered
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(s.out.String(), `"after"`) {
		t.Fatal("typed while a prompt was open")
	}
	if err := s.c.Answer(ctx, ap[0].ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.c.Answer(ctx, ap[0].ID, false); !errors.Is(err, ErrAnswered) {
		t.Fatalf("second answer: %v", err)
	}
	s.waitOut("allowed")
	s.waitOut(`got: "after"`)
	if err := s.c.Answer(ctx, "deadbeef", true); err == nil || errors.Is(err, ErrAnswered) {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestApprovalFromTerminalFirst(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond)
	ctx := context.Background()
	s.send("perm rm x", "ui")
	var ap []Approval
	s.waitFor("approval", func() bool { ap, _ = s.c.Approvals(ctx); return len(ap) == 1 })
	s.key("\x1b")
	s.waitOut("denied")
	if err := s.c.Answer(ctx, ap[0].ID, true); !errors.Is(err, ErrAnswered) {
		t.Fatalf("answer after the terminal: %v", err)
	}
	s.waitFor("card gone", func() bool { l, _ := s.c.Approvals(ctx); return len(l) == 0 })
	if strings.Contains(s.out.String(), "allowed") {
		t.Fatal("allowed after deny")
	}
}

func TestExitCodeAndCleanup(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond)
	s.key("exit 7\r")
	select {
	case code := <-s.done:
		s.done <- code // for Cleanup
		if code != 7 || s.err != nil {
			t.Fatalf("code %d err %v", code, s.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no exit")
	}
	es, _ := os.ReadDir(HostsDir(s.state))
	if len(es) != 0 {
		t.Fatalf("left %v", es)
	}
	if infos, _ := List(s.state); len(infos) != 0 {
		t.Fatalf("listed %+v", infos)
	}
}

func TestHangupEndsSession(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond)
	s.stop()
	select {
	case code := <-s.done:
		s.done <- code
		if code != 129 {
			t.Fatalf("code %d, want 129 (SIGHUP)", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no exit")
	}
}

func TestCodexNotify(t *testing.T) {
	s := start(t, "codex", 300*time.Millisecond, 50*time.Millisecond)
	s.send("hi", "cli")
	s.waitOut(`got: "hi"`)
	if st := s.state0(); st.State != StateWorking {
		t.Fatalf("state %+v during the turn", st)
	}
	s.waitFor("idle", func() bool { st := s.state0(); return st.State == StateIdle && st.Conversation == "thread-9" })
}

func TestChannelPrivate(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond)
	for p, want := range map[string]os.FileMode{HostsDir(s.state): 0o700, s.info.Endpoint: 0o600,
		filepath.Join(HostsDir(s.state), s.info.ID+".json"): 0o600} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != want {
			t.Fatalf("%s: %v %v", p, fi.Mode(), err)
		}
	}
	bad := s.info
	bad.Secret = "nope"
	if _, err := Dial(bad); err == nil || !strings.Contains(err.Error(), "wrong secret") {
		t.Fatalf("wrong secret: %v", err)
	}
	if _, _, err := s.c.Send(context.Background(), "x", "web"); err == nil {
		t.Fatal("bad from accepted")
	}
	if _, _, err := s.c.Send(context.Background(), " \n", "ui"); err == nil {
		t.Fatal("empty text accepted")
	}
}

// A real host with CAIRN_DESK_DEBUG_INPUT=1 in its environment writes
// <state>/hosts/<id>-input.log; terminal replies add nothing to it.
func TestInputDebugLogFromRun(t *testing.T) {
	s := start(t, "claude", 50*time.Millisecond, 50*time.Millisecond, "CAIRN_DESK_DEBUG_INPUT=1")
	s.waitFor("idle", func() bool { return s.state0().State == StateIdle })
	s.key(replies["XTVERSION"] + replies["DECRPSS"] + replies["OSC 11 ST"])
	s.key("draft")
	s.waitFor("held", func() bool { return s.state0().Held != "" })
	p := inputLogPath(HostsDir(s.state), s.info.ID)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if l := strings.TrimSpace(string(b)); strings.Count(l, "\n") != 0 || !strings.Contains(l, `draft on reason="typed" chars=1 state=idle input="<text:5>"`) {
		t.Fatalf("log:\n%s", b)
	}
}
