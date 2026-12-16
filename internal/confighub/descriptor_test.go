package confighub_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

func loadDescs(t *testing.T, e confighub.Env) []confighub.Descriptor {
	t.Helper()
	ds, ps := confighub.LoadDescriptors(e)
	if len(ps) != 0 {
		t.Fatalf("problems:\n%s", problems(ps))
	}
	return ds
}

func descOf(t *testing.T, ds []confighub.Descriptor, tool string) confighub.Descriptor {
	t.Helper()
	for _, d := range ds {
		if d.Tool == tool {
			return d
		}
	}
	t.Fatalf("no descriptor %q", tool)
	return confighub.Descriptor{}
}

func targetOf(t *testing.T, d confighub.Descriptor, kind, scope string) confighub.Target {
	t.Helper()
	for _, tg := range d.Targets {
		if tg.Kind == kind && tg.Scope == scope {
			return tg
		}
	}
	t.Fatalf("%s has no %s/%s target", d.Tool, kind, scope)
	return confighub.Target{}
}

func TestBuiltinDescriptorsDecodeStrict(t *testing.T) {
	e, _ := newFakeHome(t)
	ds := loadDescs(t, e)
	var names []string
	for _, d := range ds {
		names = append(names, d.Tool)
	}
	if strings.Join(names, ",") != "agy,claude,codex,nvim,tmux" {
		t.Fatalf("tools = %v", names)
	}
	cl := descOf(t, ds, "claude")
	if cl.Bases["claude"] != "{env:CLAUDE_CONFIG_DIR|{home}/.claude}" || cl.Bases["project"] != "{repo}" || cl.Bases["home"] != "{home}" {
		t.Fatalf("claude bases = %v", cl.Bases)
	}
	if strings.Join(cl.ExecKeys, ",") != "statusLine.command,apiKeyHelper,awsAuthRefresh,awsCredentialExport,otelHeadersHelper,env,enabledPlugins,extraKnownMarketplaces" || cl.TestedVersions[0] != "2.1.336" {
		t.Fatalf("claude = %+v", cl)
	}
	if !targetOf(t, cl, "setting", "user").RewrittenByTool {
		t.Fatal("claude settings.json must be rewritten_by_tool")
	}
	cx := descOf(t, ds, "codex")
	if cx.Bases["codex"] != "{env:CODEX_HOME|{home}/.codex}" || strings.Join(cx.ExecKeys, ",") != "notify,shell_environment_policy" || cx.TestedVersions[0] != "0.167.0" {
		t.Fatalf("codex = %+v", cx)
	}
	if targetOf(t, cx, "context", "user").ContextMaxBytes != 32768 || !targetOf(t, cx, "setting", "user").RewrittenByTool {
		t.Fatal("codex context_max_bytes / rewritten_by_tool")
	}
	for _, tg := range cx.Targets {
		if strings.Contains(tg.Path, ".rules") || tg.Path == "rules" || strings.HasPrefix(tg.Path, "rules/") {
			t.Fatalf("codex must have no rules target: %+v", tg)
		}
	}
	ag := descOf(t, ds, "agy")
	if ag.Bases["agy"] != "{home}/.gemini/config" || ag.Bases["agy_cli"] != "{home}/.gemini/antigravity-cli" || ag.TestedVersions[0] != "1.0.16" {
		t.Fatalf("agy = %+v", ag)
	}
	if got := targetOf(t, ag, "context", "project").SharedWith; len(got) != 1 || got[0] != "codex" {
		t.Fatalf("agy AGENTS.md shared_with = %v", got)
	}
}

func TestUnverifiedTargetsDisabled(t *testing.T) {
	e, _ := newFakeHome(t)
	ds := loadDescs(t, e)
	// Spec section 18 (and the U cells of section 7).
	for _, c := range []struct{ tool, kind, scope string }{
		{"claude", "rule", "user"},
		{"claude", "command", "user"},
		{"claude", "agent", "user"},
		{"claude", "mcp", "user"},
		{"claude", "mcp", "project"},
		{"codex", "context", "user"},
		{"codex", "context", "project"},
		{"codex", "command", "user"},
		{"codex", "plugin", "user"},
		{"agy", "context", "user"},
		{"agy", "mcp", "project"},
		{"tmux", "snippet", "user"},
		{"claude", "plugin", "user"},
		{"agy", "plugin", "user"},
		{"agy", "hook", "user"}, // value shape of the member unverified
	} {
		tg := targetOf(t, descOf(t, ds, c.tool), c.kind, c.scope)
		if tg.Enabled {
			t.Errorf("%s %s/%s is unverified but enabled", c.tool, c.kind, c.scope)
		}
	}
	for _, c := range []struct{ tool, kind, scope string }{
		{"claude", "context", "user"},
		{"claude", "context", "project"},
		{"claude", "skill", "user"},
		{"claude", "hook", "user"},
		{"claude", "setting", "user"},
		{"codex", "mcp", "user"},
		{"codex", "skill", "user"},
		{"codex", "setting", "user"},
		{"agy", "context", "project"},
		{"agy", "rule", "user"},
		{"agy", "mcp", "user"},
		{"agy", "setting", "user"},
	} {
		if tg := targetOf(t, descOf(t, ds, c.tool), c.kind, c.scope); !tg.Enabled {
			t.Errorf("%s %s/%s is verified but disabled", c.tool, c.kind, c.scope)
		}
	}
	// Every MCP target whose env expansion is unverified uses wrappers.
	for _, d := range ds {
		for _, tg := range d.Targets {
			if tg.Kind == "mcp" && tg.EnvRefs != "wrapper" {
				t.Errorf("%s mcp %s env_refs = %q, want wrapper", d.Tool, tg.Scope, tg.EnvRefs)
			}
		}
	}
}

func TestUserDescriptorReplacesByTool(t *testing.T) {
	e, _ := newFakeHome(t)
	dir := filepath.Join(userHub(e), "targets")
	put(t, dir, "claude.toml", `
tool = "claude"
binary = "claude"
[bases]
claude = "{home}/.claude"
[[targets]]
kind = "context"
scope = "user"
base = "claude"
path = "CLAUDE.md"
format = "markdown"
ownership = "block"
enabled = true
`)
	put(t, dir, "mytool.toml", `
tool = "mytool"
binary = "mytool"
[bases]
b = "{home}/.mytool"
[[targets]]
kind = "context"
scope = "user"
base = "b"
path = "X.md"
format = "markdown"
ownership = "file"
enabled = true
`)
	ds := loadDescs(t, e)
	if got := len(descOf(t, ds, "claude").Targets); got != 1 {
		t.Fatalf("claude replaced by user file: %d targets", got)
	}
	if got := len(descOf(t, ds, "codex").Targets); got < 3 {
		t.Fatalf("codex still built in: %d targets", got)
	}
	known := confighub.KnownTools(ds)
	if !known("mytool") || !known("tmux") || known("nope") {
		t.Fatal("KnownTools")
	}
}

func TestUserDescriptorProblems(t *testing.T) {
	e, _ := newFakeHome(t)
	dir := filepath.Join(userHub(e), "targets")
	put(t, dir, "claude.toml", "tool = \"claude\"\nbogus = 1\n")                                                                                                                                                             // unknown key
	put(t, dir, "codex.toml", "tool = \"claude\"\nbinary = \"x\"\n")                                                                                                                                                         // name mismatch
	put(t, dir, "agy.toml", "tool = \"agy\"\nbinary = \"agy\"\n[bases]\nb = \"{nope}\"\n")                                                                                                                                   // unknown template var
	put(t, dir, "tmux.toml", "tool = \"tmux\"\nbinary = \"tmux\"\n[bases]\nb = \"{home}\"\n[[targets]]\nkind = \"snippet\"\nscope = \"user\"\nbase = \"b\"\npath = \"../x\"\nformat = \"markdown\"\nownership = \"file\"\n") // unsafe path
	target := filepath.Join(e.XDG.Config, "outside.toml")
	put(t, e.XDG.Config, "outside.toml", "tool = \"nvim\"\n")
	if err := os.Symlink(target, filepath.Join(dir, "nvim.toml")); err != nil {
		t.Fatal(err)
	}
	ds, ps := confighub.LoadDescriptors(e)
	if len(ps) != 5 {
		t.Fatalf("want 5 problems, got:\n%s", problems(ps))
	}
	if got := len(descOf(t, ds, "claude").Targets); got < 5 {
		t.Fatalf("broken override must keep the built-in, got %d targets", got)
	}
	for _, p := range ps {
		if strings.ContainsAny(p.String(), "\x1b\r") {
			t.Fatalf("unsafe problem text %q", p.String())
		}
	}
}

func TestSnippetTargetsAreRaw(t *testing.T) {
	e, _ := newFakeHome(t)
	ds := loadDescs(t, e)
	for _, tool := range []string{"tmux", "nvim"} {
		if f := targetOf(t, descOf(t, ds, tool), "snippet", "user").Format; f != "raw" {
			t.Errorf("%s snippet format = %q", tool, f)
		}
	}
}

func TestDisabledTargetsStayListedWithNote(t *testing.T) {
	e, _ := newFakeHome(t)
	ds := loadDescs(t, e)
	tg := targetOf(t, descOf(t, ds, "claude"), "plugin", "user")
	if tg.Enabled || !strings.HasPrefix(confighub.DisabledNote, "unsupported: not verified") || !strings.Contains(confighub.DisabledNote, "cairn config doctor") {
		t.Fatalf("%+v %q", tg, confighub.DisabledNote)
	}
}

func TestDescriptorValidationRejects(t *testing.T) {
	base := func(extra string) string {
		return "tool = \"x\"\nbinary = \"x\"\n[bases]\nb = \"{home}\"\n" + extra
	}
	native := func(fields string) string {
		return base("[[targets]]\nkind = \"plugin\"\nscope = \"user\"\nbase = \"b\"\npath = \"p\"\nformat = \"native\"\nownership = \"native\"\n" + fields)
	}
	good := "add = [\"a\"]\nremove = [\"r\"]\n[targets.read_back]\nbase = \"b\"\npath = \"p\"\n"
	cases := map[string]string{
		"no binary":       "tool = \"x\"\n",
		"binary path":     "tool = \"x\"\nbinary = \"/bin/x\"\n",
		"bad probe":       base("probes = [[]]\n"),
		"empty arg":       "tool = \"x\"\nbinary = \"x\"\nversion_check = [\"\"]\n",
		"native no read":  native("add = [\"a\"]\nremove = [\"r\"]\n"),
		"native no add":   native("remove = [\"r\"]\n[targets.read_back]\nbase = \"b\"\npath = \"p\"\n"),
		"native empty rm": native("add = [\"a\"]\nremove = [\"\"]\n[targets.read_back]\nbase = \"b\"\npath = \"p\"\n"),
	}
	for name, body := range cases {
		e, _ := newFakeHome(t)
		put(t, filepath.Join(userHub(e), "targets"), "x.toml", body)
		if _, ps := confighub.LoadDescriptors(e); len(ps) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	e, _ := newFakeHome(t)
	put(t, filepath.Join(userHub(e), "targets"), "x.toml", native(good))
	if _, ps := confighub.LoadDescriptors(e); len(ps) != 0 {
		t.Fatalf("valid native rejected:\n%s", problems(ps))
	}
}

func TestOverrideNotes(t *testing.T) {
	e, _ := newFakeHome(t)
	if _, _, notes := confighub.LoadDescriptorsNotes(e); len(notes) != 0 {
		t.Fatalf("built-ins carry notes: %v", notes)
	}
	put(t, filepath.Join(userHub(e), "targets"), "codex.toml", `
tool = "codex"
binary = "codex"
exec_keys = []
[bases]
codex = "{home}/.codex"
[[targets]]
kind = "context"
scope = "user"
base = "codex"
path = "AGENTS.md"
format = "markdown"
ownership = "block"
enabled = true
[[targets]]
kind = "skill"
scope = "user"
base = "codex"
path = "skills/{id}"
format = "dir"
ownership = "file"
enabled = true
`)
	ds, ps, notes := confighub.LoadDescriptorsNotes(e)
	if len(ps) != 0 || len(notes) != 4 {
		t.Fatalf("problems %s notes %+v", problems(ps), notes)
	}
	joined := notes[0].Msg + "|" + notes[1].Msg + "|" + notes[2].Msg + "|" + notes[3].Msg
	if !strings.Contains(joined, "enables context/user") || !strings.Contains(joined, "drops exec key notify") ||
		!strings.Contains(joined, "replaces the built-in codex descriptor") || notes[0].Tool != "codex" {
		t.Fatalf("notes = %+v", notes)
	}
	// The built-in exec_keys are a minimum: the override's empty list keeps them.
	for _, d := range ds {
		if d.Tool == "codex" && strings.Join(d.ExecKeys, ",") != "notify,shell_environment_policy" {
			t.Fatalf("codex exec_keys %v", d.ExecKeys)
		}
	}
}
