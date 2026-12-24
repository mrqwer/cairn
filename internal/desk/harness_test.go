package desk

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/hub/hubtest"
)

func TestMCPPromptsWhenJoined(t *testing.T) {
	h := hubtest.New(t)
	alice := h.Join("alice", "backend")
	script := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","id":2,"method":"prompts/list"}
`
	run := func(state string) string {
		var out bytes.Buffer
		if err := RunMCP(context.Background(), strings.NewReader(script), &out, nil, func(string) string { return "" }, state, false); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	got := run(alice.State)
	for _, n := range []string{`"prompts":{}`, `"name":"review-handoff"`, `"name":"draft-spec"`, `"name":"verify-fix"`} {
		if !strings.Contains(got, n) {
			t.Errorf("joined: lacks %s: %s", n, got)
		}
	}
	if got := run(t.TempDir()); strings.Contains(got, `"prompts":{}`) || strings.Contains(got, "review-handoff") {
		t.Errorf("not joined serves prompts: %s", got)
	}
}
