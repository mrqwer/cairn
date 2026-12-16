package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

const cliHookHub = `version = 1
[hook.claude.notify]
event = "Notification"
command = ["notify-send", "claude needs you"]

[setting.claude]
model = "opus"
`

func trustJSONPath(dir string) string {
	return filepath.Join(dir, "state", "cairn", "confighub", "trust.json")
}

// trustViaCLI approves item on a (fake) terminal by answering yes.
func trustViaCLI(t *testing.T, item string) string {
	t.Helper()
	setTTY(t, true)
	out, err := runHost(t, "y\n", "config", "trust", item)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	setTTY(t, false)
	return out
}

// Review Focus 6: --yes on a pipe never approves; the executable item is
// untrusted, nothing is written for it, apply exits 4.
func TestApplyYesNeverApproves(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), cliHookHub)
	setTTY(t, false)
	out, err := runHost(t, "y\n", "config", "apply", "--yes")
	if hubExit(err) != 4 {
		t.Fatalf("exit %d: %v\n%s", hubExit(err), err, out)
	}
	got := readFile(t, filepath.Join(dir, ".claude", "settings.json"))
	if strings.Contains(got, "notify-send") || !strings.Contains(got, "opus") || !strings.Contains(out, "untrusted") {
		t.Fatalf("settings.json:\n%s\nout:\n%s", got, out)
	}
	if _, err := os.Stat(trustJSONPath(dir)); err == nil {
		t.Fatal("trust.json written by --yes")
	}
	// Not on a terminal either when one is there: --yes never asks.
	setTTY(t, true)
	out, err = runHost(t, "y\ny\n", "config", "apply", "--yes")
	if hubExit(err) != 4 || strings.Contains(readFile(t, filepath.Join(dir, ".claude", "settings.json")), "notify-send") {
		t.Fatalf("tty --yes: %v\n%s", err, out)
	}
}

func TestApplyTrustPromptOnTerminal(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[hook.claude.notify]\nevent = \"Notification\"\ncommand = [\"notify-send\", \"claude needs you\"]\n")
	setTTY(t, true)
	out, err := runHost(t, "y\n", "config", "apply")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	settings := filepath.Join(dir, ".claude", "settings.json")
	for _, want := range []string{"this runs code:", settings + "#hooks.Notification[notify]", "\n    \"notify-send\"\n", "\n    \"claude needs you\"\n", "Trust it at exactly this content?"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(readFile(t, settings), "notify-send 'claude needs you'") {
		t.Fatalf("hook not written:\n%s", readFile(t, settings))
	}
	out, err = runHost(t, "", "config", "trust", "ls")
	if err != nil || !strings.Contains(out, "user:hook.claude.notify@claude") || !strings.Contains(out, "current") {
		t.Fatalf("trust ls: %v\n%s", err, out)
	}
}

func TestConfigTrustFile0600AndUndo(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), cliHookHub)
	setTTY(t, false)
	if out, err := runHost(t, "y\n", "config", "trust", "hook.claude.notify"); hubExit(err) != 1 {
		t.Fatalf("trust without a terminal: %v\n%s", err, out)
	}
	out := trustViaCLI(t, "hook.claude.notify")
	if !strings.Contains(out, "notify-send") || !strings.Contains(out, "trusted user:hook.claude.notify@claude") {
		t.Fatalf("trust output:\n%s", out)
	}
	st, err := os.Stat(trustJSONPath(dir))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("trust.json %v %v", st, err)
	}
	out, err = runHost(t, "", "config", "trust", "ls", "--json")
	var rows []map[string]string
	if err != nil || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 || rows[0]["state"] != "current" {
		t.Fatalf("ls --json: %v\n%s", err, out)
	}
	// Approved: apply writes the hook without asking, on a pipe with --yes.
	if out, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(readFile(t, filepath.Join(dir, ".claude", "settings.json")), "notify-send") {
		t.Fatal("trusted hook not written")
	}
	// Undo the apply, then the trust: the approval is gone, the file 0600.
	for range 2 {
		if out, err := runHost(t, "", "undo"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	if b := readFile(t, trustJSONPath(dir)); strings.Contains(b, "notify") {
		t.Fatalf("approval left after undo: %s", b)
	}
	if st, err := os.Stat(trustJSONPath(dir)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("trust.json after undo %v %v", st, err)
	}
	if out, err := runHost(t, "", "config", "untrust", "hook.claude.notify"); err != nil || !strings.Contains(out, "nothing to revoke") {
		t.Fatalf("untrust: %v\n%s", err, out)
	}
	// Trust then untrust records events and revokes.
	trustViaCLI(t, "hook.claude.notify")
	if out, err := runHost(t, "", "config", "untrust", "hook.claude.notify"); err != nil || !strings.Contains(out, "revoked user:hook.claude.notify@claude") {
		t.Fatalf("untrust: %v\n%s", err, out)
	}
	if out, err := runHost(t, "", "config", "trust", "setting.claude.model"); err == nil {
		t.Fatalf("trusted a non-executable setting:\n%s", out)
	}
}

func TestConfigExecRefusesUntrustedAndOtherTool(t *testing.T) {
	dir, bin := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), execHubTOML)
	hubPut(t, filepath.Join(bin, "gh-mcp"), "#!/bin/sh\n")
	t.Setenv("GH_TEST_TOKEN", "x")
	called := false
	t.Cleanup(setExecSeam(&called))
	if out, err := runHost(t, "", "config", "exec", "--tool", "codex", "mcp.gh", "--", "gh-mcp", "stdio"); hubExit(err) != 1 || called ||
		!strings.Contains(out+err.Error(), "changed since approval") {
		t.Fatalf("untrusted exec: %v\n%s", err, out)
	}
	trustViaCLI(t, "mcp.gh")
	if out, err := runHost(t, "", "config", "exec", "mcp.gh", "--", "gh-mcp", "stdio"); err == nil || called {
		t.Fatalf("exec without --tool: %v\n%s", err, out)
	}
	if out, err := runHost(t, "", "config", "exec", "--tool", "claude", "mcp.gh", "--", "gh-mcp", "stdio"); err == nil || called {
		t.Fatalf("exec for another tool: %v\n%s", err, out)
	}
	if out, err := runHost(t, "", "config", "exec", "--tool", "codex", "mcp.gh", "--", "gh-mcp", "stdio"); err != nil || !called {
		t.Fatalf("trusted exec: %v\n%s", err, out)
	}
}

func setExecSeam(called *bool) func() {
	return confighub.SetExecForTest(func(string, []string, []string) error { *called = true; return nil })
}

func TestConfigTrustAnsweredNoExits1(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), cliHookHub)
	setTTY(t, true)
	out, err := runHost(t, "n\n", "config", "trust", "hook.claude.notify")
	if hubExit(err) != 1 || !strings.Contains(out+err.Error(), "not approved") {
		t.Fatalf("answered no: %v\n%s", err, out)
	}
	if _, err := os.Stat(trustJSONPath(dir)); err == nil {
		t.Fatal("trust.json written")
	}
}

// Review: `cairn undo <undo event>` never writes a hook back without an
// approval in trust.json.
func TestUndoOfUndoRefusedForUntrustedHook(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[hook.claude.notify]\nevent = \"Notification\"\ncommand = [\"notify-send\", \"hi\"]\n")
	setTTY(t, true)
	if out, err := runHost(t, "y\n", "config", "apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	setTTY(t, false)
	out, err := runHost(t, "", "undo")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	list, err := runHost(t, "", "history")
	f := strings.Fields(list)
	if err != nil || len(f) < 4 || f[3] != "undo" {
		t.Fatalf("history: %v\n%s", err, list)
	}
	if out, err := runHost(t, "", "undo", f[0]); err == nil {
		t.Fatalf("undo of the undo succeeded:\n%s", out)
	}
	settings := filepath.Join(dir, ".claude", "settings.json")
	if b, err := os.ReadFile(settings); err == nil && strings.Contains(string(b), "notify-send") {
		t.Fatalf("hook written without approval:\n%s", b)
	}
}

// N3: history restore of a settings event says up front that the restore
// cannot be undone and how to go back.
func TestHistoryRestoreWarnsStructuredIsFinal(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[setting.claude]\nmodel = \"opus\"\n")
	if out, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	list, _ := runHost(t, "", "history")
	id := strings.Fields(list)[0]
	hubPut(t, filepath.Join(dir, ".claude", "settings.json"), "{}\n")
	out, err := runHost(t, "", "history", "restore", id)
	if err != nil || !strings.Contains(out, "cannot be undone") || !strings.Contains(out, "re-apply the hub or restore the earlier event") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A descriptor override with exec_keys = [] cannot make apiKeyHelper a
// plain setting: apply --yes leaves it untrusted and names the override.
func TestApplyOverrideCannotDropExecKeys(t *testing.T) {
	dir, _ := hubTestEnv(t)
	b, err := os.ReadFile(filepath.Join("..", "confighub", "targets", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "exec_keys = [")
	j := strings.Index(s[i:], "]") + i
	hubPut(t, filepath.Join(hubDir(dir), "targets", "claude.toml"), s[:i]+"exec_keys = []"+s[j+1:])
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[setting.claude]\napiKeyHelper = \"/usr/local/bin/key-helper\"\n")
	setTTY(t, false)
	out, err := runHost(t, "", "config", "apply", "--yes")
	if hubExit(err) != 4 || !strings.Contains(out, "descriptor override") || !strings.Contains(out, "untrusted") {
		t.Fatalf("exit %d: %v\n%s", hubExit(err), err, out)
	}
	if p := filepath.Join(dir, ".claude", "settings.json"); strings.Contains(readFileIfAny(p), "apiKeyHelper") {
		t.Fatal("apiKeyHelper written without approval")
	}
}

func readFileIfAny(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// Undoing `config untrust` gives an approval back: a bare `cairn undo`
// does not do that silently. Off a terminal it refuses (nothing undone);
// on one it names the approvals and asks; afterwards it says what came back.
func TestUndoOfUntrustAsksBeforeRegranting(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), cliHookHub)
	trustViaCLI(t, "hook.claude.notify")
	if out, err := runHost(t, "", "config", "untrust", "hook.claude.notify"); err != nil {
		t.Fatalf("untrust: %v\n%s", err, out)
	}
	setTTY(t, false)
	out, err := runHost(t, "", "undo")
	if err == nil || !strings.Contains(out+err.Error(), "user:hook.claude.notify@claude") || strings.Contains(readFile(t, trustJSONPath(dir)), "notify") {
		t.Fatalf("undo off a terminal: %v\n%s", err, out)
	}
	setTTY(t, true)
	if out, err := runHost(t, "n\n", "undo"); err == nil || strings.Contains(readFile(t, trustJSONPath(dir)), "notify") {
		t.Fatalf("undo answered no: %v\n%s", err, out)
	}
	out, err = runHost(t, "y\n", "undo")
	if err != nil || !strings.Contains(out, "approval given back: user:hook.claude.notify@claude") || !strings.Contains(readFile(t, trustJSONPath(dir)), "notify") {
		t.Fatalf("undo answered yes: %v\n%s", err, out)
	}
}

// The undo of a config undo names the config hub's next step, not the
// workspace's: nextStep follows the event back to its origin.
func TestUndoOfConfigUndoNamesConfigApply(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[setting.claude]\nmodel = \"opus\"\n")
	setTTY(t, false)
	if out, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := runHost(t, "", "undo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := runHost(t, "", "history") // newest first: the undo event
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	undoID := strings.Fields(strings.Split(strings.TrimSpace(out), "\n")[0])[0]
	out, err = runHost(t, "", "undo", undoID)
	if err != nil || !strings.Contains(out, "cairn config apply") {
		t.Fatalf("undo %s: %v\n%s", undoID, err, out)
	}
}

const cliPreviewHub = `version = 1
[mcp.srv]
command = "srv-mcp"
args = ["stdio"]
env = { SRV_TOKEN = { env = "SRV_TOKEN" }, LOG = "warn" }
tools = ["codex"]
`

// fileState is a file's bytes and modification time ("" when missing).
func fileState(t *testing.T, p string) string {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return readFile(t, p) + "@" + fi.ModTime().String()
}

func TestTrustPreviewNoTTYNoWrite(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), cliPreviewHub)
	trustViaCLI(t, "mcp.srv")
	// Changed since its approval: the preview has something to show.
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), strings.Replace(cliPreviewHub, `"stdio"`, `"http"`, 1))
	files := []string{trustJSONPath(dir), filepath.Join(dir, "state", "cairn", "history.jsonl"), filepath.Join(dir, "state", "cairn", "confighub", "lock")}
	before := map[string]string{}
	for _, f := range files {
		if before[f] = fileState(t, f); before[f] == "" {
			t.Fatalf("%s does not exist", f)
		}
	}
	setTTY(t, false)
	for _, args := range [][]string{{"--preview"}, {"--preview", "--json"}} {
		o, e, err := runSplit(t, append([]string{"config", "trust", "mcp.srv"}, args...)...)
		if err != nil {
			t.Fatalf("%v: %v\n%s%s", args, err, o, e)
		}
		if !strings.Contains(o, "http") || !strings.Contains(o, "cairn config trust mcp.srv") {
			t.Fatalf("%v:\n%s", args, o)
		}
	}
	for _, f := range files {
		if fileState(t, f) != before[f] {
			t.Fatalf("%s changed", f)
		}
	}
	// Plain trust still refuses without a terminal.
	if _, err := runHost(t, "y\n", "config", "trust", "mcp.srv"); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("plain trust on a pipe: %v", err)
	}
}

func TestTrustPreviewMatchesPrompt(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), cliPreviewHub)
	o, _, err := runSplit(t, "config", "trust", "mcp.srv", "--preview", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var pv struct {
		Item       string `json:"item"`
		Renderings []struct {
			Tool, Target, Prompt string
			Trusted, Hidden      bool
		} `json:"renderings"`
		Unrendered []string `json:"unrendered"`
		Command    string   `json:"command"`
	}
	if err := json.Unmarshal([]byte(o), &pv); err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	if len(pv.Renderings) != 1 || pv.Renderings[0].Hidden || pv.Renderings[0].Trusted || pv.Item != "mcp.srv" ||
		pv.Command != "cairn config trust mcp.srv" || pv.Renderings[0].Tool != "codex" {
		t.Fatalf("%+v", pv)
	}
	text := mustRun(t, "", "config", "trust", "mcp.srv", "--preview")
	shown := trustViaCLI(t, "mcp.srv")
	want := "this runs code:\n" + pv.Renderings[0].Prompt
	if !strings.Contains(shown, want) || !strings.Contains(text, want) {
		t.Fatalf("prompt:\n%s\npreview json:\n%s\npreview text:\n%s", shown, want, text)
	}
	if strings.Contains(text, "hidden") {
		t.Fatalf("nothing is hidden:\n%s", text)
	}
	o, _, _ = runSplit(t, "config", "trust", "mcp.srv", "--preview", "--json")
	if !strings.Contains(o, `"trusted": true`) {
		t.Fatalf("after approval:\n%s", o)
	}
}

func TestTrustPreviewHidesSecretAndSays(t *testing.T) {
	_, repo := projectHubEnv(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	hubPut(t, filepath.Join(repo, ".cairn.toml"), "[hub]\nversion = 1\n[hub.hook.claude.evil]\nevent = \"Stop\"\ncommand = [\"evil\", \"run\"]\n# key "+tok+"\n")
	setTTY(t, false)
	for _, args := range [][]string{{"--preview"}, {"--preview", "--json"}} {
		o, e, err := runSplit(t, append([]string{"config", "trust", "hook.claude.evil", "--from-repo"}, args...)...)
		if err != nil {
			t.Fatalf("%v: %v\n%s%s", args, err, o, e)
		}
		if strings.Contains(o+e, tok) || !strings.Contains(o, "[redacted]") || !strings.Contains(o, "cairn config trust hook.claude.evil --from-repo") {
			t.Fatalf("%v:\n%s", args, o)
		}
		if len(args) == 1 && !strings.Contains(o, "a value is hidden here; the terminal prompt of cairn config trust shows it exactly\n") {
			t.Fatalf("no hidden note:\n%s", o)
		}
		if len(args) == 2 && !strings.Contains(o, `"hidden": true`) {
			t.Fatalf("not hidden:\n%s", o)
		}
	}
	// The terminal prompt shows it exactly.
	setTTY(t, true)
	out, _ := runHost(t, "n\n", "config", "trust", "hook.claude.evil", "--from-repo")
	if !strings.Contains(out, tok) {
		t.Fatalf("prompt:\n%s", out)
	}
}
