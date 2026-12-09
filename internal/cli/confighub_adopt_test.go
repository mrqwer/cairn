package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Review Focus 4: a literal secret in an adoptable entry is reported by the
// name of the variable to export; stdout, --json, --show and the refusal
// never hold the value.
func TestAdoptLiteralSecretVerdictPrintsNameOnly(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n")
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	hubPut(t, filepath.Join(dir, ".gemini", "config", "mcp_config.json"),
		`{"mcpServers": {"gh": {"command": "gh-mcp", "env": {"GITHUB_TOKEN": "`+tok+`"}}}}`)
	setTTY(t, false)
	check := func(what, out string) {
		t.Helper()
		if strings.Contains(out, tok) || strings.Contains(out, "Ab1Ab1") {
			t.Fatalf("%s holds the value:\n%s", what, out)
		}
		if !strings.Contains(out, "GITHUB_TOKEN") || !strings.Contains(out, "literal secret") {
			t.Fatalf("%s lacks the verdict or the name:\n%s", what, out)
		}
	}
	out, err := runHost(t, "", "config", "adopt")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	check("stdout", out)
	out, err = runHost(t, "", "config", "adopt", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	check("--json", out)
	var js struct {
		Found []struct{ Name, Verdict, Detail string } `json:"found"`
	}
	if err := json.Unmarshal([]byte(out), &js); err != nil || len(js.Found) == 0 {
		t.Fatalf("json: %v\n%s", err, out)
	}
	out, err = runHost(t, "", "config", "adopt", "--show", "agy:mcp.gh")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	check("--show", out)
	out, err = runHost(t, "", "config", "adopt", "--item", "agy:mcp.gh", "--yes")
	if err == nil {
		t.Fatalf("adopted a literal secret:\n%s", out)
	}
	check("refusal", out+err.Error())
	if got := readFile(t, filepath.Join(hubDir(dir), "hub.toml")); got != "version = 1\n" {
		t.Fatalf("hub changed:\n%s", got)
	}
}

// --yes accepts the named items but never approves an executable one: it
// is adopted untrusted.
func TestAdoptYesDoesNotTrustExecutables(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n")
	cfg := filepath.Join(dir, ".codex", "config.toml")
	hubPut(t, cfg, "[mcp_servers.fs]\ncommand = \"fs-mcp\"\n")
	for _, tty := range []bool{false, true} {
		setTTY(t, tty)
		out, err := runHost(t, "y\ny\n", "config", "adopt", "--item", "codex:mcp.fs", "--yes")
		if tty {
			// Already adopted by the first run.
			if err == nil || !strings.Contains(out+err.Error(), "already") {
				t.Fatalf("second adopt: %v\n%s", err, out)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !strings.Contains(out, "untrusted") || !strings.Contains(out, "cairn config trust mcp.fs") {
			t.Fatalf("output:\n%s", out)
		}
	}
	if _, err := os.Stat(trustJSONPath(dir)); err == nil {
		t.Fatal("trust.json written by --yes")
	}
	if got := readFile(t, filepath.Join(hubDir(dir), "hub.toml")); !strings.Contains(got, "[mcp.fs]") {
		t.Fatalf("not adopted:\n%s", got)
	}
	out, err := runHost(t, "", "config", "status")
	if err != nil || !strings.Contains(out, "mcp.fs  codex  user  untrusted") {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if got := readFile(t, cfg); got != "[mcp_servers.fs]\ncommand = \"fs-mcp\"\n" {
		t.Fatalf("tool file changed:\n%s", got)
	}
}

// The interactive acceptance of an executable item shows it in full and
// approves it.
func TestAdoptTerminalAcceptApprovesExecutable(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n")
	hubPut(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.fs]\ncommand = \"fs-mcp\"\nargs = [\"--root\", \"/srv\"]\n")
	setTTY(t, true)
	out, err := runHost(t, "y\n", "config", "adopt", "--item", "codex:mcp.fs")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"this runs code:", "\n    \"fs-mcp\"\n", "\n    \"--root\"\n", "\n    \"/srv\"\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	out, err = runHost(t, "", "config", "status")
	if err != nil || !strings.Contains(out, "mcp.fs  codex  user  in-sync") {
		t.Fatalf("status: %v\n%s", err, out)
	}
}

// drift --exit-code exits 3 when a shared section differs between tools.
func TestDriftExitCode3(t *testing.T) {
	dir, _ := hubTestEnv(t)
	desc, err := os.ReadFile(filepath.Join("..", "confighub", "targets", "codex.toml"))
	if err != nil {
		t.Fatal(err)
	}
	// Enable Codex's user AGENTS.md (unverified, so disabled by default).
	codex := strings.Replace(string(desc), "context_max_bytes = 32768\nenabled = false", "context_max_bytes = 32768\nenabled = true", 1)
	hubPut(t, filepath.Join(hubDir(dir), "targets", "codex.toml"), codex)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[context.base]\ntools = [\"claude\", \"codex\"]\n")
	hubPut(t, filepath.Join(hubDir(dir), "context", "base.md"), "Base\n")
	setTTY(t, false)
	if out, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := runHost(t, "", "config", "drift", "--exit-code"); err != nil {
		t.Fatalf("no drift yet: %v\n%s", err, out)
	}
	md := filepath.Join(dir, ".claude", "CLAUDE.md")
	hubPut(t, md, strings.Replace(readFile(t, md), "Base", "Base by hand", 1))
	out, err := runHost(t, "", "config", "drift")
	if err != nil || !strings.Contains(out, "context.base") || !strings.Contains(out, "Base by hand") {
		t.Fatalf("plain drift: %v\n%s", err, out)
	}
	if out, err := runHost(t, "", "config", "drift", "--exit-code"); hubExit(err) != 3 {
		t.Fatalf("want 3: %v\n%s", err, out)
	}
	out, err = runHost(t, "", "config", "drift", "--json")
	if err != nil || !strings.Contains(out, "\"sections\"") {
		t.Fatalf("json: %v\n%s", err, out)
	}
}

// Review fix 3: adopt counts the MCP servers that need the exec wrapper.
func TestAdoptListCountsWrapperServers(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n")
	hubPut(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.fs]\ncommand = \"fs-mcp\"\nenv_vars = [\"FS_TOKEN\"]\n")
	setTTY(t, false)
	out, err := runHost(t, "", "config", "adopt")
	if err != nil || !strings.Contains(out, "1 MCP server") || !strings.Contains(out, "cairn config exec") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Review fix 4: config init makes the hub private.
func TestConfigInitHubModes(t *testing.T) {
	dir, _ := hubTestEnv(t)
	if out, err := runHost(t, "", "config", "init"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for rel, want := range map[string]os.FileMode{"": 0o700, "context": 0o700, "skills": 0o700, "hub.toml": 0o600} {
		st, err := os.Stat(filepath.Join(hubDir(dir), rel))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%q: mode %o, want %o", rel, st.Mode().Perm(), want)
		}
	}
}
