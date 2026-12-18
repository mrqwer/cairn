package tmux

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/execx"
)

func TestSessionAttachedArgs(t *testing.T) {
	ctx := context.Background()
	f := &execx.FakeRunner{Responses: map[string]execx.Response{
		"tmux -u -S /tmp/cairn-test/s display-message -p -t %3 #{session_attached}": {Out: []byte("2\n")},
		"tmux -u -S /tmp/cairn-test/s display-message -p -t %4 #{session_attached}": {Out: []byte("0\n")},
	}}
	c := Client{R: f, SocketFile: "/tmp/cairn-test/s", Socket: "ignored"}
	if ok, err := c.SessionAttached(ctx, "%3"); err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	if ok, err := c.SessionAttached(ctx, "%4"); err != nil || ok {
		t.Fatalf("%v %v", ok, err)
	}
	if _, err := c.SessionAttached(ctx, "demo"); err == nil {
		t.Fatal("accepted a non-pane target")
	}
}

func TestSelectPaneArgs(t *testing.T) {
	f := &execx.FakeRunner{Responses: map[string]execx.Response{
		"tmux -u -L s select-window -t %7": {},
		"tmux -u -L s select-pane -t %7":   {},
	}}
	if err := (Client{R: f, Socket: "s"}).SelectPane(context.Background(), "%7"); err != nil {
		t.Fatal(err)
	}
	if len(f.Calls) != 2 {
		t.Fatalf("calls %v", f.Calls)
	}
	if err := (Client{R: f, Socket: "s"}).SelectPane(context.Background(), "demo"); err == nil {
		t.Fatal("accepted a non-pane target")
	}
}

func TestSplitPaneSetsAgentMarker(t *testing.T) {
	want := [][]string{
		{"tmux", "-u", "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", "%1", "-h", "-l", "50%"},
		{"tmux", "-u", "set", "-p", "-t", "%2", "@cairn_p", "demo/agents/1"},
		{"tmux", "-u", "set", "-p", "-t", "%2", "@cairn_agent", "01JX"},
	}
	f := &execx.FakeRunner{Responses: map[string]execx.Response{strings.Join(want[0], " "): {Out: []byte("%2\n")}}}
	for _, c := range want[1:] {
		f.Responses[strings.Join(c, " ")] = execx.Response{}
	}
	if _, err := (Client{R: f}).SplitPane(context.Background(), "%1", "h", 50, PaneSpec{Key: "demo/agents/1", Agent: "01JX"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.Calls, want) {
		t.Fatalf("calls\n got %q\nwant %q", f.Calls, want)
	}
	if _, err := (Client{R: f}).SplitPane(context.Background(), "%1", "h", 50, PaneSpec{Key: "demo/agents/1", Agent: "../x"}); err == nil {
		t.Fatal("bad agent id accepted")
	}
}

// TestPasteTextMultiline: on a private server, a multi-line text with a
// tab, quotes, a ';' and non-ASCII reaches a pane running "cat > out"
// exactly once, ended by one Enter (the text's own trailing newline is
// dropped, so it does not submit twice); the named buffer is gone.
func TestPasteTextMultiline(t *testing.T) {
	c := testServer(t, true)
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	cmd := exec.Command("tmux", "-L", c.Socket, "new-window", "-d", "-P", "-F", "#{pane_id}", "-t", holder+":", "-c", dir, "cat > out")
	cmd.Env = cleanEnv(os.Environ())
	b, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	pane := strings.TrimSpace(string(b))
	waitFor(t, "cat", func() bool { _, err := os.Stat(out); return err == nil })
	text := "line one\n\tline \"two\"; ünï\n"
	if err := c.PasteText(ctxT(t), pane, text); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the text", func() bool { b, _ := os.ReadFile(out); return string(b) == text })
	time.Sleep(200 * time.Millisecond)
	if b, _ := os.ReadFile(out); string(b) != text {
		t.Fatalf("out %q", b)
	}
	if bufs, err := c.output(ctxT(t), "list-buffers", "-F", "#{buffer_name}"); err != nil || strings.Contains(bufs, "cairn") {
		t.Fatalf("buffers left: %v %q", err, bufs)
	}
	// A program that turned bracketed paste on gets the text between the
	// paste markers, the Enter after them: a newline inside does not
	// submit.
	cmd = exec.Command("tmux", "-L", c.Socket, "new-window", "-d", "-P", "-F", "#{pane_id}", "-t", holder+":", "-c", dir,
		`stty raw -echo; printf '\033[?2004h'; exec cat > raw`)
	cmd.Env = cleanEnv(os.Environ())
	if b, err = cmd.Output(); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(dir, "raw")
	waitFor(t, "raw cat", func() bool { _, err := os.Stat(raw); return err == nil })
	if err := c.PasteText(ctxT(t), strings.TrimSpace(string(b)), "a\nb\n"); err != nil {
		t.Fatal(err)
	}
	want := "\x1b[200~a\rb\x1b[201~\r"
	waitFor(t, "the bracketed paste", func() bool { b, _ := os.ReadFile(raw); return string(b) == want })
	if err := c.PasteText(ctxT(t), "notapane", "x"); err == nil {
		t.Fatal("pasted into a non-pane id")
	}
}

// TestPasteTextSettlesBeforeEnter: the Enter reaches the pane only after
// the pasted text had time to settle (a TUI that has not finished taking
// the paste would otherwise read the Enter as part of it), and a context
// cancelled while settling sends no Enter.
func TestPasteTextSettlesBeforeEnter(t *testing.T) {
	c := testServer(t, true)
	dir := t.TempDir()
	cmd := exec.Command("tmux", "-L", c.Socket, "new-window", "-d", "-P", "-F", "#{pane_id}", "-t", holder+":", "-c", dir,
		`stty raw -echo; printf '\033[?2004h'; exec cat > raw`)
	cmd.Env = cleanEnv(os.Environ())
	b, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	pane := strings.TrimSpace(string(b))
	raw := filepath.Join(dir, "raw")
	waitFor(t, "raw cat", func() bool { _, err := os.Stat(raw); return err == nil })
	done := make(chan error, 1)
	go func() { done <- c.PasteText(ctxT(t), pane, "a\nb") }()
	var pasted, entered time.Time
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && entered.IsZero(); time.Sleep(2 * time.Millisecond) {
		got, _ := os.ReadFile(raw)
		if pasted.IsZero() && strings.Contains(string(got), "\x1b[201~") {
			pasted = time.Now()
		}
		if strings.HasSuffix(string(got), "\x1b[201~\r") {
			entered = time.Now()
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if pasted.IsZero() || entered.IsZero() {
		t.Fatal("no paste or no Enter")
	}
	if gap := entered.Sub(pasted); gap < 100*time.Millisecond {
		t.Fatalf("Enter came %v after the paste, want a settle of ~%v", gap, pasteSettle)
	}

	// Cancelled while settling: the text is pasted, no Enter follows.
	if err := os.Truncate(raw, 0); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), pasteSettle/2+50*time.Millisecond)
	defer cancel()
	if err := c.PasteText(ctx, pane, "c"); err == nil {
		t.Fatal("a cancelled paste reported success")
	}
	time.Sleep(pasteSettle + 100*time.Millisecond)
	if got, _ := os.ReadFile(raw); strings.Contains(string(got), "\r") {
		t.Fatalf("Enter sent after cancel: %q", got)
	}
	if bufs, err := c.output(ctxT(t), "list-buffers", "-F", "#{buffer_name}"); err != nil || strings.Contains(bufs, "cairn") {
		t.Fatalf("buffers left: %v %q", err, bufs)
	}
}
