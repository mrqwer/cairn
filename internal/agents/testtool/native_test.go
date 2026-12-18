package testtool_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/testtool"
)

// TestMain lets this test binary act as a fake native tool.
func TestMain(m *testing.M) {
	testtool.MaybeRun()
	os.Exit(m.Run())
}

// runFake runs the fake tool at p with HOME set to home and nothing else of
// the caller's environment.
func runFake(t *testing.T, p, home string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(p, args...)
	cmd.Env = []string{"HOME=" + home}
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

func readJSON(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestFakeClaudeMcpAddJSON(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	p := testtool.WriteNative(t, dir, "claude")
	if filepath.Dir(p) != dir || filepath.Base(p) != "claude" {
		t.Fatalf("path %s", p)
	}
	if out, code := runFake(t, p, home, "mcp", "add-json", "gh", `{"type":"stdio","command":"srv","args":["a"]}`, "--scope", "user"); code != 0 {
		t.Fatalf("add-json: %d %s", code, out)
	}
	m := readJSON(t, filepath.Join(home, ".claude.json"))
	srv := m["mcpServers"].(map[string]any)["gh"].(map[string]any)
	if srv["command"] != "srv" {
		t.Fatalf("server %v", srv)
	}
	// Adding the same name again fails, as the real tool does.
	if _, code := runFake(t, p, home, "mcp", "add-json", "gh", `{"command":"x"}`, "--scope", "user"); code == 0 {
		t.Fatal("duplicate add accepted")
	}
	if out, code := runFake(t, p, home, "mcp", "remove", "--scope", "user", "--", "gh"); code != 0 {
		t.Fatalf("remove: %d %s", code, out)
	}
	m = readJSON(t, filepath.Join(home, ".claude.json"))
	if _, ok := m["mcpServers"].(map[string]any)["gh"]; ok {
		t.Fatal("not removed")
	}
	if _, code := runFake(t, p, home, "mcp", "remove", "gh", "--scope", "user"); code == 0 {
		t.Fatal("remove of a missing server accepted")
	}

	// fail-add fails the next add once.
	if err := os.WriteFile(filepath.Join(dir, "claude.mode"), []byte("fail-add\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, code := runFake(t, p, home, "mcp", "add-json", "gh", `{"command":"srv"}`, "--scope", "user"); code == 0 {
		t.Fatal("fail-add did not fail")
	}
	if _, code := runFake(t, p, home, "mcp", "add-json", "gh", `{"command":"srv"}`, "--scope", "user"); code != 0 {
		t.Fatal("fail-add is one-shot")
	}

	// Plugins: install (with the source as JSON), enable, disable in the
	// plugin state file; -- ends the options.
	if out, code := runFake(t, p, home, "plugin", "install", "--", "sp", `{"source":"github:o/sp"}`); code != 0 {
		t.Fatalf("plugin install: %d %s", code, out)
	}
	if out, code := runFake(t, p, home, "plugin", "enable", "--", "sp"); code != 0 {
		t.Fatalf("plugin enable: %d %s", code, out)
	}
	st := readJSON(t, filepath.Join(home, ".claude", "plugins", "installed_plugins.json"))
	if sp := st["plugins"].(map[string]any)["sp"].(map[string]any); sp["enabled"] != true || sp["source"] != "github:o/sp" {
		t.Fatalf("plugin state %v", st)
	}
	if _, code := runFake(t, p, home, "plugin", "disable", "--", "sp"); code != 0 {
		t.Fatal("disable")
	}
	st = readJSON(t, filepath.Join(home, ".claude", "plugins", "installed_plugins.json"))
	if st["plugins"].(map[string]any)["sp"].(map[string]any)["enabled"] != false {
		t.Fatalf("plugin state %v", st)
	}

	calls := testtool.NativeLog(t, dir, "claude")
	if len(calls) != 9 || !slices.Equal(calls[0].Argv, []string{"mcp", "add-json", "gh", `{"type":"stdio","command":"srv","args":["a"]}`, "--scope", "user"}) {
		t.Fatalf("log %+v", calls)
	}
	if !slices.Contains(calls[0].Env, "HOME") || slices.Contains(calls[0].Env, "CAIRN_TESTTOOL") {
		t.Fatalf("env names %v", calls[0].Env)
	}
}

func TestFakeCodexMcpList(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	p := testtool.WriteNative(t, dir, "codex")
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("model = \"o3\"\n[mcp_servers.gh]\ncommand = \"srv\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, code := runFake(t, p, home, "mcp", "list", "--json")
	var list []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &list) != nil || len(list) != 1 || list[0]["name"] != "gh" {
		t.Fatalf("list %d %q", code, out)
	}
}

func TestFakeRewriteMode(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	p := testtool.WriteNative(t, dir, "claude")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.WriteFile(settings, []byte(`{"model":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "claude.mode"), []byte("rewrite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, code := runFake(t, p, home, "--version"); code != 0 {
		t.Fatal("version")
	}
	m := readJSON(t, settings)
	if m["model"] != "x" || m[testtool.RewriteKey] == nil {
		t.Fatalf("settings %v", m)
	}
}
