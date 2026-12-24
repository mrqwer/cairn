package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/mcp"
)

// approveSchema is what claude passes to a --permission-prompt-tool.
const approveSchema = `{"type":"object","properties":{"tool_name":{"type":"string"},"input":{"type":"object"},"tool_use_id":{"type":"string"}},"required":["tool_name"]}`

// RunMCP is `cairn-desk mcp`: a stdio MCP server whose `approve` tool asks
// the running desk (address, secret and session from env, written by the
// desk into this session's MCP config) and blocks until the person answers.
func RunMCP(ctx context.Context, in io.Reader, out io.Writer, getenv func(string) string) error {
	c := approveClient{url: getenv(envURL), secret: getenv(envSecret), session: getenv(envSession), http: http.DefaultClient}
	return mcp.Serve(ctx, in, out, []mcp.Tool{{
		Name:        "approve",
		Description: "Asks the person in cairn-desk whether a tool call may run.",
		Schema:      json.RawMessage(approveSchema),
		Call:        c.call,
	}})
}

type approveClient struct {
	url, secret, session string
	http                 *http.Client
}

// call always answers with exactly one permission result: allow with the
// unchanged input, or deny with why. Any failure denies.
func (c approveClient) call(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Tool  string          `json:"tool_name"`
		Input json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(args, &a); err != nil || a.Tool == "" {
		return deny("cairn-desk: approve needs tool_name"), nil
	}
	if len(a.Input) == 0 || string(a.Input) == "null" {
		a.Input = json.RawMessage("{}")
	}
	if c.url == "" || c.secret == "" || c.session == "" {
		return deny("cairn-desk: not started by cairn-desk, nobody to ask"), nil
	}
	if !strings.HasPrefix(c.url, "http://127.0.0.1:") {
		return deny("cairn-desk: approve channel must be loopback"), nil
	}
	body, _ := json.Marshal(map[string]any{"session": c.session, "tool_name": a.Tool, "input": a.Input})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/internal/approve", bytes.NewReader(body))
	if err != nil {
		return deny("cairn-desk: " + err.Error()), nil
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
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
	b, _ := json.Marshal(map[string]any{"behavior": "allow", "updatedInput": a.Input})
	return string(b), nil
}

func deny(msg string) string {
	b, _ := json.Marshal(map[string]string{"behavior": "deny", "message": msg})
	return string(b)
}
