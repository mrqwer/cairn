package cli

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/testtool"
)

// hubTestEnv is an isolated HOME/XDG with the tool directories and a fake
// bin directory; hubLookPath only finds fake tools there.
func hubTestEnv(t *testing.T) (dir, bin string) {
	t.Helper()
	dir = hostTestEnv(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PATH", os.Getenv("PATH"))
	for _, d := range []string{".claude", ".codex", ".gemini/config", ".gemini/antigravity-cli"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bin = filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	old := hubLookPath
	hubLookPath = func(name string) (string, error) {
		p := filepath.Join(bin, filepath.Base(name))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
		return "", exec.ErrNotFound
	}
	t.Cleanup(func() { hubLookPath = old })
	return dir, bin
}

func hubPut(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hubDir(dir string) string { return filepath.Join(dir, "config", "cairn", "hub") }

// snapshot is every file below roots with its bytes.
func snapshot(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, r := range roots {
		_ = filepath.WalkDir(r, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				b, _ := os.ReadFile(p)
				m[p] = string(b)
			}
			return nil
		})
	}
	return m
}

func TestConfigInitCreatesHubOnly(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(dir, ".claude", "CLAUDE.md"), "mine\n")
	hubPut(t, filepath.Join(dir, ".codex", "config.toml"), "model = \"x\"\n")
	before := snapshot(t, filepath.Join(dir, ".claude"), filepath.Join(dir, ".codex"), filepath.Join(dir, ".gemini"))
	out, err := runHost(t, "", "config", "init")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	after := snapshot(t, filepath.Join(dir, ".claude"), filepath.Join(dir, ".codex"), filepath.Join(dir, ".gemini"))
	if len(before) != len(after) {
		t.Fatalf("tool files changed: %v -> %v", before, after)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("%s changed", k)
		}
	}
	b, err := os.ReadFile(filepath.Join(hubDir(dir), "hub.toml"))
	if err != nil || !strings.HasPrefix(string(b), "version = 1") || !strings.Contains(string(b), "#") {
		t.Fatalf("hub.toml %q %v", b, err)
	}
	for _, d := range []string{"context", "rules", "skills", "commands", "agents", "snippets"} {
		if st, err := os.Stat(filepath.Join(hubDir(dir), d)); err != nil || !st.IsDir() {
			t.Errorf("%s not created", d)
		}
	}
	// The fresh hub validates.
	if out, err := runHost(t, "", "config", "validate"); err != nil {
		t.Fatalf("validate: %v\n%s", err, out)
	}
	// A second run never overwrites.
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n# mine\n")
	out, err = runHost(t, "", "config", "init")
	if err != nil || !strings.Contains(out, "hub already exists: "+filepath.Join(hubDir(dir), "hub.toml")) {
		t.Fatalf("%v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(hubDir(dir), "hub.toml")); string(b) != "version = 1\n# mine\n" {
		t.Fatalf("overwritten: %q", b)
	}
}

const githubHub = `version = 1
[mcp.github]
command = "github-mcp-server"
args = ["stdio"]
env = { GITHUB_TOKEN = { env = "GITHUB_TOKEN" }, LOG = "warn-literal-zzz" }
`

func TestConfigShowNeverPrintsLiteral(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), githubHub)
	for _, args := range [][]string{{"config", "show"}, {"config", "show", "--effective"}, {"config", "show", "mcp.github"},
		{"config", "show", "--json"}, {"config", "show", "--effective", "--json"}} {
		out, err := runHost(t, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if strings.Contains(out, "warn-literal-zzz") {
			t.Errorf("%v printed a literal:\n%s", args, out)
		}
		if !strings.Contains(out, "mcp.github") || !strings.Contains(out, "[literal]") {
			t.Errorf("%v:\n%s", args, out)
		}
		if !strings.Contains(out, `{ env = \"GITHUB_TOKEN\" }`) && !strings.Contains(out, `{ env = "GITHUB_TOKEN" }`) {
			t.Errorf("%v shows no env reference:\n%s", args, out)
		}
	}
}

func TestConfigShowReplacedMarked(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(dir, "config", "cairn", "cairn.toml"), "profile = \"work\"\n")
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), githubHub)
	hubPut(t, filepath.Join(dir, "config", "cairn", "profiles", "work", "hub", "hub.toml"),
		"version = 1\n[mcp.github]\ncommand = \"other-server\"\n")
	out, err := runHost(t, "", "config", "show")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "(replaced by profile)") || !strings.Contains(out, "other-server") || !strings.Contains(out, "github-mcp-server") {
		t.Fatalf("%s", out)
	}
	eff, err := runHost(t, "", "config", "show", "--effective")
	if err != nil || strings.Contains(eff, "replaced by") || strings.Contains(eff, "github-mcp-server") || !strings.Contains(eff, "other-server") {
		t.Fatalf("%v\n%s", err, eff)
	}
}

const claudeCtxHub = "version = 1\n[context.base]\ntools = [\"claude\"]\n"

func statusEnv(t *testing.T) string {
	t.Helper()
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), claudeCtxHub)
	hubPut(t, filepath.Join(hubDir(dir), "context", "base.md"), "Base\n")
	return dir
}

func TestConfigStatusJSONShape(t *testing.T) {
	statusEnv(t)
	out, err := runHost(t, "", "config", "status", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got struct {
		Items []struct {
			ID, Kind, Layer, Source string
			Renderings              []map[string]any
		}
		Skipped  []any `json:"skipped"`
		Problems []any `json:"problems"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(got.Items) != 1 || got.Items[0].ID != "context.base" || got.Skipped == nil || got.Problems == nil {
		t.Fatalf("%s", out)
	}
	rd := got.Items[0].Renderings
	if len(rd) == 0 {
		t.Fatalf("no renderings: %s", out)
	}
	for _, k := range []string{"tool", "scope", "path", "key", "ownership", "state", "executable", "trusted", "tracked_by_git", "diff", "fix"} {
		if _, ok := rd[0][k]; !ok {
			t.Errorf("missing %q", k)
		}
	}
	if rd[0]["state"] != "pending" {
		t.Errorf("state %v", rd[0]["state"])
	}
}

func TestConfigStatusExitCode3(t *testing.T) {
	statusEnv(t)
	out, err := runHost(t, "", "config", "status")
	if err != nil {
		t.Fatalf("plain status must exit 0: %v", err)
	}
	if !strings.Contains(out, "context.base") || !strings.Contains(out, "pending") || !strings.Contains(out, "in-sync 0 · pending 1") {
		t.Fatalf("%s", out)
	}
	_, err = runHost(t, "", "config", "status", "--exit-code")
	var ee *ExitError
	if !asExit(err, &ee) || ee.Code != 3 {
		t.Fatalf("want exit 3, got %v", err)
	}
}

func TestConfigStatusEscapesTerminalSequences(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[context.base]\ntools = [\"claude\"]\nfile = \"context/\\u001b]52;x.md\"\n")
	for _, args := range [][]string{{"config", "status"}, {"config", "validate"}, {"config", "show"}} {
		out, _ := runHost(t, "", args...)
		if strings.TrimSpace(out) == "" {
			t.Fatalf("%v printed nothing", args)
		}
		if strings.ContainsRune(out, 0x1b) {
			t.Fatalf("%v: escape reached output: %q", args, out)
		}
	}
}

func TestConfigStatusCorruptInventoryStillLists(t *testing.T) {
	dir := statusEnv(t)
	hubPut(t, filepath.Join(dir, "state", "cairn", "confighub", "managed.json"), "{not json")
	out, err := runHost(t, "", "config", "status")
	if !strings.Contains(out, "context.base") || !strings.Contains(out, "unreadable") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestConfigValidateListsHubProblemsWithLines(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[mcp.github]\ncommand = \"x\"\nbogus = 1\n")
	out, err := runHost(t, "", "config", "validate")
	if err == nil || !strings.Contains(out, "hub.toml:4:") {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "configuration ok") {
		t.Fatalf("%s", out)
	}
}

func TestConfigExplainHubItem(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), githubHub)
	out, err := runHost(t, "", "config", "explain", "hub.mcp.github")
	if err != nil || !strings.Contains(out, "user  (hub.toml:2)") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := runHost(t, "", "config", "explain", "hub.mcp.missing"); err == nil {
		t.Fatalf("want error: %s", out)
	}
	if out, err := runHost(t, "", "config", "explain", "profile"); err != nil || strings.Contains(out, "hub.toml") {
		t.Fatalf("plain keys unchanged: %v %s", err, out)
	}
}

func TestDoctorConfighubScope(t *testing.T) {
	dir, bin := hubTestEnv(t)
	testtool.Write(t, bin, testtool.Spec{Name: "claude", Version: "9.9.9"})
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n")
	out, err := runHost(t, "", "doctor", "confighub", "--all")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "untested version 9.9.9") || !strings.Contains(out, "Config hub") {
		t.Fatalf("%s", out)
	}
	if out, err := runHost(t, "", "config", "doctor", "--tool", "claude", "--json"); err != nil || !strings.Contains(out, "confighub.claude.version") || strings.Contains(out, "confighub.codex") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestPlainDoctorWithoutHubWritesNothing(t *testing.T) {
	dir, _ := hubTestEnv(t)
	before := snapshot(t, dir)
	if out, err := runHost(t, "", "doctor", "confighub", "--all"); err != nil || !strings.Contains(out, "cairn config init") {
		t.Fatalf("%v\n%s", err, out)
	}
	after := snapshot(t, dir)
	if len(before) != len(after) {
		t.Fatalf("doctor wrote files: %v", after)
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "cairn")); err == nil {
		t.Fatal("doctor created the config directory")
	}
}

func asExit(err error, out **ExitError) bool { return errors.As(err, out) }

func TestConfigInitPartialFailureCompletes(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hub := hubDir(dir)
	// A file where the "snippets" directory belongs makes init fail midway.
	hubPut(t, filepath.Join(hub, "snippets"), "in the way")
	if _, err := runHost(t, "", "config", "init"); err == nil {
		t.Fatal("want an error")
	}
	if _, err := os.Stat(filepath.Join(hub, "hub.toml")); err == nil {
		t.Fatal("hub.toml exists although a directory could not be created")
	}
	if err := os.Remove(filepath.Join(hub, "snippets")); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "config", "init"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, d := range []string{"context", "snippets"} {
		if st, err := os.Stat(filepath.Join(hub, d)); err != nil || !st.IsDir() {
			t.Errorf("%s missing", d)
		}
	}
	// A hub.toml that exists is kept when a directory is missing.
	hubPut(t, filepath.Join(hub, "hub.toml"), "version = 1\n# mine\n")
	_ = os.Remove(filepath.Join(hub, "agents"))
	if _, err := runHost(t, "", "config", "init"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(hub, "hub.toml")); string(b) != "version = 1\n# mine\n" {
		t.Fatalf("overwritten: %q", b)
	}
	if _, err := os.Stat(filepath.Join(hub, "agents")); err != nil {
		t.Error("missing directory not completed")
	}
}

func TestConfigShowJSONIncludesProblems(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[mcp.github]\ncommand = \"x\"\nbogus = 1\n")
	out, err := runSplit2(t, "config", "show", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Items    []any `json:"items"`
		Problems []struct{ File, Msg string }
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Items == nil || len(got.Problems) == 0 {
		t.Fatalf("%v\n%s", err, out)
	}
}

func runSplit2(t *testing.T, args ...string) (string, error) {
	t.Helper()
	o, _, err := runSplit(t, args...)
	return o, err
}

func TestConfigShowReplacedByIsLayerIndependent(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(dir, "config", "cairn", "cairn.toml"), "profile = \"work\"\n")
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), githubHub)
	// The profile layer disables the item: it is still marked replaced.
	hubPut(t, filepath.Join(dir, "config", "cairn", "profiles", "work", "hub", "hub.toml"),
		"version = 1\n[mcp.github]\ncommand = \"x\"\ndisabled = true\n")
	out, err := runHost(t, "", "config", "show")
	if err != nil || !strings.Contains(out, "(replaced by profile)") {
		t.Fatalf("%v\n%s", err, out)
	}
}
