// Package runner drives claude and codex without a terminal: claude through
// its stream-json print mode, codex through its app-server JSON-RPC. Both are
// normalised to one Event model for the cairn-desk UI.
package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Event is one thing a session reports to the UI.
type Event struct {
	Kind       string // text|tool|approval|turn-end|error|exit
	Text       string
	Tool       string
	Input      json.RawMessage
	ApprovalID string
	SessionID  string
}

// Session is one running conversation with one child process.
type Session interface {
	Send(ctx context.Context, prompt string) error
	Approve(id string, allow bool) error
	Events() <-chan Event
	Stop() error
	ID() string
}

// Spec says what to start. Tool is "claude" or "codex"; Binary overrides the
// executable (default: the tool name on PATH). MCPConfig is a claude-style
// MCP config file ({"mcpServers":{...}}); codex gets its servers as -c flags.
// ApprovalPolicy is codex's approvalPolicy for the thread ("on-request",
// "untrusted", ...; empty: the user's codex config decides); claude ignores it.
type Spec struct {
	Tool, Dir, Resume, Model, Binary string
	MCPConfig                        string
	ApprovalPolicy                   string
	Env                              []string
	Unset                            []string // variables of our environment the child must not see
}

// Start launches the tool and returns its session. For codex it also
// completes the handshake and opens (or resumes) the thread.
func Start(ctx context.Context, s Spec) (Session, error) {
	switch s.Tool {
	case "claude":
		return startClaude(s)
	case "codex":
		return startCodex(ctx, s)
	}
	return nil, fmt.Errorf("runner: unknown tool %q (want claude or codex)", s.Tool)
}

// stopGrace is how long Stop waits after closing stdin before killing.
var stopGrace = 3 * time.Second

// MaxPrompt bounds one prompt; Send refuses larger ones.
const MaxPrompt = 1 << 20

var errPromptSize = fmt.Errorf("runner: prompt over %d bytes", MaxPrompt)

// maxLine bounds one protocol line (a tool result can be large).
const maxLine = 64 << 20

// child is the process plumbing shared by both tools.
type child struct {
	cmd   *exec.Cmd
	grp   *procGroup
	stdin io.WriteCloser
	out   *os.File // read end of stdout
	errb  *tailBuf

	wmu sync.Mutex // serialises stdin writes; stop never takes it

	emu    sync.Mutex // guards events close
	closed bool
	events chan Event

	stopping chan struct{} // closed by Stop
	stopOnce sync.Once
	waited   chan struct{} // closed after cmd.Wait
	waitErr  error
	finished chan struct{} // closed after the exit event

	sidMu sync.Mutex
	sid   string
}

// environ is this process's environment without the unset variables.
func environ(unset []string) []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(unset, func(u string) bool {
			return k == u || runtime.GOOS == "windows" && strings.EqualFold(k, u)
		})
	})
}

func startChild(bin string, args []string, s Spec) (*child, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = s.Dir
	cmd.Env = append(environ(s.Unset), s.Env...)
	grp := newProcGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// Our own pipe: cmd.Wait then never waits on readers, so a grandchild
	// holding stdout cannot keep Wait from returning.
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = pw
	errb := &tailBuf{max: 4096}
	cmd.Stderr = errb
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, fmt.Errorf("runner: start %s: %w", bin, err)
	}
	_ = pw.Close()
	if err := grp.attach(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = pr.Close()
		grp.release()
		return nil, fmt.Errorf("runner: %w", err)
	}
	c := &child{
		cmd: cmd, grp: grp, stdin: stdin, out: pr, errb: errb,
		events:   make(chan Event, 256),
		stopping: make(chan struct{}),
		waited:   make(chan struct{}),
		finished: make(chan struct{}),
	}
	go func() {
		c.waitErr = cmd.Wait()
		// Leftover grandchildren die with the group; that also closes the
		// pipe so the reader sees EOF.
		grp.kill()
		close(c.waited)
		select {
		case <-c.finished:
		case <-time.After(2 * time.Second):
			_ = pr.Close() // something outside the group holds stdout
		}
		grp.release()
	}()
	return c, nil
}

// run reads stdout line by line into handle, then reports the exit.
// midTurn says whether a turn was cut off (reported as an error).
func (c *child) run(handle func(line []byte), midTurn func() bool) {
	r := bufio.NewReaderSize(c.out, 64<<10)
	for {
		line, err := readLine(r)
		if len(line) > 0 {
			handle(line)
		}
		if err != nil {
			break
		}
	}
	<-c.waited
	_ = c.out.Close()
	status := ""
	if c.waitErr != nil {
		status = c.waitErr.Error()
	}
	if !c.isStopping() && (c.waitErr != nil || midTurn()) {
		msg := "process exited"
		if status != "" {
			msg += ": " + status
		}
		if t := strings.TrimSpace(c.errb.String()); t != "" {
			msg += ": " + t
		}
		c.emit(Event{Kind: "error", Text: msg})
	}
	c.emit(Event{Kind: "exit", Text: status})
	c.emu.Lock()
	c.closed = true
	close(c.events)
	c.emu.Unlock()
	close(c.finished)
}

// readLine returns one line without its newline; lines over maxLine are
// dropped (their tail is discarded) rather than buffered without limit.
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		part, isPrefix, err := r.ReadLine()
		if len(buf)+len(part) <= maxLine {
			buf = append(buf, part...)
		} else {
			buf = buf[:0:0]
		}
		if err != nil || !isPrefix {
			return buf, err
		}
	}
}

func (c *child) emit(e Event) {
	if e.SessionID == "" {
		e.SessionID = c.sessionID()
	}
	c.emu.Lock()
	defer c.emu.Unlock()
	if c.closed {
		return
	}
	select {
	case c.events <- e:
	case <-c.stopping:
		// Nobody may be reading any more; never block shutdown.
		select {
		case c.events <- e:
		default:
		}
	}
}

func (c *child) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	select {
	case <-c.waited:
		return errors.New("runner: process has exited")
	case <-c.stopping:
		return errors.New("runner: session is stopping")
	default:
	}
	_, err = c.stdin.Write(append(b, '\n'))
	return err
}

func (c *child) isStopping() bool {
	select {
	case <-c.stopping:
		return true
	default:
		return false
	}
}

// stop closes stdin, waits stopGrace, then kills the whole group. It returns
// once the process is reaped and the events channel is closed.
func (c *child) stop() error {
	c.stopOnce.Do(func() {
		close(c.stopping)
		// Never under wmu: a Send blocked in Write (the child stopped
		// reading) holds it. Closing unblocks that write on unix; on
		// Windows the kill below breaks the pipe. In a goroutine so a
		// close that waits for the pending write cannot hold up the kill.
		go func() { _ = c.stdin.Close() }()
		select {
		case <-c.waited:
		case <-time.After(stopGrace):
			c.grp.kill()
			_ = c.cmd.Process.Kill()
		}
	})
	<-c.waited
	<-c.finished
	return nil
}

func (c *child) setSessionID(id string) {
	if id == "" {
		return
	}
	c.sidMu.Lock()
	c.sid = id
	c.sidMu.Unlock()
}

func (c *child) sessionID() string {
	c.sidMu.Lock()
	defer c.sidMu.Unlock()
	return c.sid
}

// tailBuf keeps the last max bytes written (stderr for error messages).
type tailBuf struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
