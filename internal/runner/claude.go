package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
)

// ApproveTool is the --permission-prompt-tool name: cairn-desk's MCP server
// registered as "cairn" serves the "approve" tool.
const ApproveTool = "mcp__cairn__approve"

// ClaudeSession runs `claude -p` in stream-json mode. Prompts go in as user
// message lines; approvals come from the MCP approve tool via AwaitApproval.
type ClaudeSession struct {
	*child
	inTurn atomic.Bool

	amu     sync.Mutex
	pending map[string]chan bool
	nextID  int
}

func claudeArgs(s Spec) []string {
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}
	if s.Resume != "" {
		args = append(args, "--resume", s.Resume)
	}
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	if s.MCPConfig != "" {
		// Without our MCP server there is nobody to ask: claude then
		// denies whatever needs approval, which is the safe default.
		args = append(args, "--mcp-config", s.MCPConfig, "--permission-prompt-tool", ApproveTool)
	}
	return args
}

func startClaude(s Spec) (*ClaudeSession, error) {
	bin := s.Binary
	if bin == "" {
		bin = "claude"
	}
	c, err := startChild(bin, claudeArgs(s), s)
	if err != nil {
		return nil, err
	}
	c.setSessionID(s.Resume)
	cs := &ClaudeSession{child: c, pending: map[string]chan bool{}}
	go c.run(cs.handle, cs.inTurn.Load)
	return cs, nil
}

// Send starts a turn with prompt.
func (s *ClaudeSession) Send(ctx context.Context, prompt string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(prompt) > MaxPrompt {
		return errPromptSize
	}
	s.inTurn.Store(true)
	return s.writeJSON(map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": prompt},
		"parent_tool_use_id": nil,
	})
}

// Events streams what claude does; closed after the exit event.
func (s *ClaudeSession) Events() <-chan Event { return s.events }

// Stop ends the process: close stdin, wait, then kill its group.
func (s *ClaudeSession) Stop() error { return s.stop() }

// ID is claude's session id (from the init message, or the resumed one).
func (s *ClaudeSession) ID() string { return s.sessionID() }

// AwaitApproval is what the MCP approve tool calls: it emits an approval
// event and blocks until Approve answers it. It denies when ctx ends or the
// session is gone, so an unanswered approval never runs a tool.
func (s *ClaudeSession) AwaitApproval(ctx context.Context, tool string, input json.RawMessage) (bool, error) {
	ch := make(chan bool, 1)
	s.amu.Lock()
	s.nextID++
	id := "a" + strconv.Itoa(s.nextID)
	s.pending[id] = ch
	s.amu.Unlock()
	defer func() {
		s.amu.Lock()
		delete(s.pending, id)
		s.amu.Unlock()
	}()
	s.emit(Event{Kind: "approval", Tool: tool, Input: input, ApprovalID: id})
	select {
	case allow := <-ch:
		return allow, nil
	case <-ctx.Done():
		s.emit(Event{Kind: "error", Text: "approval " + id + " for " + tool + " was not answered: denied"})
		return false, ctx.Err()
	case <-s.finished:
		return false, fmt.Errorf("runner: session ended before approval %s was answered", id)
	}
}

// Approve answers a pending approval.
func (s *ClaudeSession) Approve(id string, allow bool) error {
	s.amu.Lock()
	ch, ok := s.pending[id]
	delete(s.pending, id)
	s.amu.Unlock()
	if !ok {
		return fmt.Errorf("runner: no pending approval %q", id)
	}
	ch <- allow
	return nil
}

type claudeMsg struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	IsError   bool   `json:"is_error"`
	Result    string `json:"result"`
	Message   struct {
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	} `json:"message"`
	ParentToolUseID *string `json:"parent_tool_use_id"`
}

func (s *ClaudeSession) handle(line []byte) {
	var m claudeMsg
	if json.Unmarshal(line, &m) != nil {
		return // not protocol output
	}
	s.setSessionID(m.SessionID)
	switch m.Type {
	case "assistant":
		if m.ParentToolUseID != nil {
			return // a subagent's own messages
		}
		for _, b := range m.Message.Content {
			switch b.Type {
			case "text":
				if b.Text != "" {
					s.emit(Event{Kind: "text", Text: b.Text})
				}
			case "tool_use":
				s.emit(Event{Kind: "tool", Tool: b.Name, Input: b.Input})
			}
		}
	case "result":
		s.inTurn.Store(false)
		if m.IsError || (m.Subtype != "" && m.Subtype != "success") {
			msg := m.Result
			if msg == "" {
				msg = m.Subtype
			}
			s.emit(Event{Kind: "error", Text: msg})
		}
		s.emit(Event{Kind: "turn-end", Text: m.Result})
	}
}
