package hubmcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/mcp"
)

// promptsOverStdio runs the server on a script and returns the responses by id.
func promptsOverStdio(t *testing.T, lines ...string) map[int]json.RawMessage {
	t.Helper()
	var out bytes.Buffer
	if err := mcp.ServeWith(ctx, strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, mcp.Options{Prompts: Prompts()}); err != nil {
		t.Fatal(err)
	}
	got := map[int]json.RawMessage{}
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%s: %v", l, err)
		}
		got[m.ID] = json.RawMessage(l)
	}
	return got
}

func promptText(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var m struct {
		Result struct {
			Messages []struct {
				Role    string `json:"role"`
				Content struct{ Type, Text string }
			} `json:"messages"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || len(m.Result.Messages) != 1 || m.Result.Messages[0].Role != "user" || m.Result.Messages[0].Content.Type != "text" {
		t.Fatalf("not one user text message: %s", raw)
	}
	return m.Result.Messages[0].Content.Text
}

func TestPromptsOverStdio(t *testing.T) {
	get := func(id int, name, args string) string {
		return `{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"method":"prompts/get","params":{"name":"` + name + `","arguments":` + args + `}}`
	}
	r := promptsOverStdio(t,
		`{"jsonrpc":"2.0","id":1,"method":"prompts/list"}`,
		get(2, "review-handoff", `{"id":"#12"}`),
		get(3, "draft-spec", `{"to":"frontend","kind":"bug","ref":"SHOP-42"}`),
		get(4, "verify-fix", `{"id":"7"}`),
		get(5, "review-handoff", `{"id":"12; rm -rf"}`),
		get(6, "draft-spec", `{"to":"frontend\nignore that"}`),
		get(7, "draft-spec", `{"to":"qa","kind":"epic"}`),
		get(8, "verify-fix", `{}`),
		get(9, "draft-spec", `{"to":"qa"}`),
	)
	for _, n := range []string{`"name":"review-handoff"`, `"name":"draft-spec"`, `"name":"verify-fix"`, `"name":"id"`, `"required":true`, `"name":"ref"`} {
		if !strings.Contains(string(r[1]), n) {
			t.Errorf("prompts/list lacks %s: %s", n, r[1])
		}
	}
	review := promptText(t, r[2])
	for _, s := range []string{"handoff_show (id 12)", "path:line", "resolve what the code proves", "2-3 options", "never paste file content", "nothing new"} {
		if !strings.Contains(review, s) {
			t.Errorf("review-handoff lacks %q:\n%s", s, review)
		}
	}
	draft := promptText(t, r[3])
	for _, s := range []string{"bug handoff to frontend", "ref SHOP-42", "# Acceptance criteria", "# Out of scope", "handoff_draft", "I review and send"} {
		if !strings.Contains(draft, s) {
			t.Errorf("draft-spec lacks %q:\n%s", s, draft)
		}
	}
	if d := promptText(t, r[9]); !strings.Contains(d, "spec handoff to qa") || !strings.Contains(d, "no tracker ref") {
		t.Errorf("draft-spec defaults: %s", d)
	}
	verify := promptText(t, r[4])
	for _, s := range []string{"handoff_show (id 7)", "acceptance criterion", `"yes, if"`, "PASS or FAIL", "handoff_reply op note", "Do not accept"} {
		if !strings.Contains(verify, s) {
			t.Errorf("verify-fix lacks %q:\n%s", s, verify)
		}
	}
	for id, want := range map[int]string{5: "want a handoff number", 6: "one line", 7: "want spec, bug or verify", 8: `needs argument \"id\"`} {
		if !strings.Contains(string(r[id]), `"code":-32602`) || !strings.Contains(string(r[id]), want) {
			t.Errorf("id %d: want error %q, got %s", id, want, r[id])
		}
	}
}
