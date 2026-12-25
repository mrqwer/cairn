package desk

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeLines(t *testing.T, path string, lines ...any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var b []byte
	for _, l := range lines {
		j, _ := json.Marshal(l)
		b = append(append(b, j...), '\n')
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func claudeLine(id, cwd, text string) map[string]any {
	return map[string]any{"type": "user", "sessionId": id, "cwd": cwd, "timestamp": "2026-12-01T09:00:00.000Z",
		"message": map[string]any{"role": "user", "content": text}}
}

func codexLines(id, cwd, text string) []any {
	return []any{
		map[string]any{"timestamp": "2026-12-01T09:00:00.000Z", "type": "session_meta", "payload": map[string]any{"id": id, "cwd": cwd, "timestamp": "2026-12-01T09:00:00.000Z"}},
		map[string]any{"timestamp": "2026-12-01T09:00:01.000Z", "type": "response_item", "payload": map[string]any{"type": "message", "role": "user",
			"content": []any{map[string]any{"type": "input_text", "text": text}}}},
	}
}

func TestHistoryFromToolTranscripts(t *testing.T) {
	ts := newServer(t)
	home := t.TempDir()
	ts.hist.home = home
	p := ts.addProject()
	other := t.TempDir()

	cdir := filepath.Join(home, ".claude", "projects", claudeDirName(p.Path))
	writeLines(t, filepath.Join(cdir, "c-1.jsonl"), claudeLine("c-1", p.Path, "fix the orders 500"))
	writeLines(t, filepath.Join(cdir, "c-2.jsonl"), claudeLine("c-2", other, "other folder, same dir name"))
	writeLines(t, filepath.Join(home, ".claude", "projects", claudeDirName(other), "c-3.jsonl"), claudeLine("c-3", other, "elsewhere"))
	xdir := filepath.Join(home, ".codex", "sessions", "2026", "12", "01")
	writeLines(t, filepath.Join(xdir, "rollout-2026-12-01T09-00-00-x-1.jsonl"), codexLines("x-1", p.Path, "token=supersecretvalue123 add pagination")...)
	writeLines(t, filepath.Join(xdir, "rollout-2026-12-01T09-00-00-x-2.jsonl"), codexLines("x-2", other, "elsewhere")...)
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(cdir, "c-1.jsonl"), old, old)

	var ss struct {
		Recent  []Recent
		History []Recent
	}
	ts.must(200, "GET", "/api/projects/"+p.ID+"/sessions", nil, &ss)
	if len(ss.History) != 2 || ss.History[0].ID != "x-1" || ss.History[0].Tool != "codex" ||
		ss.History[1].ID != "c-1" || ss.History[1].Tool != "claude" || ss.History[1].Title != "fix the orders 500" {
		t.Fatalf("history = %+v", ss.History)
	}
	if got := ss.History[0].Title; got == "" || strings.Contains(got, "supersecretvalue123") {
		t.Errorf("codex title not redacted: %q", got)
	}

	// A conversation already in recent is not listed twice.
	if err := ts.store.remember(p.ID, Recent{ID: "c-1", Tool: "claude", Title: "mine"}); err != nil {
		t.Fatal(err)
	}
	ts.must(200, "GET", "/api/projects/"+p.ID+"/sessions", nil, &ss)
	if len(ss.History) != 1 || ss.History[0].ID != "x-1" || len(ss.Recent) != 1 {
		t.Errorf("after remember: %+v / %+v", ss.Recent, ss.History)
	}
}

func TestHistoryAcrossAccounts(t *testing.T) {
	ts := newServer(t)
	ts.hist.home = t.TempDir()
	p := ts.addProject()
	work := filepath.Join(t.TempDir(), "[work] claude") // glob characters are literal
	cx := filepath.Join(t.TempDir(), "codex-2")
	writeLines(t, filepath.Join(ts.hist.home, ".claude", "projects", claudeDirName(p.Path), "c-1.jsonl"), claudeLine("c-1", p.Path, "main"))
	writeLines(t, filepath.Join(work, "projects", claudeDirName(p.Path), "c-1.jsonl"), claudeLine("c-1", p.Path, "shared"))
	writeLines(t, filepath.Join(work, "projects", claudeDirName(p.Path), "c-2.jsonl"), claudeLine("c-2", p.Path, "work"))
	writeLines(t, filepath.Join(cx, "sessions", "2026", "12", "01", "rollout-2026-12-01T09-00-00-x-1.jsonl"), codexLines("x-1", p.Path, "codex")...)
	ts.must(201, "POST", "/api/accounts", map[string]string{"tool": "claude", "dir": work, "name": "work"}, nil)
	ts.must(201, "POST", "/api/accounts", map[string]string{"tool": "codex", "dir": cx}, nil)

	var ss struct{ History []Recent }
	ts.must(200, "GET", "/api/projects/"+p.ID+"/sessions", nil, &ss)
	got := map[string]string{}
	for _, r := range ss.History {
		got[r.ID] = r.Account
	}
	if len(ss.History) != 3 || got["c-2"] != work || got["x-1"] != cx || got["c-1"] == "" {
		t.Fatalf("history = %+v", ss.History)
	}
	for _, c := range []struct{ tool, id, want string }{
		{"claude", "c-2", work}, {"codex", "x-1", cx},
		{"claude", "c-1", filepath.Join(ts.hist.home, ".claude")},
		{"claude", "unknown", filepath.Join(ts.hist.home, ".claude")},
		{"claude", "../c-2", filepath.Join(ts.hist.home, ".claude")},
		{"codex", "*", filepath.Join(ts.hist.home, ".codex")},
	} {
		if dir, err := ts.resolveAccount(c.tool, "", c.id, p.Path); err != nil || dir != c.want {
			t.Errorf("resume %s %s: %q %v, want %q", c.tool, c.id, dir, err, c.want)
		}
	}
}

func TestClaudeDirName(t *testing.T) {
	for in, want := range map[string]string{
		"/home/u/my.app": "-home-u-my-app",
		`C:\code\app`:    "C--code-app",
	} {
		if got := claudeDirName(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}
