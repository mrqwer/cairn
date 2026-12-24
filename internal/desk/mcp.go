package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/hub/hubmcp"
	"github.com/mrqwer/cairn/v4/internal/mcp"
)

// approveSchema is what claude passes to a --permission-prompt-tool.
const approveSchema = `{"type":"object","properties":{"tool_name":{"type":"string"},"input":{"type":"object"},"tool_use_id":{"type":"string"}},"required":["tool_name"]}`

// RunMCP is `cairn-desk mcp`: a stdio MCP server. With approve, its
// `approve` tool asks the running desk (address, secret and session from
// env, written by the desk into this session's MCP config) and blocks
// until the person answers. When the desk with state dir state has joined
// a hub, it also serves the handoff tools (handoff_draft, handoff_inbox,
// handoff_show, handoff_reply) with the member's agent token, and the hub
// prompts (review-handoff, draft-spec, verify-fix).
func RunMCP(ctx context.Context, in io.Reader, out, logw io.Writer, getenv func(string) string, state string, approve bool) error {
	var prompts []mcp.Prompt
	if state != "" {
		if _, err := hubcli.LoadToken(state); err == nil {
			prompts = hubmcp.Prompts()
		}
	}
	return mcp.ServeWith(ctx, in, out, mcp.Options{Tools: mcpTools(getenv, logw, state, approve), Prompts: prompts})
}

func mcpTools(getenv func(string) string, logw io.Writer, state string, approve bool) []mcp.Tool {
	var ts []mcp.Tool
	if approve {
		c := approveClient{url: getenv(envURL), secret: getenv(envSecret), session: getenv(envSession), http: http.DefaultClient, log: logw}
		ts = append(ts, mcp.Tool{
			Name:        "approve",
			Description: "Asks the person in cairn-desk whether a tool call may run.",
			Schema:      json.RawMessage(approveSchema),
			Call:        c.call,
		})
	}
	if state != "" {
		if _, err := hubcli.LoadToken(state); err == nil {
			ts = append(ts, hubmcp.Tools(HubEnv(state))...)
		}
	}
	return ts
}

type approveClient struct {
	url, secret, session string
	http                 *http.Client
	log                  io.Writer // stderr (claude keeps an MCP server's stderr in its log)
}

func (c approveClient) logf(f string, a ...any) {
	if c.log != nil {
		_, _ = fmt.Fprintf(c.log, f+"\n", a...)
	}
}

// call always answers with exactly one permission result: allow with the
// unchanged input, or deny with why. Any failure denies.
func (c approveClient) call(ctx context.Context, args json.RawMessage) (string, error) {
	// The documented contract (code.claude.com docs, errors page "Permission
	// prompt tool returned an invalid result") fixes the result, not the
	// arguments; claude sends {tool_name, input, tool_use_id?}. Extra
	// fields are ignored; without tool_name or an input object we deny.
	var a struct {
		Tool  string          `json:"tool_name"`
		Input json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(args, &a); err != nil || a.Tool == "" || !isObject(a.Input) {
		c.logf("cairn-desk mcp: approve called without tool_name or input object: %.300s", args)
		return deny("cairn-desk: approve needs tool_name and an input object"), nil
	}
	if c.url == "" || c.secret == "" || c.session == "" {
		c.logf("cairn-desk mcp: no %s/%s/%s in env; denying", envURL, envSecret, envSession)
		return deny("cairn-desk: not started by cairn-desk, nobody to ask"), nil
	}
	if !strings.HasPrefix(c.url, "http://127.0.0.1:") {
		return deny("cairn-desk: approve channel must be loopback"), nil
	}
	body, _ := json.Marshal(map[string]any{"session": c.session, "tool_name": a.Tool, "input": a.Input})
	// A person away from the desk, or a hung desk, must not hold the
	// agent forever: past approveTimeout the call is denied.
	ctx, cancel := context.WithTimeout(ctx, approveTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/internal/approve", bytes.NewReader(body))
	if err != nil {
		return deny("cairn-desk: " + err.Error()), nil
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return deny(fmt.Sprintf("cairn-desk: nobody answered within %v; denied", approveTimeout)), nil
	}
	if err != nil {
		return deny("cairn-desk is not reachable: " + err.Error()), nil
	}
	defer func() { _ = resp.Body.Close() }()
	var r struct {
		Allow   bool   `json:"allow"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil || resp.StatusCode != http.StatusOK {
		return deny(fmt.Sprintf("cairn-desk: approve failed (%s) %s", resp.Status, r.Error)), nil
	}
	if !r.Allow {
		if r.Message == "" {
			r.Message = "denied"
		}
		return deny(r.Message), nil
	}
	// Echo the input so older claude versions (which needed updatedInput)
	// keep it; a large input is left out (docs: copying ~40 KB inputs back
	// breaks the result), plain allow then keeps it on current versions.
	if len(a.Input) > maxEcho {
		return `{"behavior":"allow"}`, nil
	}
	b, _ := json.Marshal(map[string]any{"behavior": "allow", "updatedInput": a.Input})
	return string(b), nil
}

const maxEcho = 32 << 10

// approveTimeout bounds one approval round trip (the person's answer
// included). A var for tests.
var approveTimeout = 10 * time.Minute

func isObject(b json.RawMessage) bool {
	var m map[string]json.RawMessage
	return json.Unmarshal(b, &m) == nil && m != nil
}

func deny(msg string) string {
	b, _ := json.Marshal(map[string]string{"behavior": "deny", "message": msg})
	return string(b)
}
