package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/view"
)

// TestUIChanges: GET /ui/changes?project=<id> is the Source's changes as
// JSON (empty lists, never null); a bad id is 400, an error 404.
func TestUIChanges(t *testing.T) {
	f := dataFake()
	f.ChangesOf = map[string]view.ChangesJSON{"api": {Project: "api", Trees: []view.ChangedTree{{Dir: "/src/api", Branch: "main",
		Files: []view.ChangedFile{{Path: "a.go", Status: "M", Add: 1, Del: 1, Diff: "@@ -1 +1 @@\n-a\n+[redacted]\n"}}}}}}
	l := start(t, Options{}, f)
	resp, body := l.get(t, "/ui/changes?project=api")
	var c view.ChangesJSON
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &c) != nil || len(c.Trees) != 1 || c.Trees[0].Files[0].Path != "a.go" {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, `"binary": false`) || !strings.Contains(body, `"cut": false`) {
		t.Errorf("snake_case fields: %s", body)
	}
	if resp, body := l.get(t, "/ui/changes?project=web"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"trees": []`) {
		t.Errorf("no trees: %d %s", resp.StatusCode, body)
	}
	for _, q := range []string{"", "project=../x", "project=-x", "project=A%20B"} {
		if resp, body := l.get(t, "/ui/changes?"+q); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, `"fix"`) {
			t.Errorf("%q: %d %s", q, resp.StatusCode, body)
		}
	}
	f.ChangesOf["web"] = view.ChangesJSON{Project: "web", Trees: []view.ChangedTree{{Dir: "/src/web", Error: "git status: git timed out"}}}
	if resp, body := l.get(t, "/ui/changes?project=web"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"error": "git status: git timed out"`) || !strings.Contains(body, `"files": []`) {
		t.Errorf("tree error: %d %s", resp.StatusCode, body)
	}
	f.ChangesErr = errors.New("no project zz")
	if resp, _ := l.get(t, "/ui/changes?project=zz"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("error: %d", resp.StatusCode)
	}
}

// TestChangesScreenWired: the changes screen is in screens.js and routes
// by nav.js's changesRoute; the phone bar has Changes; the chat reads a
// ?quote= once; the diff is text, never markup.
func TestChangesScreenWired(t *testing.T) {
	if !strings.Contains(string(mustStatic("js/screens.js")), "export { default as changes } from './changes.js';") {
		t.Error("screens.js does not export changes")
	}
	src := string(mustStatic("js/changes.js"))
	if !strings.Contains(src, "  route: changesRoute,") || !strings.Contains(src, "/ui/changes?project=") {
		t.Error("changes.js: no changesRoute or no /ui/changes")
	}
	if len(src) > 8<<10 {
		t.Errorf("changes.js is %d bytes (8 KiB at most)", len(src))
	}
	if !strings.Contains(string(mustStatic("js/home.js")), "'Changes'") {
		t.Error("the phone bar has no Changes")
	}
	if !strings.Contains(src, "if (t.error) out.push(") {
		t.Error("changes.js does not show a tree's error")
	}
	if !strings.Contains(string(mustStatic("js/chat.js")), "qs.get('quote')") {
		t.Error("chat.js reads no ?quote=")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	js := filepath.Join(t.TempDir(), "nav.mjs")
	if err := os.WriteFile(js, mustStatic("js/nav.js"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, filepath.Join("testdata", "changes_route.mjs"), js)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("changesRoute: %v\n%s", err, out)
	}
}
