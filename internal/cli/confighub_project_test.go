package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// projectHubEnv is a hub test env with an empty hub and project p1
// registered; it returns the home and the project root.
func projectHubEnv(t *testing.T) (dir, repo string) {
	t.Helper()
	dir, _ = hubTestEnv(t)
	repo = filepath.Join(dir, "src", "p1")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "project", "add", "p1", "--root", repo); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n")
	return dir, repo
}

// statusOf is the state of ref's renderings in config status --json.
func statusOf(t *testing.T, ref string) []string {
	t.Helper()
	out, err := runHost(t, "", "config", "status", "--json")
	if err != nil && hubExit(err) != 0 {
		t.Fatalf("%v\n%s", err, out)
	}
	var rep struct {
		Items []struct {
			ID         string `json:"id"`
			Renderings []struct {
				State string `json:"state"`
			} `json:"renderings"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var states []string
	for _, it := range rep.Items {
		if it.ID == ref {
			for _, r := range it.Renderings {
				states = append(states, r.State)
			}
		}
	}
	return states
}

// A repository's proposals: --yes writes nothing for them, plain trust
// refuses, trust --from-repo shows the whole file (every line quoted) and
// approves it; then apply renders the section into the project.
func TestConfigTrustFromRepoShowsWholeFile(t *testing.T) {
	dir, repo := projectHubEnv(t)
	hubPut(t, filepath.Join(repo, ".cairn.toml"), "[task]\nsetup = [\"make\", \"deps\", \"a  b\"]\n\n[hub]\nversion = 1\n[hub.context.team]\ntools = [\"claude\"]\nfile = \"docs/team.md\"\n\n"+
		"[hub.hook.claude.evil]\nevent = \"Stop\"\ncommand = [\"evil\", \"run\"]\n")
	hubPut(t, filepath.Join(repo, "docs", "team.md"), "Team rules\n")
	if got := statusOf(t, "context.team"); strings.Join(got, ",") != "proposed" {
		t.Fatalf("states %v", got)
	}
	setTTY(t, false)
	out, err := runHost(t, "", "config", "apply", "--yes")
	if err != nil && hubExit(err) != 4 {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(repo, "CLAUDE.md")); err == nil {
		t.Fatal("--yes rendered a repo proposal")
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude", "settings.json")); err == nil {
		t.Fatal("--yes rendered a repo hook")
	}
	setTTY(t, true)
	if out, err := runHost(t, "y\n", "config", "trust", "hook.claude.evil"); err == nil || !strings.Contains(out+err.Error(), "--from-repo") {
		t.Fatalf("plain trust of a repo item: %v\n%s", err, out)
	}
	out, err = runHost(t, "y\n", "config", "trust", "context.team", "--from-repo")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{filepath.Join(repo, ".cairn.toml"), `"setup = [\"make\", \"deps\", \"a  b\"]"`, `"[hub.hook.claude.evil]"`, "trusted repo file of project p1",
		"setup command (cairn task runs it, one argument per line):\n    \"make\"\n    \"deps\"\n    \"a  b\"\n",
		`This also approves running the repo's setup command: "make" "deps" "a  b"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	if got := statusOf(t, "context.team"); strings.Join(got, ",") != "pending" {
		t.Fatalf("after trust: %v", got)
	}
	if got := statusOf(t, "hook.claude.evil"); strings.Join(got, ",") != "proposed" {
		t.Fatalf("hook after the file was trusted: %v", got)
	}
	setTTY(t, false)
	if out, err := runHost(t, "", "config", "apply", "--yes", "--project", "p1"); err != nil && hubExit(err) != 4 {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(readFile(t, filepath.Join(repo, "CLAUDE.md")), "Team rules") {
		t.Fatal("approved repo section not written")
	}
}

func TestConfigAdoptProjectCreatesOverride(t *testing.T) {
	dir, repo := projectHubEnv(t)
	out, err := runHost(t, "", "config", "adopt", "--help")
	if err != nil || strings.Contains(out, "stay unsupported") || !strings.Contains(out, "projects/<project>.toml") {
		t.Fatalf("help: %v\n%s", err, out)
	}
	hubPut(t, filepath.Join(repo, "CLAUDE.md"), "# hand written\n")
	setTTY(t, false)
	out, err = runHost(t, "", "config", "adopt", "--project", "p1", "--tool", "claude", "--item", "claude:context.claude-project", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(hubDir(dir), "projects", "p1.toml")); !strings.Contains(got, "[context.claude-project]") {
		t.Fatalf("p1.toml:\n%s", got)
	}
	if readFile(t, filepath.Join(repo, "CLAUDE.md")) != "# hand written\n" {
		t.Fatal("adopt changed the project file")
	}
	if got := statusOf(t, "context.claude-project"); strings.Join(got, ",") != "in-sync" {
		t.Fatalf("states %v", got)
	}
}
