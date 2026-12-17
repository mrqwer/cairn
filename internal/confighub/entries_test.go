package confighub_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/history"
)

const fakeCairn = "/opt/cairn/bin/cairn"

// entryRig is a rig whose executable items count as trusted (trust
// arrives with a later task) and whose wrapper is fakeCairn.
func entryRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	t.Cleanup(confighub.TrustEverything())
	t.Cleanup(confighub.SetCairnPathForTest(func() (string, error) { return fakeCairn, nil }))
	return r
}

// nativeRefs writes a user descriptor for tool whose MCP user target
// expands references natively (env_refs = "native").
func nativeRefs(t *testing.T, e confighub.Env, tool string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("targets", tool+".toml"))
	if err != nil {
		t.Fatal(err)
	}
	blocks := strings.Split(string(data), "[[targets]]")
	for i := 1; i < len(blocks); i++ {
		k := kindLine.FindStringSubmatch(blocks[i])
		s := scopeLine.FindStringSubmatch(blocks[i])
		if k != nil && s != nil && k[1] == "mcp" && s[1] == "user" {
			blocks[i] = strings.Replace(blocks[i], `env_refs = "wrapper"`, `env_refs = "native"`, 1)
		}
	}
	put(t, filepath.Join(userHub(e), "targets"), tool+".toml", strings.Join(blocks, "[[targets]]"))
}

func (r *rig) codexTOML() string    { return r.fh.path(".codex/config.toml") }
func (r *rig) claudeJSON() string   { return r.fh.path(".claude/settings.json") }
func (r *rig) agyMCP() string       { return r.fh.path(".gemini/config/mcp_config.json") }
func (r *rig) agySettings() string  { return r.fh.path(".gemini/antigravity-cli/settings.json") }
func (r *rig) write(p, body string) { r.t.Helper(); put(r.t, filepath.Dir(p), filepath.Base(p), body) }

func (r *rig) undo() (history.Event, error) {
	r.t.Helper()
	evs := r.events()
	return r.hs.Undo(evs[0].ID)
}

const codexBefore = `# my codex config
model = "o3"

[projects."/p"]
trust_level = "trusted" # keep me
`

func TestEntryApplyCodexMCPTable(t *testing.T) {
	r := entryRig(t)
	r.write(r.codexTOML(), codexBefore)
	r.hub(`version = 1
[mcp.web]
tools = ["codex"]
url = "https://mcp.example.com/mcp"

[mcp.gh]
tools = ["codex"]
command = "gh-mcp"
args = ["stdio"]
env = { GITHUB_TOKEN = { env = "GITHUB_TOKEN" } }

[setting.codex]
model_reasoning_effort = "high"
`, nil)
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatalf("%v\n%+v", err, res)
	}
	if len(res.Written) != 3 || len(res.Skipped) != 0 {
		t.Fatalf("written %+v skipped %+v warnings %v", res.Written, res.Skipped, res.Warnings)
	}
	want := `# my codex config
model = "o3"
model_reasoning_effort = 'high'

[projects."/p"]
trust_level = "trusted" # keep me

[mcp_servers.gh]
command = '` + fakeCairn + `'
args = ['config', 'exec', '--tool', 'codex', 'mcp.gh', '--', 'gh-mcp', 'stdio']
env_vars = ['GITHUB_TOKEN', 'HOME', 'PATH', 'CLAUDE_CONFIG_DIR', 'CODEX_HOME', 'XDG_CONFIG_HOME', 'XDG_STATE_HOME', 'XDG_DATA_HOME', 'XDG_CACHE_HOME', 'XDG_RUNTIME_DIR', 'SSH_AUTH_SOCK', 'GNUPGHOME', 'GPG_AGENT_INFO', 'DBUS_SESSION_BUS_ADDRESS', 'PASSWORD_STORE_DIR']

[mcp_servers.web]
url = 'https://mcp.example.com/mcp'
`
	if got := readS(t, r.codexTOML()); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// One event, one snapshot of the file, one op per entry, hashes only.
	ev := r.events()[0]
	if len(ev.Files) != 1 {
		t.Fatalf("files %d", len(ev.Files))
	}
	var ops []confighub.Op
	if err := json.Unmarshal(ev.Ops, &ops); err != nil || len(ops) != 3 {
		t.Fatalf("ops %v %s", err, ev.Ops)
	}
	for _, op := range ops {
		if op.Ownership != "entry" || op.Key == "" || op.AfterHash == "" || !op.AfterExists || op.BeforeExists || op.InvAfter == nil {
			t.Fatalf("op %+v", op)
		}
	}
	inv := r.inv()
	for _, k := range []string{"mcp_servers.web", "mcp_servers.gh", "model_reasoning_effort"} {
		if en, ok := inv.GetKey(r.codexTOML(), k); !ok || en.Class != "hub-entry" || en.SHA256 == "" {
			t.Fatalf("no record for %s: %+v", k, inv.Entries)
		}
	}
	if _, err := r.apply(confighub.Filter{}, nil); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("second apply: %v", err)
	}
	// Undo gives the file back byte for byte.
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, r.codexTOML()); got != codexBefore {
		t.Fatalf("after undo:\n%q", got)
	}
	if len(r.inv().Entries) != 0 {
		t.Fatalf("records left: %+v", r.inv().Entries)
	}
}

const claudeSettings = "{\r\n  \"theme\": \"dark\",\r\n  \"futureKey\": {\"nested\": [1, 2.50, {\"x\": null}]},\r\n  \"permissions\": {\r\n    \"allow\": [\"Bash(ls)\"]\r\n  }\r\n}\r\n"

func TestEntryApplyClaudeSettingsKeepsUnknownKeys(t *testing.T) {
	r := entryRig(t)
	r.write(r.claudeJSON(), claudeSettings)
	r.hub("version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	want := "{\r\n  \"theme\": \"dark\",\r\n  \"futureKey\": {\"nested\": [1, 2.50, {\"x\": null}]},\r\n  \"permissions\": {\r\n    \"allow\": [\"Bash(ls)\"]\r\n  },\r\n  \"model\": \"opus\"\r\n}\r\n"
	if got := readS(t, r.claudeJSON()); got != want {
		t.Fatalf("got %q", got)
	}
	// A changed value is replaced in place; the rest stays.
	r.hub("version = 1\n[setting.claude]\nmodel = \"haiku\"\n", nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, r.claudeJSON()); got != strings.Replace(want, "opus", "haiku", 1) {
		t.Fatalf("got %q", got)
	}
	// Removing the setting from the hub removes only our member.
	h := r.hub("version = 1\n[setting.claude]\neffort = \"high\"\n", nil)
	if st := oneStep(t, r.plan(h, confighub.Filter{PruneAll: true}), "setting.claude.model", "claude"); st.Action != confighub.ActionRemove {
		t.Fatalf("orphan %s %s", st.Rendering.State, st.Action)
	}
	if _, err := r.apply(confighub.Filter{PruneAll: true}, nil); err != nil {
		t.Fatal(err)
	}
	got := readS(t, r.claudeJSON())
	if strings.Contains(got, "haiku") || !strings.HasPrefix(got, "{\r\n  \"theme\": \"dark\",\r\n  \"futureKey\": {\"nested\": [1, 2.50, {\"x\": null}]},") ||
		!strings.Contains(got, "\"effort\": \"high\"") {
		t.Fatalf("got %q", got)
	}
}

func TestEntryApplyAgyMCP(t *testing.T) {
	r := entryRig(t)
	r.write(r.agyMCP(), "{\n  \"mcpServers\": {\n    \"mine\": {\"command\": \"mine-mcp\"}\n  }\n}\n")
	r.hub(`version = 1
[mcp.wiki]
tools = ["agy"]
url = "https://mcp.example.com/mcp"

[mcp.svc]
tools = ["agy"]
command = "svc-mcp"
env = { LOG = "warn", API_TOKEN = { env = "SVC_TOKEN" } }

[setting.agy]
theme = "dark"
`, nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	want := `{
  "mcpServers": {
    "mine": {"command": "mine-mcp"},
    "svc": {
      "args": [
        "config",
        "exec",
        "--tool",
        "agy",
        "mcp.svc",
        "--",
        "svc-mcp"
      ],
      "command": "` + fakeCairn + `",
      "env": {
        "LOG": "warn"
      }
    },
    "wiki": {
      "serverUrl": "https://mcp.example.com/mcp"
    }
  }
}
`
	if got := readS(t, r.agyMCP()); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := readS(t, r.agySettings()); got != "{\n  \"theme\": \"dark\"\n}\n" {
		t.Fatalf("settings %q", got)
	}
	// The settings file did not exist: undo removes it again.
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if exists(r.agySettings()) {
		t.Fatal("created settings.json left after undo")
	}
	if got := readS(t, r.agyMCP()); got != "{\n  \"mcpServers\": {\n    \"mine\": {\"command\": \"mine-mcp\"}\n  }\n}\n" {
		t.Fatalf("after undo %q", got)
	}
}

func TestEntryEditedAndConflict(t *testing.T) {
	r := entryRig(t)
	const hub = "version = 1\n[mcp.web]\ntools = [\"codex\"]\nurl = \"https://mcp.example.com/mcp\"\n"
	mine := "[mcp_servers.web]\nurl = \"https://mine.example.com\"\n"
	r.write(r.codexTOML(), mine)
	h := r.hub(hub, nil)
	if st := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.web", "codex").Rendering.State; st != confighub.StateConflict {
		t.Fatalf("state %s", st)
	}
	res, err := r.apply(confighub.Filter{}, nil)
	if !errors.Is(err, confighub.ErrUnchanged) || len(res.Skipped) != 1 || res.Skipped[0].State != confighub.StateConflict {
		t.Fatalf("%v %+v", err, res.Skipped)
	}
	if readS(t, r.codexTOML()) != mine {
		t.Fatal("user's server changed")
	}

	// Ours, then edited by hand: skipped; --overwrite; undo restores the edit.
	r.write(r.codexTOML(), "")
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(readS(t, r.codexTOML()), "mcp.example.com/mcp", "mcp.example.com/v2", 1)
	r.write(r.codexTOML(), edited)
	if st := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.web", "codex").Rendering.State; st != confighub.StateEdited {
		t.Fatalf("state %s", st)
	}
	res, err = r.apply(confighub.Filter{}, nil)
	if !errors.Is(err, confighub.ErrUnchanged) || len(res.Skipped) != 1 || res.Skipped[0].State != confighub.StateEdited {
		t.Fatalf("%v %+v", err, res.Skipped)
	}
	if _, err := r.apply(confighub.Filter{Overwrite: []string{r.codexTOML()}}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readS(t, r.codexTOML()), "v2") {
		t.Fatal("not overwritten")
	}
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, r.codexTOML()); got != edited {
		t.Fatalf("undo: %q want %q", got, edited)
	}
}

func TestEntryUndoAfterToolChangedUnrelatedKey(t *testing.T) {
	r := entryRig(t)
	const start = "model = \"o3\"\n"
	r.write(r.codexTOML(), start)
	r.hub("version = 1\n[mcp.web]\ntools = [\"codex\"]\nurl = \"https://mcp.example.com/mcp\"\n", nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	// The tool records a trusted project after our table.
	r.write(r.codexTOML(), readS(t, r.codexTOML())+"\n[projects.\"/p\"]\ntrust_level = \"trusted\"\n")
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if got, want := readS(t, r.codexTOML()), start+"\n[projects.\"/p\"]\ntrust_level = \"trusted\"\n"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if _, ok := r.inv().GetKey(r.codexTOML(), "mcp_servers.web"); ok {
		t.Fatal("record left")
	}
	// The tool rewrote our table meanwhile: a conflict for that entry only.
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	r.write(r.codexTOML(), strings.Replace(readS(t, r.codexTOML()), "mcp.example.com/mcp", "other.example.com", 1))
	_, err := r.undo()
	var pe *history.PartialError
	if !errors.Is(err, history.ErrConflict) && !errors.As(err, &pe) {
		t.Fatalf("want conflict, got %v", err)
	}
}

// An update of our own value, then an unrelated change by the tool: undo
// writes the value of the Before snapshot back with the editor.
func TestEntryUndoUpdateRestoresBeforeValue(t *testing.T) {
	r := entryRig(t)
	r.write(r.codexTOML(), codexBefore)
	r.hub("version = 1\n[setting.codex]\nmodel_reasoning_effort = \"low\"\n", nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	low := readS(t, r.codexTOML())
	r.hub("version = 1\n[setting.codex]\nmodel_reasoning_effort = \"high\"\n", nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	extra := "\n[projects.\"/q\"]\ntrust_level = \"trusted\"\n"
	r.write(r.codexTOML(), readS(t, r.codexTOML())+extra)
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, r.codexTOML()); got != low+extra {
		t.Fatalf("got %q want %q", got, low+extra)
	}
	en, ok := r.inv().GetKey(r.codexTOML(), "model_reasoning_effort")
	if !ok || en.SHA256 != confighub.ValueHash("low") {
		t.Fatalf("record %+v", en)
	}
}

func TestEntryNotSurgicalSkippedOthersProceed(t *testing.T) {
	r := entryRig(t)
	const inline = "mcp_servers = { other = { url = \"x\" } }\n"
	r.write(r.codexTOML(), inline)
	r.write(r.claudeJSON(), "{}\n")
	h := r.hub("version = 1\n[mcp.web]\ntools = [\"codex\"]\nurl = \"https://mcp.example.com/mcp\"\n[setting.claude]\nmodel = \"opus\"\n", nil)
	p := r.plan(h, confighub.Filter{})
	if s := oneStep(t, p, "mcp.web", "codex"); s.Rendering.State != confighub.StateMalformed {
		t.Fatalf("state %s\n%s", s.Rendering.State, dumpSteps(p))
	}
	if !strings.Contains(dumpSteps(p), "cannot edit surgically (line 1)") {
		t.Fatalf("reason:\n%s", dumpSteps(p))
	}
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil || len(res.Written) != 1 || res.Written[0].Tool != "claude" || len(res.Skipped) != 1 {
		t.Fatalf("%v %+v %+v", err, res.Written, res.Skipped)
	}
	if readS(t, r.codexTOML()) != inline {
		t.Fatal("codex file changed")
	}
}

func TestEntryRmAndUndo(t *testing.T) {
	r := entryRig(t)
	r.write(r.codexTOML(), codexBefore)
	r.hub("version = 1\n[mcp.web]\ntools = [\"codex\"]\nurl = \"https://mcp.example.com/mcp\"\n[mcp.api]\ntools = [\"codex\"]\nurl = \"https://api.example.com/mcp\"\n", nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	applied := readS(t, r.codexTOML())
	ref, _ := confighub.ParseRef("mcp.web")
	h, _ := confighub.Load(r.loadedEnv())
	res, err := confighub.Remove(context.Background(), h, ref, r.hs)
	if err != nil || len(res.Removed) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	got := readS(t, r.codexTOML())
	if strings.Contains(got, "mcp_servers.web") || !strings.Contains(got, "mcp_servers.api") || !strings.HasPrefix(got, codexBefore) {
		t.Fatalf("after rm:\n%s", got)
	}
	if _, ok := r.inv().GetKey(r.codexTOML(), "mcp_servers.web"); ok {
		t.Fatal("record left after rm")
	}
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, r.codexTOML()); got != applied {
		t.Fatalf("after undo of rm:\n%q\nwant\n%q", got, applied)
	}
	if _, ok := r.inv().GetKey(r.codexTOML(), "mcp_servers.web"); !ok {
		t.Fatal("record not restored")
	}
}

func TestEntryCASKeepsConcurrentWriterBytes(t *testing.T) {
	r := entryRig(t)
	r.write(r.codexTOML(), codexBefore)
	r.hub("version = 1\n[setting.codex]\nmodel_reasoning_effort = \"high\"\n", nil)
	theirs := codexBefore + "\n[projects.\"/q\"]\ntrust_level = \"trusted\"\n"
	t.Cleanup(confighub.SetBeforeWrite(func(p string) {
		if p == r.codexTOML() {
			r.write(p, theirs)
		}
	}))
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil || len(res.Skipped) != 1 || res.Skipped[0].State != confighub.StateChanged {
		t.Fatalf("%v %+v", err, res.Skipped)
	}
	if readS(t, r.codexTOML()) != theirs || len(r.events()) != 0 {
		t.Fatal("the other writer's bytes were not kept")
	}
}

func TestEntryNaNNeverInSync(t *testing.T) {
	r := entryRig(t)
	r.write(r.codexTOML(), "ratio = nan\n")
	h := r.hub("version = 1\n[setting.codex]\nratio = nan\n", nil)
	if st := oneStep(t, r.plan(h, confighub.Filter{}), "setting.codex.ratio", "codex").Rendering.State; st == confighub.StateInSync {
		t.Fatal("nan reported in sync")
	}
}

func TestWrapperWhenEnvRefsUnverified(t *testing.T) {
	r := entryRig(t)
	const hub = `version = 1
[mcp.gh]
tools = ["codex", "agy"]
command = "gh-mcp"
args = ["stdio"]
env = { GITHUB_TOKEN = { env = "GITHUB_TOKEN" } }
`
	h := r.hub(hub, nil)
	p := r.plan(h, confighub.Filter{})
	for _, tool := range []string{"codex", "agy"} {
		v, _ := oneStep(t, p, "mcp.gh", tool).Desired.Value.(map[string]any)
		args, _ := v["args"].([]any)
		if v["command"] != fakeCairn || len(args) != 8 || args[0] != "config" || args[2] != "--tool" || args[3] != tool || args[4] != "mcp.gh" || args[5] != "--" || args[6] != "gh-mcp" {
			t.Fatalf("%s: %#v", tool, v)
		}
	}
	// Verified native expansion: Codex passes the variable through by name.
	nativeRefs(t, r.e, "codex")
	h = r.hub(hub, nil)
	v, _ := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.gh", "codex").Desired.Value.(map[string]any)
	if v["command"] != "gh-mcp" || !slices.Equal(v["env_vars"].([]any), []any{"GITHUB_TOKEN"}) {
		t.Fatalf("native: %#v", v)
	}
	// A secret command always needs the wrapper.
	h = r.hub(strings.Replace(hub, `{ env = "GITHUB_TOKEN" }`, `{ secret_cmd = ["pass", "show", "gh"] }`, 1), nil)
	v, _ = oneStep(t, r.plan(h, confighub.Filter{}), "mcp.gh", "codex").Desired.Value.(map[string]any)
	if v["command"] != fakeCairn {
		t.Fatalf("secret_cmd: %#v", v)
	}
}

func TestNativeBearerTokenEnvVar(t *testing.T) {
	r := entryRig(t)
	nativeRefs(t, r.e, "codex")
	r.hub(`version = 1
[mcp.web]
tools = ["codex"]
url = "https://mcp.example.com/mcp"
headers = { Authorization = { env = "WEB_TOKEN", prefix = "Bearer " } }
`, nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, r.codexTOML()); got != "[mcp_servers.web]\nurl = 'https://mcp.example.com/mcp'\nbearer_token_env_var = 'WEB_TOKEN'\n" {
		t.Fatalf("got %q", got)
	}
}

func TestHTTPSecretCmdUnsupported(t *testing.T) {
	r := entryRig(t)
	nativeRefs(t, r.e, "codex")
	h := r.hub(`version = 1
[mcp.wiki]
tools = ["codex", "agy"]
url = "https://mcp.example.com/mcp"
headers = { Authorization = { secret_cmd = ["pass", "show", "wiki"], prefix = "Bearer " } }
`, nil)
	p := r.plan(h, confighub.Filter{})
	for _, tool := range []string{"codex", "agy"} {
		if st := oneStep(t, p, "mcp.wiki", tool).Rendering.State; st != confighub.StateUnsupported {
			t.Fatalf("%s: %s", tool, st)
		}
	}
	found := false
	for _, sk := range p.Skipped {
		found = found || strings.Contains(sk.Reason, "no target format can carry a secret command for an http server; use an env reference on a tool that expands it")
	}
	if !found {
		t.Fatalf("reason missing:\n%s", dumpSteps(p))
	}
}

// TestReferencesNeverRenderedOrOnArgv is Review Focus 4: the variable name
// reaches the files, never its value; a secret command's output reaches
// only the server's environment.
func TestReferencesNeverRenderedOrOnArgv(t *testing.T) {
	r := entryRig(t)
	nativeRefs(t, r.e, "codex")
	token := "gh" + "p_" + strings.Repeat("Ab1", 12)
	webTok := "sk-" + "ant-" + strings.Repeat("Rt5", 12)
	fromCmd := "xo" + "xb-" + strings.Repeat("9Lm", 12)
	r.fh.setenv("GITHUB_TOKEN", token)
	r.fh.setenv("WEB_TOKEN", webTok)
	// Not below the test's temp dir: a macOS one holds a random component
	// (/var/folders/xx/<random>/T) that reads as a literal secret on argv.
	sdir, err := os.MkdirTemp("/tmp", "cairn-ref-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sdir) })
	script := filepath.Join(sdir, "secret.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho "+fromCmd+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, r.fh.Bin, "gh-mcp", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(r.fh.Bin, "gh-mcp"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := r.hub(`version = 1
[mcp.gh]
tools = ["codex", "agy"]
command = "gh-mcp"
args = ["stdio"]
env = { GITHUB_TOKEN = { env = "GITHUB_TOKEN" }, API_KEY = { secret_cmd = ["`+script+`"] }, LOG = "warn" }

[mcp.web]
tools = ["codex"]
url = "https://mcp.example.com/mcp"
headers = { Authorization = { env = "WEB_TOKEN", prefix = "Bearer " } }
`, nil)
	values := []string{token, webTok, fromCmd}
	noValue := func(where, s string) {
		t.Helper()
		for _, v := range values {
			if strings.Contains(s, v) {
				t.Fatalf("a secret value reached %s", where)
			}
		}
	}
	rep, err := json.Marshal(r.plan(h, confighub.Filter{}).Report(true))
	if err != nil {
		t.Fatal(err)
	}
	noValue("--json", string(rep))
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readS(t, r.codexTOML()), `bearer_token_env_var = 'WEB_TOKEN'`) {
		t.Fatalf("codex: %s", readS(t, r.codexTOML()))
	}
	noValue("ops", string(r.events()[0].Ops))

	var gotArgv, gotEnv []string
	t.Cleanup(confighub.SetExecForTest(func(path string, argv, env []string) error {
		gotArgv, gotEnv = argv, env
		return nil
	}))
	h, _ = confighub.Load(r.loadedEnv())
	ref, _ := confighub.ParseRef("mcp.gh")
	always := func(confighub.Item, string) (bool, error) { return true, nil }
	if err := confighub.Exec(context.Background(), h, ref, "codex", []string{"gh-mcp", "stdio"}, always); err != nil {
		t.Fatal(err)
	}
	noValue("argv", strings.Join(gotArgv, " "))
	for _, kv := range []string{"GITHUB_TOKEN=" + token, "API_KEY=" + fromCmd, "LOG=warn"} {
		if !slices.Contains(gotEnv, kv) {
			t.Fatalf("environment lacks %s", strings.SplitN(kv, "=", 2)[0])
		}
	}
	// Nothing on disk below the fake home and state holds a value.
	_ = filepath.WalkDir(r.fh.Root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && p != script {
			b, _ := os.ReadFile(p)
			noValue(p, string(b))
		}
		return nil
	})
}

// Codex starts a server with a cleared environment: the wrapper rendering
// passes the referenced variables and what cairn config exec needs.
func TestCodexWrapperPassesEnv(t *testing.T) {
	r := entryRig(t)
	h := r.hub(`version = 1
[mcp.gh]
tools = ["codex"]
command = "gh-mcp"
env = { TOKEN_A = { env = "GH_A" }, KEY_B = { secret_cmd = ["pass", "show", "b"] }, LOG = "warn" }
`, nil)
	v, _ := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.gh", "codex").Desired.Value.(map[string]any)
	got, _ := v["env_vars"].([]any)
	want := []any{"GH_A"}
	for _, n := range confighub.WrapperPassEnv {
		want = append(want, n)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("env_vars %v", got)
	}
	for _, n := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "HOME", "SSH_AUTH_SOCK", "GNUPGHOME"} {
		if !slices.Contains(got, any(n)) {
			t.Fatalf("%s not passed", n)
		}
	}
	if _, ok := v["env"]; ok {
		t.Fatal("codex wrapper rendered an env table")
	}
}

func TestSettingLiteralSecretRefused(t *testing.T) {
	r := entryRig(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	weak := "hunter" + "2pass"
	for _, hub := range []string{
		"version = 1\n[setting.claude]\nenv = { GITHUB_TOKEN = \"" + tok + "\" }\n",
		"version = 1\n[setting.claude]\nenv = { API_KEY = \"" + weak + "\" }\n",
		"version = 1\n[setting.codex.shell]\nset = { headers = { Authorization = \"" + weak + "\" } }\n",
		"version = 1\n[setting.codex]\nnote = \"" + tok + "\"\n",
	} {
		put(t, userHub(r.e), "hub.toml", hub)
		h, ps := confighub.Load(r.loadedEnv())
		if !h.Broken || !strings.Contains(problems(ps), "holds a literal secret") {
			t.Fatalf("not refused:\n%s\n%s", hub, problems(ps))
		}
		if strings.Contains(problems(ps), tok) || strings.Contains(problems(ps), weak) {
			t.Fatal("problem quotes the value")
		}
		if _, err := confighub.Apply(context.Background(), r.plan(h, confighub.Filter{}), r.hs, nil); !errors.Is(err, confighub.ErrHubInvalid) {
			t.Fatalf("apply: %v", err)
		}
	}
	if exists(r.claudeJSON()) || exists(r.codexTOML()) {
		t.Fatal("written")
	}
	// Counts and plain values under secret-looking keys stay allowed.
	put(t, userHub(r.e), "hub.toml", "version = 1\n[setting.claude]\napiKeyHelper = \"/usr/local/bin/key-helper\"\nenv = { MAX_TOKENS = \"4096\", LOG = \"warn\" }\n")
	if _, ps := confighub.Load(r.loadedEnv()); strings.Contains(problems(ps), "literal secret") {
		t.Fatalf("false positive:\n%s", problems(ps))
	}
}

func TestSettingReservedKeysRefused(t *testing.T) {
	r := entryRig(t)
	cases := map[string]string{
		"version = 1\n[setting.claude.hooks]\nStop = [{ matcher = \"\", hooks = [{ type = \"command\", command = \"true\" }] }]\n": "hook kind; declare [hook.claude.<id>]",
		"version = 1\n[setting.codex.mcp_servers]\nx = { command = \"true\" }\n":                                                   "mcp kind; declare [mcp.<id>]",
		"version = 1\n[setting.codex.projects]\nx = { trust_level = \"trusted\" }\n":                                               "own approval or state",
		"version = 1\n[setting.claude]\nenableAllProjectMcpServers = true\n":                                                       "own approval or state",
		"version = 1\n[setting.agy.plugins]\nx = true\n":                                                                           "plugin kind",
	}
	for hub, want := range cases {
		put(t, userHub(r.e), "hub.toml", hub)
		h, ps := confighub.Load(r.loadedEnv())
		if !h.Broken || !strings.Contains(problems(ps), "cannot be a setting") || !strings.Contains(problems(ps), want) {
			t.Fatalf("not refused:\n%s\n%s", hub, problems(ps))
		}
		if _, err := confighub.Apply(context.Background(), r.plan(h, confighub.Filter{}), r.hs, nil); !errors.Is(err, confighub.ErrHubInvalid) {
			t.Fatalf("apply: %v", err)
		}
	}
	if exists(r.claudeJSON()) || exists(r.codexTOML()) || exists(r.agySettings()) {
		t.Fatal("written")
	}
}

func TestEntryDiffNotNewFileWhenFileExists(t *testing.T) {
	r := entryRig(t)
	r.write(r.codexTOML(), codexBefore)
	h := r.hub("version = 1\n[setting.codex]\nmodel_reasoning_effort = \"high\"\n", nil)
	d := r.plan(h, confighub.Filter{}).Report(true).Items[0].Renderings[0].Diff
	if strings.Contains(d, "new file") || !strings.Contains(d, `+ "high"`) {
		t.Fatalf("diff:\n%s", d)
	}
	r.write(r.codexTOML(), "")
	_ = os.Remove(r.codexTOML())
	if d := r.plan(h, confighub.Filter{}).Report(true).Items[0].Renderings[0].Diff; !strings.Contains(d, "new file") {
		t.Fatalf("missing file diff:\n%s", d)
	}
}

// A new entry whose write is raced keeps no record, and its op says so
// (as for a file target).
func TestEntryRacedNewEntryOpMatchesRecord(t *testing.T) {
	r := entryRig(t)
	r.write(r.codexTOML(), codexBefore)
	r.hub("version = 1\n[setting.codex]\nmodel_reasoning_effort = \"high\"\n", nil)
	t.Cleanup(confighub.SetAfterWrite(r.codexTOML(), func() {
		r.write(r.codexTOML(), readS(t, r.codexTOML())+"# the tool\n")
	}))
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil || len(res.Skipped) != 1 || res.Skipped[0].State != confighub.StateRaced {
		t.Fatalf("%v %+v", err, res)
	}
	var ops []confighub.Op
	if err := json.Unmarshal(r.events()[0].Ops, &ops); err != nil || len(ops) != 1 || ops[0].InvAfter != nil {
		t.Fatalf("ops %v %s", err, r.events()[0].Ops)
	}
	if _, ok := r.inv().GetKey(r.codexTOML(), "model_reasoning_effort"); ok {
		t.Fatal("record kept for a raced new entry")
	}
}
