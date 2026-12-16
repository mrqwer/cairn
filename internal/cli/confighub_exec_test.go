package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

const execHubTOML = `version = 1
[mcp.gh]
tools = ["codex"]
command = "gh-mcp"
args = ["stdio"]
env = { GITHUB_TOKEN = { env = "GH_TEST_TOKEN" } }
`

func TestConfigExecResolvesAndExecs(t *testing.T) {
	dir, bin := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), execHubTOML)
	hubPut(t, filepath.Join(bin, "gh-mcp"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(bin, "gh-mcp"), 0o755); err != nil {
		t.Fatal(err)
	}
	trustViaCLI(t, "mcp.gh")
	token := "gh" + "p_" + strings.Repeat("Cd3", 12)
	t.Setenv("GH_TEST_TOKEN", token)
	var gotPath string
	var gotArgv, gotEnv []string
	t.Cleanup(confighub.SetExecForTest(func(path string, argv, env []string) error {
		gotPath, gotArgv, gotEnv = path, argv, env
		return nil
	}))
	out, err := runHost(t, "", "config", "exec", "--tool", "codex", "mcp.gh", "--", "gh-mcp", "stdio")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out != "" {
		t.Fatalf("exec printed %q (stdout belongs to the server)", out)
	}
	if gotPath != filepath.Join(bin, "gh-mcp") || !slices.Equal(gotArgv, []string{"gh-mcp", "stdio"}) {
		t.Fatalf("exec %s %v", gotPath, gotArgv)
	}
	if !slices.Contains(gotEnv, "GITHUB_TOKEN="+token) {
		t.Fatal("token not in the server's environment")
	}
}

func TestConfigExecRefusesOtherArgvAndMissingEnv(t *testing.T) {
	dir, bin := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), execHubTOML)
	hubPut(t, filepath.Join(bin, "gh-mcp"), "#!/bin/sh\n")
	trustViaCLI(t, "mcp.gh")
	called := false
	t.Cleanup(confighub.SetExecForTest(func(string, []string, []string) error { called = true; return nil }))
	t.Setenv("GH_TEST_TOKEN", "")
	out, err := runHost(t, "", "config", "exec", "--tool", "codex", "mcp.gh", "--", "gh-mcp", "stdio")
	if hubExit(err) != 1 || called || !strings.Contains(out+err.Error(), "GH_TEST_TOKEN") {
		t.Fatalf("missing env: %v\n%s", err, out)
	}
	t.Setenv("GH_TEST_TOKEN", "x")
	out, err = runHost(t, "", "config", "exec", "--tool", "codex", "mcp.gh", "--", "sh", "-c", "id")
	if hubExit(err) != 1 || called {
		t.Fatalf("other argv: %v\n%s", err, out)
	}
	if _, err := runHost(t, "", "config", "exec", "--tool", "codex", "mcp.gh", "gh-mcp", "stdio"); err == nil || called {
		t.Fatal("argv without -- accepted")
	}
	if _, err := runHost(t, "", "config", "exec", "--tool", "codex", "mcp.gh", "--json", "--", "gh-mcp", "stdio"); err == nil || called {
		t.Fatal("--json accepted")
	}
}

// Settings entries are written now: apply exits 0, not 4.
func TestApplyWritesSettingEntry(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[setting.codex]\nmodel_reasoning_effort = \"high\"\n")
	hubPut(t, filepath.Join(dir, ".codex", "config.toml"), "# mine\nmodel = \"o3\"\n")
	out, err := runHost(t, "", "config", "apply", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(dir, ".codex", "config.toml")); got != "# mine\nmodel = \"o3\"\nmodel_reasoning_effort = 'high'\n" {
		t.Fatalf("got %q", got)
	}
	if out, err := runHost(t, "", "undo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(dir, ".codex", "config.toml")); got != "# mine\nmodel = \"o3\"\n" {
		t.Fatalf("after undo %q", got)
	}
}
