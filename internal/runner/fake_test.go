package runner

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The fake claude/codex is this test binary re-run with RUNNER_FAKE set to
// "claude" or "codex"; RUNNER_SCENARIO picks the behaviour and files under
// RUNNER_FAKE_DIR record what it saw.
func TestMain(m *testing.M) {
	switch os.Getenv("RUNNER_FAKE") {
	case "":
		os.Exit(m.Run())
	case "claude":
		os.Exit(fakeClaude(os.Getenv("RUNNER_SCENARIO")))
	case "codex":
		os.Exit(fakeCodex(os.Getenv("RUNNER_SCENARIO")))
	case "deaf":
		// never reads stdin (a hung agent), ignores polite signals
		signal.Ignore(syscall.SIGTERM, syscall.SIGINT)
		fakeRecord("child.pid", strconv.Itoa(os.Getpid()))
		time.Sleep(time.Minute)
		os.Exit(0)
	case "sleeper":
		signal.Ignore(syscall.SIGTERM, syscall.SIGINT)
		fakeRecord("sleeper.pid", strconv.Itoa(os.Getpid()))
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(2)
}

func fakeRecord(name, text string) {
	_ = os.WriteFile(filepath.Join(os.Getenv("RUNNER_FAKE_DIR"), name), []byte(text), 0o600)
}

func out(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

// hang ignores polite signals, starts a grandchild (to prove the group is
// killed), records its own pid and never answers.
func hang() int {
	signal.Ignore(syscall.SIGTERM, syscall.SIGINT)
	gc := exec.Command(os.Args[0])
	gc.Env = append(os.Environ(), "RUNNER_FAKE=sleeper")
	if gc.Start() == nil {
		for range 300 {
			if _, err := os.Stat(filepath.Join(os.Getenv("RUNNER_FAKE_DIR"), "sleeper.pid")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	fakeRecord("child.pid", strconv.Itoa(os.Getpid()))
	time.Sleep(time.Minute) // stdin closed or not, stay
	return 0
}

func fakeClaude(scenario string) int {
	fakeRecord("args", strings.Join(os.Args[1:], " "))
	sid := "sess-new"
	for i, a := range os.Args {
		if a == "--resume" && i+1 < len(os.Args) {
			sid = os.Args[i+1]
		}
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var m struct {
			Type    string `json:"type"`
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(in.Bytes(), &m) != nil || m.Type != "user" || m.Message.Role != "user" {
			fmt.Fprintln(os.Stderr, "bad input line:", in.Text())
			return 9
		}
		out(map[string]any{"type": "system", "subtype": "init", "session_id": sid})
		switch scenario {
		case "crash":
			out(map[string]any{"type": "assistant", "session_id": sid, "parent_tool_use_id": nil,
				"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "partial"}}}})
			fmt.Fprintln(os.Stderr, "boom: out of cheese")
			return 3
		case "hang":
			return hang()
		case "error":
			out(map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": "Not logged in", "session_id": sid})
			continue
		}
		out(map[string]any{"type": "assistant", "session_id": sid, "parent_tool_use_id": nil,
			"message": map[string]any{"content": []any{
				map[string]any{"type": "text", "text": "hello: " + m.Message.Content},
				map[string]any{"type": "tool_use", "id": "tu1", "name": "Bash", "input": map[string]any{"command": "ls"}},
			}}})
		out(map[string]any{"type": "assistant", "session_id": sid, "parent_tool_use_id": "tu9",
			"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "subagent noise"}}}})
		out(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "hello: " + m.Message.Content, "session_id": sid})
	}
	return 0
}

func fakeCodex(scenario string) int {
	fakeRecord("args", strings.Join(os.Args[1:], " "))
	in := bufio.NewScanner(os.Stdin)
	thread := "thr_new"
	next := func() map[string]json.RawMessage {
		if !in.Scan() {
			return nil
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(in.Bytes(), &m) != nil {
			return map[string]json.RawMessage{}
		}
		return m
	}
	for {
		m := next()
		if m == nil {
			return 0
		}
		if _, ok := m["jsonrpc"]; ok {
			fmt.Fprintln(os.Stderr, "jsonrpc field must be omitted")
			return 9
		}
		var method string
		_ = json.Unmarshal(m["method"], &method)
		id := m["id"]
		switch method {
		case "initialize":
			out(map[string]any{"id": id, "result": map[string]any{"userAgent": "fake"}})
		case "initialized":
		case "thread/start":
			fakeRecord("thread", "start "+string(m["params"]))
			out(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": thread}}})
		case "thread/resume":
			var p struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(m["params"], &p)
			thread = p.ThreadID
			fakeRecord("thread", "resume "+thread)
			fakeRecord("resume-params", string(m["params"]))
			out(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": thread}}})
		case "turn/start":
			var p struct {
				ThreadID string `json:"threadId"`
				Input    []struct{ Type, Text string }
			}
			_ = json.Unmarshal(m["params"], &p)
			if p.ThreadID != thread || len(p.Input) != 1 || p.Input[0].Type != "text" {
				out(map[string]any{"id": id, "error": map[string]any{"code": -32602, "message": "bad turn/start"}})
				continue
			}
			if scenario == "hang" {
				return hang()
			}
			out(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn_1", "status": "inProgress"}}})
			out(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": thread, "turn": map[string]any{"id": "turn_1"}}})
			text := "hello: " + p.Input[0].Text
			switch scenario {
			case "crash":
				fmt.Fprintln(os.Stderr, "boom: out of cheese")
				return 3
			case "approve":
				out(map[string]any{"method": "item/started", "params": map[string]any{"threadId": thread, "turnId": "turn_1",
					"item": map[string]any{"type": "commandExecution", "id": "it1", "command": "ls", "status": "inProgress"}}})
				out(map[string]any{"id": 7, "method": "item/commandExecution/requestApproval", "params": map[string]any{
					"threadId": thread, "turnId": "turn_1", "itemId": "it1", "command": "ls"}})
				r := next()
				var res struct {
					Decision string `json:"decision"`
				}
				_ = json.Unmarshal(r["result"], &res)
				if string(r["id"]) != "7" {
					res.Decision = "wrong id " + string(r["id"])
				}
				text = "decision: " + res.Decision
			case "fail":
				out(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": thread,
					"turn": map[string]any{"id": "turn_1", "status": "failed", "error": map[string]any{"message": "usage limit"}}}})
				continue
			}
			out(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": thread, "turnId": "turn_1", "itemId": "m1", "delta": "hel"}})
			out(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": thread, "turnId": "turn_1",
				"item": map[string]any{"type": "agentMessage", "id": "m1", "text": text}}})
			out(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": thread,
				"turn": map[string]any{"id": "turn_1", "status": "completed"}}})
		}
	}
}
