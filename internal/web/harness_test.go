package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/view"
)

// TestAppHarness: GET /ui/harness runs the real read-only commands in the
// child's temp home, and harness.install previews the diff (--plan, no
// write), then writes the marked entries of the home's settings.json with
// the web as the history origin. Nothing outside the temp home is used.
func TestAppHarness(t *testing.T) {
	f := newChildCLI(t, "cli", nil)
	home := f.dir
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	const mine = "{\n  \"model\": \"opus\"\n}\n"
	for p, s := range map[string]string{settings: mine, filepath.Join(home, ".claude", "CLAUDE.md"): "be terse\x1b[31m\n"} {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l := startActions(t, Options{}, dataFake(), f)
	resp, body := l.get(t, "/ui/harness")
	var doc uiHarness
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &doc) != nil || len(doc.Errors) > 0 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if len(doc.Inventory.Columns) != 1 || doc.Inventory.Columns[0].Key != "claude" || len(doc.Hooks) != 1 || doc.Hooks[0].State != "not installed" ||
		len(doc.Commands) != 2 || doc.Commands[0] != "cairn config ls --json" {
		t.Fatalf("doc %+v", doc)
	}
	if resp, _ := l.get(t, "/ui/harness?project=-x"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad project: %d", resp.StatusCode)
	}

	pv := appPreview(t, l, view.ActionHooksInstall, "tool=claude")
	if pv.Command != "cairn agent hooks install --tool claude --yes" || !strings.Contains(pv.Preview, `system event --from-hook --tool claude`) || !pv.Destroys {
		t.Fatalf("preview %+v", pv)
	}
	if b, _ := os.ReadFile(settings); string(b) != mine {
		t.Fatalf("the preview wrote:\n%s", b)
	}
	if resp, _ := l.get(t, "/ui/action/"+view.ActionHooksInstall+"?tool=agy"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("agy: %d", resp.StatusCode)
	}
	form := url.Values{"tool": {"claude"}, "digest": {pv.Digest}}
	resp, body = l.post(t, "/ui/action/"+view.ActionHooksInstall, form)
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil {
		t.Fatalf("run: %d %s", resp.StatusCode, body)
	}
	if j := waitAppJob(t, l, job.ID); j.Code != 0 {
		t.Fatalf("job %+v", j)
	}
	b, _ := os.ReadFile(settings)
	if !strings.Contains(string(b), `system event --from-hook --tool claude`) || !strings.Contains(string(b), `"model": "opus"`) {
		t.Fatalf("settings.json:\n%s", b)
	}
	if hist, _ := os.ReadFile(filepath.Join(home, "state", "cairn", "history.jsonl")); !strings.Contains(string(hist), `"origin":"web"`) ||
		!strings.Contains(string(hist), "agents.hooks.install") {
		t.Fatalf("history:\n%s", hist)
	}
}

// TestAppHarnessSecretLookingNames: accounts named like secrets (session,
// auth, token1) keep their columns and cells (the commands' JSON is read
// raw, then each value redacted), and a real secret in a name is masked.
func TestAppHarnessSecretLookingNames(t *testing.T) {
	f := newChildCLI(t, "cli", nil)
	home := f.dir
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	files := map[string]string{
		".claude/CLAUDE.md":                      "main\n",
		".claude/skills/" + secret + "/SKILL.md": "x\n",
		"config/cairn/accounts/accounts.json":    `{"claude": ["session", "auth", "token1"]}`,
	}
	for _, a := range []string{"session", "auth", "token1"} {
		files["data/cairn/accounts/claude/"+a+"/CLAUDE.md"] = a + " only\n"
	}
	for p, s := range files {
		p = filepath.Join(home, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l := startActions(t, Options{}, dataFake(), f)
	resp, body := l.get(t, "/ui/harness")
	var doc uiHarness
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &doc) != nil || len(doc.Errors) > 0 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var cols []string
	for _, c := range doc.Inventory.Columns {
		cols = append(cols, c.Key)
	}
	if got := strings.Join(cols, " "); got != "claude claude@auth claude@session claude@token1" && got != "claude claude@session claude@auth claude@token1" {
		t.Fatalf("columns %q", got)
	}
	for _, r := range doc.Inventory.Rows {
		if r.Kind == "memory" && r.Cells["claude@session"].State != "≠" {
			t.Errorf("memory row %+v", r)
		}
	}
	if strings.Contains(body, secret) || !strings.Contains(body, "[redacted]") {
		t.Errorf("the secret in a skill name was not masked:\n%s", body)
	}
}
