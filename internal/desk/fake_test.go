package desk

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as the fakes: "mcp" as first argument runs our
// real MCP server (what claude would start), DESK_FAKE=claude|codex runs a
// fake agent. Nothing real is ever started.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		if err := runTestMCP(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if f := os.Getenv("DESK_ENV_OUT"); f != "" {
		got := "unset"
		for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
			if v := os.Getenv(k); v != "" && strings.HasPrefix(strings.ToLower(k), os.Getenv("DESK_FAKE")) {
				got = k + "=" + v
			}
		}
		_ = os.WriteFile(f, []byte(got), 0o600)
	}
	switch os.Getenv("DESK_FAKE") {
	case "claude":
		os.Exit(fakeClaude())
	case "codex":
		os.Exit(fakeCodex())
	case "term":
		os.Exit(fakeTerm())
	case "exit": // ends on its own at once
		os.Exit(0)
	case "deaf": // a hung agent: never reads stdin
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	home, err := os.MkdirTemp("", "desk-home")
	if err != nil {
		panic(err)
	}
	for _, k := range []string{"HOME", "XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "USERPROFILE", "LocalAppData"} {
		_ = os.Setenv(k, home)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

func emit(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func fakeClaude() int {
	sid := "sess-new"
	mcpConfig := ""
	for i, a := range os.Args {
		if a == "--resume" && i+1 < len(os.Args) {
			sid = os.Args[i+1]
		}
		if a == "--mcp-config" && i+1 < len(os.Args) {
			mcpConfig = os.Args[i+1]
		}
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var m struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(in.Bytes(), &m) != nil {
			return 9
		}
		emit(map[string]any{"type": "system", "subtype": "init", "session_id": sid})
		text := "echo: " + m.Message.Content
		if m.Message.Content == "approve-me" {
			res, err := callApprove(mcpConfig)
			if err != nil {
				fmt.Fprintln(os.Stderr, "approve:", err)
				return 4
			}
			text = "approve result: " + res
		}
		emit(map[string]any{"type": "assistant", "session_id": sid, "parent_tool_use_id": nil,
			"message": map[string]any{"content": []any{
				map[string]any{"type": "text", "text": text},
				map[string]any{"type": "tool_use", "id": "tu1", "name": "Bash", "input": map[string]any{"command": "ls"}},
			}}})
		emit(map[string]any{"type": "result", "subtype": "success", "result": text, "session_id": sid})
	}
	return 0
}

// callApprove does what claude does with --permission-prompt-tool: start
// the MCP server from the config and call its approve tool.
func callApprove(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return "", err
	}
	srv, ok := cfg.MCPServers["cairn"]
	if !ok {
		return "", fmt.Errorf("no cairn server in %s", b)
	}
	cmd := exec.Command(srv.Command, srv.Args...)
	cmd.Env = os.Environ()
	for k, v := range srv.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Env = append(cmd.Env, "DESK_FAKE=")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		return "", err
	}
	defer func() { _ = stdin.Close(); _ = cmd.Wait() }()
	r := bufio.NewScanner(stdout)
	r.Buffer(make([]byte, 1<<20), 1<<20)
	send := func(v any) { b, _ := json.Marshal(v); _, _ = stdin.Write(append(b, '\n')) }
	reply := func(id int) (json.RawMessage, error) {
		for r.Scan() {
			var m struct {
				ID     *int            `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if json.Unmarshal(r.Bytes(), &m) == nil && m.ID != nil && *m.ID == id {
				if m.Error != nil {
					return nil, fmt.Errorf("rpc error %s", m.Error)
				}
				return m.Result, nil
			}
		}
		return nil, fmt.Errorf("mcp closed: %v", r.Err())
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "fake", "version": "1"}}})
	if _, err := reply(1); err != nil {
		return "", err
	}
	send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{
		"name": "approve", "arguments": map[string]any{"tool_name": "Bash", "input": map[string]any{"command": "ls"}, "tool_use_id": "tu1"}}})
	res, err := reply(2)
	if err != nil {
		return "", err
	}
	var out struct {
		Content []struct{ Type, Text string } `json:"content"`
	}
	if err := json.Unmarshal(res, &out); err != nil || len(out.Content) != 1 || out.Content[0].Type != "text" {
		return "", fmt.Errorf("want one text block, got %s", res)
	}
	return out.Content[0].Text, nil
}

func fakeCodex() int {
	if f := os.Getenv("DESK_CODEX_ARGS"); f != "" {
		b, _ := json.Marshal(os.Args[1:])
		_ = os.WriteFile(f, b, 0o600)
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(in.Bytes(), &m) != nil {
			return 9
		}
		switch m.Method {
		case "initialize":
			emit(map[string]any{"id": m.ID, "result": map[string]any{}})
		case "thread/start", "thread/resume":
			if !strings.Contains(string(m.Params), `"approvalPolicy":"on-request"`) {
				fmt.Fprintln(os.Stderr, "no approvalPolicy:", string(m.Params))
				return 5
			}
			emit(map[string]any{"id": m.ID, "result": map[string]any{"thread": map[string]any{"id": "thr-1"}}})
		case "turn/start":
			emit(map[string]any{"id": m.ID, "result": map[string]any{}})
			emit(map[string]any{"id": 77, "method": "item/commandExecution/requestApproval", "params": map[string]any{"command": "ls"}})
		case "":
			if string(m.ID) == "77" {
				var r struct{ Decision string }
				_ = json.Unmarshal(m.Result, &r)
				emit(map[string]any{"method": "item/completed", "params": map[string]any{"item": map[string]any{"type": "agentMessage", "text": "decision: " + r.Decision}}})
				emit(map[string]any{"method": "turn/completed", "params": map[string]any{"turn": map[string]any{"status": "completed"}}})
			}
		}
	}
	return 0
}

// runTestMCP is `cairn-desk mcp [--state DIR] [--no-approve]` as the test
// binary (the same flags main parses).
func runTestMCP() error {
	state, approve := "", true
	for i := 2; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--state":
			if i+1 < len(os.Args) {
				state = os.Args[i+1]
				i++
			}
		case "--no-approve":
			approve = false
		}
	}
	return RunMCP(context.Background(), os.Stdin, os.Stdout, os.Stderr, os.Getenv, state, approve)
}
