package desk

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConversationList(t *testing.T) {
	ts := newServer(t)
	ts.fake("claude")
	home := t.TempDir()
	ts.hist.home = home
	p := ts.addProject()
	acct := filepath.Join(home, ".claude")
	dir := filepath.Join(acct, "projects", claudeDirName(p.Path))
	usage := func(id string, tokens int) map[string]any {
		return map[string]any{"type": "assistant", "sessionId": id, "uuid": "u-" + id, "timestamp": "2026-12-01T09:01:00.000Z",
			"message": map[string]any{"id": "m-" + id, "role": "assistant", "model": "claude-opus-5-6",
				"content": []any{map[string]any{"type": "text", "text": "ok"}}, "usage": map[string]any{"input_tokens": tokens}}}
	}
	ai := func(id, title string) map[string]any {
		return map[string]any{"type": "ai-title", "aiTitle": title, "sessionId": id}
	}
	add := func(id string, ago time.Duration, lines ...any) {
		t.Helper()
		f := filepath.Join(dir, id+".jsonl")
		writeLines(t, f, append([]any{claudeLine(id, p.Path, "prompt of "+id)}, lines...)...)
		at := time.Now().Add(-ago)
		if err := os.Chtimes(f, at, at); err != nil {
			t.Fatal(err)
		}
	}
	add("plain", 4*time.Hour)
	add("titled", 3*time.Hour, ai("titled", "Old name"), usage("titled", 850_000), ai("titled", "Name from AI"))
	add("term", 2*time.Hour, usage("term", 990_000))
	add("dead", time.Hour)
	for name, x := range map[string]map[string]any{
		"1.json":   {"pid": os.Getpid(), "sessionId": "term", "kind": "interactive", "status": "busy"},
		"2.json":   {"pid": 1 << 30, "sessionId": "dead", "kind": "interactive", "status": "busy"},
		"bad.json": {"pid": "x"},
	} {
		writeLines(t, filepath.Join(acct, "sessions", name), x)
	}
	list := func() map[string]convRow {
		t.Helper()
		var out struct{ Conversations []convRow }
		ts.must(200, "GET", "/api/projects/"+p.ID+"/sessions", nil, &out)
		m := map[string]convRow{}
		for i, r := range out.Conversations {
			if i > 0 && r.At.After(out.Conversations[i-1].At) {
				t.Errorf("not newest first: %+v", out.Conversations)
			}
			m[r.ID] = r
		}
		if len(m) != len(out.Conversations) {
			t.Errorf("listed twice: %+v", out.Conversations)
		}
		return m
	}
	pct := func(r convRow) string {
		if r.Ctx == nil {
			return "-"
		}
		return fmt.Sprint(*r.Ctx)
	}
	m := list()
	for id, want := range map[string]string{
		"plain":  "prompt of plain|||-",
		"titled": "Name from AI|||85",
		"term":   "prompt of term|terminal|working|99",
		"dead":   "prompt of dead|||-",
	} {
		r := m[id]
		if got := r.Title + "|" + r.Where + "|" + r.State + "|" + pct(r); got != want {
			t.Errorf("%s = %s, want %s", id, got, want)
		}
	}
	if len(m) != 4 {
		t.Errorf("list = %+v", m)
	}
	var past pastPageJSON
	ts.must(200, "GET", "/api/projects/"+p.ID+"/history?tool=claude&id=term", nil, &past)
	if past.Where != "terminal" || past.Fresh {
		t.Errorf("past = %q fresh %v", past.Where, past.Fresh)
	}

	// Resumed here: one row, with the desk's own state; not started twice.
	start := map[string]string{"tool": "claude", "resume": "titled"}
	var si sessionInfo
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", start, &si)
	if r := list()["titled"]; r.Key != si.Key || r.Where != "desk" || r.State != "idle" || r.Title != "Name from AI" {
		t.Errorf("running here = %+v", r)
	}
	ts.must(409, "POST", "/api/projects/"+p.ID+"/sessions", start, nil)
	ev := ts.stream(si.Key)
	ts.must(204, "POST", "/api/sessions/"+si.Key+"/send", map[string]string{"prompt": "approve-me"}, nil)
	until(t, ev, "approval")
	if r := list()["titled"]; r.State != "waiting" {
		t.Errorf("waiting = %+v", r)
	}
	ts.must(204, "POST", "/api/sessions/"+si.Key+"/stop", nil, nil)
	if r := list()["titled"]; r.Key != "" || r.Where != "" {
		t.Errorf("stopped = %+v", r)
	}
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", start, nil)
}
