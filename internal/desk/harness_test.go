package desk

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/handoff"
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

func TestStartWork(t *testing.T) {
	h := hubtest.New(t)
	alice, bob := h.Join("alice", "backend"), h.Join("bob", "frontend")
	ts := newServerWith(t, Options{State: alice.State})
	ts.fake("claude")
	p := ts.addProject()
	v := sendHandoff(t, bob, "alice")
	path := "/api/projects/" + p.ID + "/work"
	body := map[string]string{"tool": "claude", "handoff": v.ID}
	if code, b := ts.call("POST", path, body); code != 409 || !strings.Contains(string(b), "completed") {
		t.Fatalf("open handoff: %d %s", code, b)
	}
	ctx := context.Background()
	if _, err := alice.Person.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 1, Text: "behind a flag"}); err != nil {
		t.Fatal(err)
	}
	if _, err := bob.Person.Post(ctx, v.ID, handoff.Message{Op: "accept", Rev: 1}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		path string
		body map[string]string
		want int
	}{
		"bad id":       {path, map[string]string{"tool": "claude", "handoff": "1; rm"}, 400},
		"unknown id":   {path, map[string]string{"tool": "claude", "handoff": "999"}, 404},
		"bad tool":     {path, map[string]string{"tool": "agy", "handoff": v.ID}, 400},
		"unknown proj": {"/api/projects/nope/work", body, 404},
	} {
		if code, b := ts.call("POST", c.path, c.body); code != c.want {
			t.Errorf("%s: %d %s, want %d", name, code, b, c.want)
		}
	}
	var out struct {
		sessionInfo
		Task *Task `json:"task"`
	}
	ts.must(201, "POST", path, body, &out)
	title := "#" + v.ID + " Totals in the cart"
	if out.Task == nil || out.Task.Title != title {
		t.Fatalf("task = %+v", out.Task)
	}
	if !strings.Contains(out.Draft, "Implement hub handoff #"+v.ID) || !strings.Contains(out.Draft, "- behind a flag") || !strings.Contains(out.Draft, "Acceptance criteria") {
		t.Fatalf("draft = %q", out.Draft)
	}
	ss, _ := ts.sess.get(out.Key)
	if es, _, _ := ss.since(0); len(es) != 0 {
		t.Errorf("sent before the person did: %+v", es)
	}
	// Again: a new conversation, the same task.
	ts.must(201, "POST", path, body, &out)
	if tasks, err := ts.board.Tasks(p.ID); err != nil || len(tasks) != 1 || tasks[0].Title != title {
		t.Fatalf("board = %+v %v", tasks, err)
	}
	// The sender cannot start work on it.
	bs := newServerWith(t, Options{State: bob.State})
	bp := bs.addProject()
	if code, b := bs.call("POST", "/api/projects/"+bp.ID+"/work", body); code != 409 || !strings.Contains(string(b), "not you") {
		t.Errorf("sender: %d %s", code, b)
	}
}
