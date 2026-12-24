package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func echo() Tool {
	return Tool{
		Name:        "echo",
		Description: "echoes",
		Schema:      json.RawMessage("{\n \"type\": \"object\"\n}"),
		Call: func(_ context.Context, args json.RawMessage) (string, error) {
			if string(args) == `{"fail":true}` {
				return "", errors.New("boom")
			}
			return string(args), nil
		},
	}
}

func run(t *testing.T, script string, tools ...Tool) []string {
	t.Helper()
	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader(script), &out, tools); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
}

func TestExchanges(t *testing.T) {
	const initResult = `{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"tools":{}},"protocolVersion":"2025-06-18","serverInfo":{"name":"cairn","version":"4"}}}`
	errLine := func(id, code, msg string) string {
		return `{"jsonrpc":"2.0","id":` + id + `,"error":{"code":` + code + `,"message":"` + msg + `"}}`
	}
	req := func(method, params string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
	}
	cases := []struct{ name, in, want string }{
		{"initialize", req("initialize", `{"protocolVersion":"2025-06-18"}`), initResult},
		{"initialize older client", req("initialize", `{"protocolVersion":"2024-11-05"}`), initResult},
		{"initialize without version", req("initialize", `{}`), errLine("1", "-32602", "protocolVersion is required")},
		{"initialize without params", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, errLine("1", "-32602", "protocolVersion is required")},
		{"initialized notification", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, ""},
		{"unknown notification", `{"jsonrpc":"2.0","method":"notifications/nope"}`, ""},
		{"client response", `{"jsonrpc":"2.0","id":9,"result":{}}`, ""},
		{"blank line", "   ", ""},
		{"ping string id", `{"jsonrpc":"2.0","id":"a","method":"ping"}`, `{"jsonrpc":"2.0","id":"a","result":{}}`},
		{"tools/list", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
			`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"echo","description":"echoes","inputSchema":{"type":"object"}}]}}`},
		{"call", req("tools/call", `{"name":"echo","arguments":{"a":1}}`),
			`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"{\"a\":1}"}]}}`},
		{"call without arguments", req("tools/call", `{"name":"echo"}`),
			`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"{}"}]}}`},
		{"tool error", req("tools/call", `{"name":"echo","arguments":{"fail":true}}`),
			`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"boom"}],"isError":true}}`},
		{"unknown method", req("resources/list", `{}`), errLine("1", "-32601", "method not found")},
		{"parse error", `{"jsonrpc":`, errLine("null", "-32700", "parse error")},
		{"batch", `[]`, errLine("null", "-32600", "invalid request")},
		{"no version", `{"id":1,"method":"ping"}`, errLine("null", "-32600", "invalid request")},
		{"no method", `{"jsonrpc":"2.0","id":1}`, errLine("null", "-32600", "invalid request")},
		{"null id", `{"jsonrpc":"2.0","id":null,"method":"ping"}`, errLine("null", "-32600", "id must be a string or a number")},
		{"array params", req("tools/call", `[1]`), errLine("1", "-32602", "params must be an object")},
		{"name not a string", req("tools/call", `{"name":1}`), errLine("1", "-32602", "bad tools/call params")},
		{"unknown tool", req("tools/call", `{"name":"x"}`), errLine("1", "-32602", `unknown tool \"x\"`)},
		{"arguments not an object", req("tools/call", `{"name":"echo","arguments":"s"}`), errLine("1", "-32602", "arguments must be an object")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := strings.Join(run(t, c.in+"\n", echo()), "\n")
			if got != c.want {
				t.Errorf("in   %s\ngot  %s\nwant %s", c.in, got, c.want)
			}
		})
	}
}

func TestLineCap(t *testing.T) {
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	atCap := ping + strings.Repeat(" ", maxLine-len(ping))
	got := run(t, atCap+"\n"+atCap+" \n"+ping) // last line has no newline
	if len(got) != 3 || !strings.Contains(got[0], `"result"`) ||
		!strings.Contains(got[1], "-32700") || !strings.Contains(got[2], `"result"`) {
		t.Fatalf("got %q", got)
	}
}

func TestBadTools(t *testing.T) {
	call := echo().Call
	for _, tools := range [][]Tool{
		{{Call: call}},
		{{Name: "a"}},
		{{Name: "a", Call: call, Schema: json.RawMessage(`{`)}},
		{echo(), echo()},
	} {
		if Serve(context.Background(), strings.NewReader(""), io.Discard, tools) == nil {
			t.Errorf("accepted %+v", tools)
		}
	}
}

// session runs Serve over pipes and returns a sender, a line receiver and the
// channel carrying Serve's result.
func session(t *testing.T, ctx context.Context, tools ...Tool) (*io.PipeWriter, func() string, <-chan error) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	t.Cleanup(func() { _ = inW.Close(); _ = outR.Close() })
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, inR, outW, tools) }()
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	return inW, func() string {
		select {
		case l := <-lines:
			return l
		case <-time.After(5 * time.Second):
			t.Fatal("no response")
			return ""
		}
	}, done
}

func blocker(started chan<- struct{}) Tool {
	return Tool{Name: "block", Call: func(ctx context.Context, _ json.RawMessage) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}}
}

func send(t *testing.T, w io.Writer, line string) {
	t.Helper()
	if _, err := io.WriteString(w, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

const blockCall = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"block"}}`

func TestBlockingToolAndShutdown(t *testing.T) {
	for _, how := range []string{"eof", "cancel"} {
		t.Run(how, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := make(chan struct{}, 1)
			in, recv, done := session(t, ctx, blocker(started), echo())
			send(t, in, blockCall)
			<-started
			send(t, in, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo"}}`)
			if l := recv(); !strings.Contains(l, `"id":2`) {
				t.Fatalf("got %s", l)
			}
			send(t, in, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
			if l := recv(); !strings.Contains(l, `"id":3`) {
				t.Fatalf("got %s", l)
			}

			var want error
			if how == "eof" {
				_ = in.Close()
			} else {
				want = context.Canceled
				cancel()
			}
			if l := recv(); !strings.Contains(l, `"id":1`) || !strings.Contains(l, `"isError":true`) {
				t.Fatalf("got %s", l)
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatalf("Serve = %v, want %v", err, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Serve did not return")
			}
		})
	}
}

func TestCancelledNotification(t *testing.T) {
	started := make(chan struct{}, 2)
	returned := make(chan error, 2)
	block := blocker(started)
	inner := block.Call
	block.Call = func(ctx context.Context, args json.RawMessage) (string, error) {
		text, err := inner(ctx, args)
		returned <- err
		return text, err
	}
	in, recv, done := session(t, context.Background(), block, echo())
	send(t, in, blockCall)
	<-started
	send(t, in, strings.Replace(blockCall, `"id":1`, `"id":"1"`, 1)) // a different id
	<-started

	// Unknown ids and malformed params are ignored.
	send(t, in, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	send(t, in, `{"jsonrpc":"2.0","method":"notifications/cancelled"}`)
	send(t, in, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1,"reason":"timeout"}}`)
	select {
	case err := <-returned:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("tool got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call not canceled")
	}
	send(t, in, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo"}}`)
	if l := recv(); !strings.Contains(l, `"id":2`) {
		t.Fatalf("got %s", l)
	}
	select {
	case err := <-returned:
		t.Fatalf("other call canceled too: %v", err)
	default:
	}

	// Shutdown still answers the call that was not canceled, and only that one.
	_ = in.Close()
	if l := recv(); !strings.Contains(l, `"id":"1"`) {
		t.Fatalf("got %s", l)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestIOErrors(t *testing.T) {
	inR, inW := io.Pipe() // stays open: the write failure alone must end Serve
	defer func() { _ = inW.Close() }()
	go func() { _, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n") }()
	if err := Serve(context.Background(), inR, failWriter{}, nil); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("write: %v", err)
	}
	if err := Serve(context.Background(), failReader{}, io.Discard, nil); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("read: %v", err)
	}
}

func TestPrompts(t *testing.T) {
	p := Prompt{Name: "greet", Description: "says hi", Args: []PromptArg{{Name: "who", Description: "name", Required: true}, {Name: "how"}},
		Get: func(_ context.Context, a map[string]string) (string, error) {
			if a["who"] == "bad" {
				return "", errors.New("who: bad")
			}
			return "hi " + a["who"] + a["how"], nil
		}}
	req := func(method, params string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
	}
	cases := []struct{ name, in, want string }{
		{"initialize announces prompts", req("initialize", `{"protocolVersion":"2025-06-18"}`),
			`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"prompts":{},"tools":{}},"protocolVersion":"2025-06-18","serverInfo":{"name":"cairn","version":"4"}}}`},
		{"list", req("prompts/list", `{}`),
			`{"jsonrpc":"2.0","id":1,"result":{"prompts":[{"name":"greet","description":"says hi","arguments":[{"name":"who","description":"name","required":true},{"name":"how"}]}]}}`},
		{"get", req("prompts/get", `{"name":"greet","arguments":{"who":"ann","how":"!"}}`),
			`{"jsonrpc":"2.0","id":1,"result":{"description":"says hi","messages":[{"content":{"type":"text","text":"hi ann!"},"role":"user"}]}}`},
		{"missing required", req("prompts/get", `{"name":"greet"}`),
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"prompt \"greet\" needs argument \"who\""}}`},
		{"unknown prompt", req("prompts/get", `{"name":"x"}`),
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"unknown prompt \"x\""}}`},
		{"non-string argument", req("prompts/get", `{"name":"greet","arguments":{"who":1}}`),
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"bad prompts/get params: arguments are strings"}}`},
		{"get error", req("prompts/get", `{"name":"greet","arguments":{"who":"bad"}}`),
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"who: bad"}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := ServeWith(context.Background(), strings.NewReader(c.in+"\n"), &out, Options{Tools: []Tool{echo()}, Prompts: []Prompt{p}}); err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(out.String()); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
	if err := ServeWith(context.Background(), strings.NewReader(""), io.Discard, Options{Prompts: []Prompt{p, p}}); err == nil {
		t.Error("duplicate prompt accepted")
	}
}
