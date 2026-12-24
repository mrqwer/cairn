// Package mcp is a minimal Model Context Protocol server over stdio:
// newline-delimited JSON-RPC 2.0 with tools and prompts.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

const (
	protocolVersion = "2025-06-18"
	maxLine         = 4 << 20 // without the newline

	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// errCancelled marks a call the client gave up on: it gets no response.
var errCancelled = errors.New("mcp: cancelled by client")

// Tool is one tool offered to the client. Schema is the JSON Schema of the
// arguments object; empty means any object. Call may block (for example on a
// human approval) and must return when ctx is canceled. Calls run concurrently; notifications/cancelled
// cancels a call's ctx and drops its response.
type Tool struct {
	Name, Description string
	Schema            json.RawMessage
	Call              func(ctx context.Context, args json.RawMessage) (string, error)
}

// Prompt is a prompt template the client offers its user (in Claude Code a slash command,
// /mcp__<server>__<name>). Get returns the text of the user message for the given
// arguments; a required argument is always present when Get runs.
type Prompt struct {
	Name, Description string
	Args              []PromptArg
	Get               func(ctx context.Context, args map[string]string) (string, error)
}

// PromptArg is one argument of a prompt.
type PromptArg struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// Options is what ServeWith serves.
type Options struct {
	Tools   []Tool
	Prompts []Prompt
}

type promptInfo struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Arguments   []PromptArg `json:"arguments,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"` // nil marshals as null
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callResult struct {
	Content []content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

type toolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type server struct {
	tools   map[string]Tool
	list    []toolInfo
	prompts map[string]Prompt
	plist   []promptInfo
	calls   sync.WaitGroup
	cancel  context.CancelFunc

	inflight sync.Map // request id (raw JSON) -> context.CancelCauseFunc

	mu   sync.Mutex // guards w and werr
	w    io.Writer
	werr error
}

// Serve answers requests read from r on w until r reaches EOF (nil), ctx is
// canceled (ctx.Err()) or reading or writing fails. Before returning it cancels
// the context of the calls in flight and waits for them.
//
// When ctx is canceled during a blocked Read, the reading goroutine stays behind
// until that Read returns.
func Serve(ctx context.Context, r io.Reader, w io.Writer, tools []Tool) error {
	return ServeWith(ctx, r, w, Options{Tools: tools})
}

// ServeWith is Serve with prompts too: the prompts capability is announced when there are any.
func ServeWith(ctx context.Context, r io.Reader, w io.Writer, o Options) error {
	s := &server{w: w, tools: map[string]Tool{}, list: []toolInfo{}, prompts: map[string]Prompt{}, plist: []promptInfo{}}
	for _, p := range o.Prompts {
		if _, dup := s.prompts[p.Name]; dup || p.Name == "" || p.Get == nil {
			return fmt.Errorf("mcp: bad prompt %q", p.Name)
		}
		s.prompts[p.Name] = p
		s.plist = append(s.plist, promptInfo{p.Name, p.Description, p.Args})
	}
	for _, t := range o.Tools {
		if len(t.Schema) == 0 {
			t.Schema = json.RawMessage(`{"type":"object"}`)
		}
		if _, dup := s.tools[t.Name]; dup || t.Name == "" || t.Call == nil || !isObject(t.Schema) || !json.Valid(t.Schema) {
			return fmt.Errorf("mcp: bad tool %q", t.Name)
		}
		s.tools[t.Name] = t
		s.list = append(s.list, toolInfo{t.Name, t.Description, t.Schema})
	}
	callCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	defer s.calls.Wait()
	defer cancel() // runs before Wait

	type input struct {
		line    []byte
		tooLong bool
		err     error
	}
	in := make(chan input)
	go func() {
		br := bufio.NewReader(r)
		for {
			line, tooLong, err := readLine(br)
			select {
			case in <- input{line, tooLong, err}:
			case <-callCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-callCtx.Done():
		case m := <-in:
			if m.tooLong {
				s.fail(nil, codeParse, "line too long")
			} else if line := bytes.TrimSpace(m.line); len(line) > 0 {
				s.handle(callCtx, line)
			}
			if m.err != nil && !errors.Is(m.err, io.EOF) {
				return fmt.Errorf("mcp: read: %w", m.err)
			}
			if m.err == nil && callCtx.Err() == nil {
				continue
			}
		}
		cancel()
		s.calls.Wait()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.werr != nil {
			return fmt.Errorf("mcp: write: %w", s.werr)
		}
		return ctx.Err()
	}
}

// readLine returns the next line. A line longer than maxLine is consumed and
// reported as tooLong without being kept in memory.
func readLine(br *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		var frag []byte
		frag, err = br.ReadSlice('\n')
		if !tooLong {
			line = append(line, frag...)
			if len(bytes.TrimSuffix(line, []byte("\n"))) > maxLine {
				line, tooLong = nil, true
			}
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, tooLong, err
		}
	}
}

func (s *server) handle(ctx context.Context, line []byte) {
	if !json.Valid(line) {
		s.fail(nil, codeParse, "parse error")
		return
	}
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(line, &req); err != nil || req.JSONRPC != "2.0" {
		s.fail(nil, codeInvalidRequest, "invalid request")
		return
	}
	if req.Method == "" {
		if req.Result == nil && req.Error == nil { // else a response: we send no requests
			s.fail(nil, codeInvalidRequest, "invalid request")
		}
		return
	}
	if req.ID == nil {
		// Notifications are never answered; cancelled is the only one we act on.
		if req.Method == "notifications/cancelled" {
			var p struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			if json.Unmarshal(req.Params, &p) == nil {
				if cancel, ok := s.inflight.LoadAndDelete(string(p.RequestID)); ok {
					cancel.(context.CancelCauseFunc)(errCancelled)
				}
			}
		}
		return
	}
	if c := req.ID[0]; c != '"' && c != '-' && (c < '0' || c > '9') {
		s.fail(nil, codeInvalidRequest, "id must be a string or a number")
		return
	}
	id := req.ID
	badParams := func(msg string) { s.fail(id, codeInvalidParams, msg) }
	if req.Params != nil && !isObject(req.Params) {
		badParams("params must be an object")
		return
	}

	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.ProtocolVersion == "" {
			badParams("protocolVersion is required")
			return
		}
		// Whatever the client asks for, we answer with the version we speak.
		caps := map[string]any{"tools": map[string]any{}}
		if len(s.plist) > 0 {
			caps["prompts"] = map[string]any{}
		}
		s.reply(id, map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    caps,
			"serverInfo":      map[string]any{"name": "cairn", "version": "4"},
		})
	case "ping":
		s.reply(id, struct{}{})
	case "tools/list":
		s.reply(id, map[string]any{"tools": s.list})
	case "prompts/list":
		s.reply(id, map[string]any{"prompts": s.plist})
	case "prompts/get":
		var p struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			badParams("bad prompts/get params: arguments are strings")
			return
		}
		pr, ok := s.prompts[p.Name]
		if !ok {
			badParams(fmt.Sprintf("unknown prompt %q", p.Name))
			return
		}
		if p.Arguments == nil {
			p.Arguments = map[string]string{}
		}
		for _, a := range pr.Args {
			if a.Required && strings.TrimSpace(p.Arguments[a.Name]) == "" {
				badParams(fmt.Sprintf("prompt %q needs argument %q", p.Name, a.Name))
				return
			}
		}
		s.calls.Add(1)
		go func() {
			defer s.calls.Done()
			text, err := pr.Get(ctx, p.Arguments)
			if err != nil {
				s.fail(id, codeInvalidParams, err.Error())
				return
			}
			s.reply(id, map[string]any{"description": pr.Description,
				"messages": []map[string]any{{"role": "user", "content": content{"text", text}}}})
		}()
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			badParams("bad tools/call params")
			return
		}
		t, ok := s.tools[p.Name]
		if !ok {
			badParams(fmt.Sprintf("unknown tool %q", p.Name))
			return
		}
		if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
			p.Arguments = json.RawMessage(`{}`)
		}
		if !isObject(p.Arguments) {
			badParams("arguments must be an object")
			return
		}
		callCtx, cancel := context.WithCancelCause(ctx)
		s.inflight.Store(string(id), cancel)
		s.calls.Add(1)
		go func() {
			defer s.calls.Done()
			defer cancel(nil)
			text, err := t.Call(callCtx, p.Arguments)
			s.inflight.Delete(string(id))
			if context.Cause(callCtx) == errCancelled {
				return
			}
			if err != nil {
				text = err.Error()
			}
			s.reply(id, callResult{[]content{{"text", text}}, err != nil})
		}()
	default:
		s.fail(id, codeMethodNotFound, "method not found")
	}
}

func isObject(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{'
}

func (s *server) reply(id json.RawMessage, result any) {
	s.write(response{JSONRPC: "2.0", ID: id, Result: result})
}

func (s *server) fail(id json.RawMessage, code int, msg string) {
	s.write(response{JSONRPC: "2.0", ID: id, Error: &rpcError{code, msg}})
}

// write sends one message per line. The first failure ends Serve.
func (s *server) write(msg response) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.werr != nil {
		return
	}
	// Encode cannot fail on these types: ids and schemas are validated JSON.
	if err := json.NewEncoder(s.w).Encode(msg); err != nil {
		s.werr = err
		s.cancel()
	}
}
