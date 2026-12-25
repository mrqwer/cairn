package desk

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPastConversation(t *testing.T) {
	ts := newServer(t)
	ts.fake("claude")
	home := t.TempDir()
	ts.hist.home = home
	p := ts.addProject()
	file := filepath.Join(home, ".claude", "projects", claudeDirName(p.Path), "c-1.jsonl")
	var lines []any
	for i := range pastPage + 10 {
		lines = append(lines, claudeLine("c-1", p.Path, fmt.Sprintf("message %d token=supersecretvalue123", i)))
	}
	writeLines(t, file, lines...)
	writeLines(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "01", "rollout-2026-12-01T09-00-00-x-1.jsonl"),
		codexLines("x-1", p.Path, "codex question")...)

	base := "/api/projects/" + p.ID + "/history?"
	get := func(tool, id string, before int64) (out pastPageJSON) {
		t.Helper()
		ts.must(200, "GET", base+url.Values{"tool": {tool}, "id": {id}, "before": {fmt.Sprint(before)}}.Encode(), nil, &out)
		return out
	}
	last := get("claude", "c-1", 0)
	if !last.Found || len(last.Msgs) != pastPage || last.Prev == 0 || last.Running != "" || !strings.HasPrefix(last.Title, "message 0") ||
		!strings.HasPrefix(last.Msgs[pastPage-1].Text, fmt.Sprintf("message %d ", pastPage+9)) {
		t.Fatalf("last page: %d msgs, prev %d, title %q", len(last.Msgs), last.Prev, last.Title)
	}
	if strings.Contains(fmt.Sprint(last), "supersecretvalue123") {
		t.Error("history is not redacted")
	}
	if first := get("claude", "c-1", last.Prev); len(first.Msgs) != 10 || first.Prev != 0 || !strings.HasPrefix(first.Msgs[0].Text, "message 0 ") {
		t.Errorf("first page = %+v", first)
	}
	if x := get("codex", "x-1", 0); len(x.Msgs) != 1 || x.Msgs[0].Text != "codex question" || x.Account != filepath.Join(home, ".codex") {
		t.Errorf("codex = %+v", x)
	}
	for _, id := range []string{"nope", "../c-1", "*"} {
		if x := get("claude", id, 0); x.Found || len(x.Msgs) != 0 {
			t.Errorf("%q = %+v", id, x)
		}
	}
	for _, q := range []string{"tool=agy&id=c-1", "tool=claude", "tool=claude&id=c-1&before=-1", "tool=claude&id=c-1&before=x"} {
		if code, b := ts.call("GET", base+q, nil); code != 400 {
			t.Errorf("%s: %d %s", q, code, b)
		}
	}
	if n := len(ts.sess.list(p.ID)); n != 0 {
		t.Fatalf("looking started %d conversations", n)
	}

	// Resumed: the session keeps the title and shows only what was there before it.
	var si sessionInfo
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude", "resume": "c-1"}, &si)
	if !si.Past || !strings.HasPrefix(si.Title, "message 0") {
		t.Errorf("resumed = %+v", si)
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"user","sessionId":"c-1","message":{"role":"user","content":"later"}}` + "\n")
	if cerr := f.Close(); err != nil || cerr != nil {
		t.Fatal(err, cerr)
	}
	var past pastPageJSON
	ts.must(200, "GET", "/api/sessions/"+si.Key+"/history", nil, &past)
	if len(past.Msgs) != pastPage || past.Msgs[pastPage-1].Text != last.Msgs[pastPage-1].Text || past.Prev != last.Prev {
		t.Errorf("session history: %d msgs, prev %d", len(past.Msgs), past.Prev)
	}
	if x := get("claude", "c-1", 0); x.Running != si.Key || x.Msgs[len(x.Msgs)-1].Text != "later" {
		t.Errorf("running = %q", x.Running)
	}
	si, past = sessionInfo{}, pastPageJSON{}
	ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}, &si)
	ts.must(200, "GET", "/api/sessions/"+si.Key+"/history", nil, &past)
	if si.Past || past.Found || len(past.Msgs) != 0 {
		t.Errorf("new conversation has a past: %+v", past)
	}
}
