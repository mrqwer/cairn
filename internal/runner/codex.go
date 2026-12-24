package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
)

// CodexSession runs `codex app-server`: JSON-RPC 2.0 over stdio, one message
// per line, the "jsonrpc" field omitted on the wire.
type CodexSession struct {
	*child
	inTurn atomic.Bool

	mu      sync.Mutex
	nextReq int
	calls   map[int]chan rpcReply
	pending map[string]json.RawMessage // approval id -> server request id
}

type rpcReply struct {
	result json.RawMessage
	err    error
}

type rpcMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// codexMCPArgs turns a claude-style MCP config file into codex -c overrides,
// so one file serves both tools.
func codexMCPArgs(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("runner: mcp config: %w", err)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, fmt.Errorf("runner: mcp config %s: %w", path, err)
	}
	names := make([]string, 0, len(cfg.MCPServers))
	for n := range cfg.MCPServers {
		names = append(names, n)
	}
	sort.Strings(names)
	var args []string
	for _, n := range names {
		srv := cfg.MCPServers[n]
		if !validKey(n) || srv.Command == "" {
			return nil, fmt.Errorf("runner: mcp config %s: bad server %q (name [A-Za-z0-9_-], command required)", path, n)
		}
		// A JSON string/array of strings is also a valid TOML value.
		cmd, _ := json.Marshal(srv.Command)
		a, _ := json.Marshal(append([]string{}, srv.Args...))
		args = append(args, "-c", "mcp_servers."+n+".command="+string(cmd), "-c", "mcp_servers."+n+".args="+string(a))
	}
	return args, nil
}

func validKey(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func startCodex(ctx context.Context, s Spec) (*CodexSession, error) {
	bin := s.Binary
	if bin == "" {
		bin = "codex"
	}
	mcp, err := codexMCPArgs(s.MCPConfig)
	if err != nil {
		return nil, err
	}
	c, err := startChild(bin, append(mcp, "app-server"), s)
	if err != nil {
		return nil, err
	}
	cs := &CodexSession{child: c, calls: map[int]chan rpcReply{}, pending: map[string]json.RawMessage{}}
	go c.run(cs.handle, cs.inTurn.Load)
	if err := cs.open(ctx, s); err != nil {
		_ = cs.Stop()
		return nil, err
	}
	return cs, nil
}

func (s *CodexSession) open(ctx context.Context, sp Spec) error {
	if _, err := s.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{"name": "cairn_desk", "title": "cairn-desk", "version": "4.1"},
	}); err != nil {
		return fmt.Errorf("runner: codex initialize: %w", err)
	}
	if err := s.writeJSON(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
		return err
	}
	var res json.RawMessage
	var err error
	if sp.Resume != "" {
		p := map[string]any{"threadId": sp.Resume}
		if sp.ApprovalPolicy != "" {
			p["approvalPolicy"] = sp.ApprovalPolicy
		}
		res, err = s.call(ctx, "thread/resume", p)
	} else {
		p := map[string]any{}
		if sp.ApprovalPolicy != "" {
			p["approvalPolicy"] = sp.ApprovalPolicy
		}
		if sp.Dir != "" {
			p["cwd"] = sp.Dir
		}
		if sp.Model != "" {
			p["model"] = sp.Model
		}
		res, err = s.call(ctx, "thread/start", p)
	}
	if err != nil {
		return fmt.Errorf("runner: codex thread: %w", err)
	}
	var r struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if json.Unmarshal(res, &r) != nil || r.Thread.ID == "" {
		return errors.New("runner: codex thread: no thread id in reply")
	}
	s.setSessionID(r.Thread.ID)
	return nil
}

// call sends a request and waits for its reply.
func (s *CodexSession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ch := make(chan rpcReply, 1)
	s.mu.Lock()
	s.nextReq++
	id := s.nextReq
	s.calls[id] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.calls, id)
		s.mu.Unlock()
	}()
	if err := s.writeJSON(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.finished:
		return nil, errors.New("runner: codex exited")
	}
}

// Send starts a turn with prompt.
func (s *CodexSession) Send(ctx context.Context, prompt string) error {
	if len(prompt) > MaxPrompt {
		return errPromptSize
	}
	s.inTurn.Store(true)
	_, err := s.call(ctx, "turn/start", map[string]any{
		"threadId": s.ID(),
		"input":    []any{map[string]any{"type": "text", "text": prompt}},
	})
	if err != nil {
		s.inTurn.Store(false)
	}
	return err
}

// Approve answers a server-initiated approval request.
func (s *CodexSession) Approve(id string, allow bool) error {
	s.mu.Lock()
	reqID, ok := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("runner: no pending approval %q", id)
	}
	decision := "decline"
	if allow {
		decision = "accept"
	}
	return s.writeJSON(map[string]any{"id": reqID, "result": map[string]any{"decision": decision}})
}

// Events streams what codex does; closed after the exit event.
func (s *CodexSession) Events() <-chan Event { return s.events }

// Stop ends the process: close stdin, wait, then kill its group.
func (s *CodexSession) Stop() error { return s.stop() }

// ID is the codex thread id.
func (s *CodexSession) ID() string { return s.sessionID() }

var approvalMethods = map[string]string{
	"item/commandExecution/requestApproval": "commandExecution",
	"item/fileChange/requestApproval":       "fileChange",
}

func (s *CodexSession) handle(line []byte) {
	var m rpcMsg
	if json.Unmarshal(line, &m) != nil {
		return
	}
	hasID := len(m.ID) > 0 && string(m.ID) != "null"
	switch {
	case hasID && m.Method != "":
		s.serverRequest(m)
	case hasID:
		id, err := strconv.Atoi(string(m.ID))
		if err != nil {
			return
		}
		s.mu.Lock()
		ch := s.calls[id]
		s.mu.Unlock()
		if ch == nil {
			return
		}
		r := rpcReply{result: m.Result}
		if m.Error != nil {
			r.err = fmt.Errorf("%s (code %d)", m.Error.Message, m.Error.Code)
		}
		ch <- r
	default:
		s.notification(m.Method, m.Params)
	}
}

func (s *CodexSession) serverRequest(m rpcMsg) {
	tool, ok := approvalMethods[m.Method]
	if !ok {
		_ = s.writeJSON(map[string]any{"id": m.ID, "error": map[string]any{
			"code": -32601, "message": "cairn-desk does not handle " + m.Method,
		}})
		return
	}
	s.mu.Lock()
	s.nextReq++
	id := "c" + strconv.Itoa(s.nextReq)
	s.pending[id] = m.ID
	s.mu.Unlock()
	s.emit(Event{Kind: "approval", Tool: tool, Input: m.Params, ApprovalID: id})
}

func (s *CodexSession) notification(method string, params json.RawMessage) {
	switch method {
	case "item/started", "item/completed":
		var p struct {
			Item struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		switch {
		case p.Item.Type == "agentMessage" && method == "item/completed":
			// Whole message once; deltas are not forwarded (claude does
			// the same without partial messages).
			if p.Item.Text != "" {
				s.emit(Event{Kind: "text", Text: p.Item.Text})
			}
		case method == "item/started" && p.Item.Type != "agentMessage" && p.Item.Type != "userMessage" && p.Item.Type != "reasoning":
			var raw struct {
				Item json.RawMessage `json:"item"`
			}
			_ = json.Unmarshal(params, &raw)
			s.emit(Event{Kind: "tool", Tool: p.Item.Type, Input: raw.Item})
		}
	case "turn/completed":
		s.inTurn.Store(false)
		s.mu.Lock()
		clear(s.pending) // an approval cannot outlive its turn
		s.mu.Unlock()
		var p struct {
			Turn struct {
				Status string `json:"status"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"turn"`
		}
		_ = json.Unmarshal(params, &p)
		if p.Turn.Status == "failed" {
			msg := "turn failed"
			if p.Turn.Error != nil && p.Turn.Error.Message != "" {
				msg = p.Turn.Error.Message
			}
			s.emit(Event{Kind: "error", Text: msg})
		}
		s.emit(Event{Kind: "turn-end", Text: p.Turn.Status})
	case "error":
		var p struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			WillRetry bool `json:"willRetry"`
		}
		_ = json.Unmarshal(params, &p)
		if !p.WillRetry && p.Error.Message != "" {
			s.emit(Event{Kind: "error", Text: p.Error.Message})
		}
	}
}
