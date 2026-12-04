package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mcpCall(id int, tool, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, tool, args) + "\n"
}

func TestKnowledgeMCPScopeFlags(t *testing.T) {
	dir, root := kbEnv(t)
	api, web := filepath.Join(dir, "api"), filepath.Join(dir, "web")
	for _, d := range []string{api, web} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	addProject(t, "api", api)
	addProject(t, "web", web)
	kbPut(t, root, "api/a.md", "---\nproject: api\n---\nAPINOTE pgxpool\n")
	kbPut(t, root, "web/b.md", "---\nproject: web\n---\nWEBNOTE pgxpool\n")
	kbPut(t, root, "free.md", "FREENOTE pgxpool\n")
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n" +
		mcpCall(2, "knowledge_search", `{"query":"pgxpool"}`)
	check := func(stdout string, want, not []string) {
		t.Helper()
		lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
		if len(lines) != 2 {
			t.Fatalf("want 2 protocol lines, got:\n%s", stdout)
		}
		for _, l := range lines {
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil || m["jsonrpc"] != "2.0" {
				t.Fatalf("not protocol: %q", l)
			}
		}
		for _, w := range want {
			if !strings.Contains(stdout, w) {
				t.Errorf("missing %s:\n%s", w, stdout)
			}
		}
		for _, n := range not {
			if strings.Contains(stdout, n) {
				t.Errorf("out of scope %s:\n%s", n, stdout)
			}
		}
	}
	out, _, err := runIn(t, strings.NewReader(in), "knowledge", "mcp", "--project", "api")
	if err != nil {
		t.Fatal(err)
	}
	check(out, []string{"APINOTE", "FREENOTE"}, []string{"WEBNOTE"})

	out, _, err = runIn(t, strings.NewReader(in), "kb", "mcp", "--all")
	if err != nil {
		t.Fatal(err)
	}
	check(out, []string{"APINOTE", "FREENOTE", "WEBNOTE"}, nil)

	t.Chdir(filepath.Join(web, "."))
	out, stderr, err := runIn(t, strings.NewReader(in), "knowledge", "mcp")
	if err != nil {
		t.Fatal(err)
	}
	check(out, []string{"WEBNOTE", "FREENOTE"}, []string{"APINOTE"})
	if !strings.Contains(stderr, `project "web"`) {
		t.Errorf("stderr does not name the scope: %q", stderr)
	}

	if _, _, err := runIn(t, strings.NewReader(in), "knowledge", "mcp", "--project", "api", "--all"); err == nil {
		t.Fatal("--project with --all accepted")
	}
	if _, _, err := runIn(t, strings.NewReader(in), "knowledge", "mcp", "--project", "nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("unknown project: %v", err)
	}
}
