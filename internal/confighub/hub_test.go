package confighub_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// newEnv returns an Env whose every directory is below t.TempDir().
func newEnv(t *testing.T) confighub.Env {
	t.Helper()
	root := t.TempDir()
	for k, v := range map[string]string{
		"HOME": "home", "XDG_CONFIG_HOME": "cfg", "XDG_STATE_HOME": "state",
		"XDG_DATA_HOME": "data", "XDG_CACHE_HOME": "cache", "XDG_RUNTIME_DIR": "run",
	} {
		t.Setenv(k, filepath.Join(root, v))
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	return confighub.Env{XDG: dirs, Getenv: os.Getenv}
}

func userHub(e confighub.Env) string { return filepath.Join(e.XDG.Config, "hub") }

func profileHub(e confighub.Env, name string) string {
	return filepath.Join(e.XDG.Config, "profiles", name, "hub")
}

func put(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func problems(ps []confighub.Problem) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.String() + "\n")
	}
	return b.String()
}

func find(h confighub.Hub, ref string) (confighub.Item, bool) {
	for _, it := range h.Items {
		if it.Ref.String() == ref {
			return it, true
		}
	}
	return confighub.Item{}, false
}

const skillMD = "---\nname: review\ndescription: Review a diff\n---\nBody\n"

const exampleHub = `version = 1

[context.base]
file = "context/base.md"
tools = ["claude", "codex", "agy"]
order = 10

[mcp.github]
command = "github-mcp-server"
args = ["stdio"]
env = { GITHUB_TOKEN = { env = "GITHUB_TOKEN" }, LOG = "warn" }

[mcp.docs]
url = "https://mcp.example.com/mcp"
headers = { Authorization = { secret_cmd = ["pass", "show", "docs"], prefix = "Bearer " } }

[skill.review]

[rule.go-style]
paths = ["**/*.go"]

[hook.claude.notify]
event = "Notification"
command = ["notify-send", "claude needs you"]

[setting.codex]
model_reasoning_effort = "high"
`

func TestLoadExampleHub(t *testing.T) {
	e := newEnv(t)
	d := userHub(e)
	put(t, d, "hub.toml", exampleHub)
	put(t, d, "context/base.md", "# base\n")
	put(t, d, "rules/go-style.md", "Use gofmt\n")
	put(t, d, "skills/review/SKILL.md", skillMD)
	h, ps := confighub.Load(e)
	if len(ps) != 0 {
		t.Fatalf("problems:\n%s", problems(ps))
	}
	if len(h.Items) != 7 {
		t.Fatalf("items = %d", len(h.Items))
	}
	gh, ok := find(h, "mcp.github")
	if !ok || gh.Command != "github-mcp-server" || len(gh.Args) != 1 || gh.Args[0] != "stdio" {
		t.Fatalf("mcp.github = %+v", gh)
	}
	if v := gh.Env["GITHUB_TOKEN"]; !v.IsRef() || v.Env != "GITHUB_TOKEN" {
		t.Fatalf("GITHUB_TOKEN = %+v", v)
	}
	if v := gh.Env["LOG"]; v.IsRef() || v.Literal != "warn" {
		t.Fatalf("LOG = %+v", v)
	}
	if want := fmt.Sprintf("hub.toml:%d", lineOf(exampleHub, "[mcp.github]")); gh.Source() != want {
		t.Fatalf("Source = %q, want %q", gh.Source(), want)
	}
	if gh.Layer != "user" || gh.Body != "" {
		t.Fatalf("layer/body %q %q", gh.Layer, gh.Body)
	}
	docs, _ := find(h, "mcp.docs")
	a := docs.Headers["Authorization"]
	if docs.URL == "" || !a.IsRef() || a.Prefix != "Bearer " || strings.Join(a.SecretCmd, " ") != "pass show docs" {
		t.Fatalf("mcp.docs = %+v", docs)
	}
	base, _ := find(h, "context.base")
	if base.Body != "context/base.md" || base.Order != 10 || strings.Join(base.Tools, ",") != "claude,codex,agy" {
		t.Fatalf("context.base = %+v", base)
	}
	if sk, _ := find(h, "skill.review"); sk.Body != "skills/review" {
		t.Fatalf("skill body %q", sk.Body)
	}
	if r, _ := find(h, "rule.go-style"); r.Body != "rules/go-style.md" || len(r.Paths) != 1 {
		t.Fatalf("rule = %+v", r)
	}
	hk, ok := find(h, "hook.claude.notify")
	if !ok || hk.Event != "Notification" || len(hk.Argv) != 2 || hk.Ref.Tool != "claude" || !confighub.IsPerTool(hk.Ref.Kind) {
		t.Fatalf("hook = %+v", hk)
	}
	st, ok := find(h, "setting.codex.model_reasoning_effort")
	if !ok || st.Setting != "high" {
		t.Fatalf("setting = %+v", st)
	}
	if !hk.Executable(nil) || !gh.Executable(nil) || docs.Executable(nil) || base.Executable(nil) || st.Executable(nil) {
		t.Fatal("Executable misclassified")
	}
	if !st.Executable([]string{"model_reasoning_effort"}) {
		t.Fatal("setting with exec key not executable")
	}
}

func lineOf(s, needle string) int {
	i := strings.Index(s, needle)
	return strings.Count(s[:i], "\n") + 1
}

func TestUnknownKeyNamesFileLine(t *testing.T) {
	e := newEnv(t)
	put(t, userHub(e), "hub.toml", "version = 1\n\n[mcp.github]\ncommand = \"x\"\ncomand = \"y\"\n")
	_, ps := confighub.Load(e)
	if len(ps) == 0 || !strings.HasPrefix(ps[0].String(), "hub.toml:5: ") || !strings.Contains(ps[0].String(), "comand") {
		t.Fatalf("problems:\n%s", problems(ps))
	}
}

func TestAllProblemsListedAtOnce(t *testing.T) {
	e := newEnv(t)
	e.KnownTool = func(s string) bool { return s == "claude" || s == "codex" }
	put(t, userHub(e), "hub.toml", `version = 1

[mcp.Bad_ID]
command = "x"

[bogus.thing]
file = "x"

[hook.nosuchtool.notify]
event = "E"
command = ["x"]

[rule.escape]
file = "../x.md"
`)
	_, ps := confighub.Load(e)
	if len(ps) != 4 {
		t.Fatalf("want 4 problems, got %d:\n%s", len(ps), problems(ps))
	}
	all := problems(ps)
	for _, want := range []string{"Bad_ID", "bogus", "nosuchtool", "../x.md"} {
		if !strings.Contains(all, want) {
			t.Errorf("no problem mentions %q:\n%s", want, all)
		}
	}
	for _, p := range ps {
		if p.Line == 0 || p.File != "hub.toml" {
			t.Errorf("problem without file:line: %+v", p)
		}
	}
}

func TestProfileLayerReplacesWholeItem(t *testing.T) {
	e := newEnv(t)
	e.Profile = "work"
	put(t, userHub(e), "hub.toml", "version = 1\n[mcp.github]\ncommand = \"gh-mcp\"\nargs = [\"stdio\"]\n[mcp.other]\ncommand = \"o\"\n")
	put(t, profileHub(e, "work"), "hub.toml", "version = 1\n[mcp.github]\nurl = \"https://example.com/mcp\"\n[mcp.other]\ndisabled = true\n")
	h, ps := confighub.Load(e)
	if len(ps) != 0 {
		t.Fatalf("problems:\n%s", problems(ps))
	}
	gh, ok := find(h, "mcp.github")
	if !ok || gh.Command != "" || len(gh.Args) != 0 || gh.URL == "" || gh.Layer != "profile" {
		t.Fatalf("github = %+v", gh)
	}
	if _, ok := find(h, "mcp.other"); ok {
		t.Fatal("disabled item survived")
	}
	if len(h.Replaced) != 2 {
		t.Fatalf("replaced = %+v", h.Replaced)
	}
	for _, r := range h.Replaced {
		if r.Layer != "user" {
			t.Errorf("replaced item from layer %q", r.Layer)
		}
	}
	if len(h.Layers) != 2 || h.Layers[0].Name != "user" || h.Layers[1].Name != "profile" {
		t.Fatalf("layers = %+v", h.Layers)
	}
}

func TestMissingUserHubIsEmpty(t *testing.T) {
	e := newEnv(t)
	h, ps := confighub.Load(e)
	if len(ps) != 0 || len(h.Items) != 0 {
		t.Fatalf("%v %v", h.Items, ps)
	}
}

func TestReferenceOnlyInEnvAndHeaders(t *testing.T) {
	e := newEnv(t)
	put(t, userHub(e), "hub.toml", "version = 1\n[mcp.x]\ncommand = { env = \"X\" }\n")
	_, ps := confighub.Load(e)
	if len(ps) != 1 || !strings.Contains(ps[0].Msg, "env and headers") {
		t.Fatalf("problems:\n%s", problems(ps))
	}
	put(t, userHub(e), "hub.toml", "version = 1\n[mcp.x]\ncommand = \"x\"\nenv = { A = { prefix = \"p\" } }\n")
	_, ps = confighub.Load(e)
	if len(ps) != 1 || !strings.Contains(ps[0].Msg, "prefix") {
		t.Fatalf("prefix without reference:\n%s", problems(ps))
	}
	put(t, userHub(e), "hub.toml", "version = 1\n[mcp.x]\ncommand = \"x\"\nurl = \"https://e.example\"\n")
	_, ps = confighub.Load(e)
	if len(ps) != 1 || !strings.Contains(ps[0].Msg, "url") {
		t.Fatalf("url and command:\n%s", problems(ps))
	}
}

func TestSkillFrontmatterNameAndDescription(t *testing.T) {
	e := newEnv(t)
	d := userHub(e)
	put(t, d, "hub.toml", "version = 1\n[skill.a]\n[skill.b]\n[skill.c]\n[skill.d]\n")
	put(t, d, "skills/a/SKILL.md", "---\nname: a\ndescription: ok\n---\n")
	put(t, d, "skills/b/SKILL.md", "---\nname: other\ndescription: ok\n---\n")
	put(t, d, "skills/c/SKILL.md", "---\nname: c\n---\n")
	put(t, d, "skills/d/README.md", "no skill file")
	h, ps := confighub.Load(e)
	all := problems(ps)
	if len(ps) != 3 || strings.Contains(all, "skill.a") {
		t.Fatalf("problems:\n%s", all)
	}
	for _, want := range []string{"skill.b", "skill.c", "skill.d"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing problem for %s:\n%s", want, all)
		}
	}
	if _, ok := find(h, "skill.a"); !ok {
		t.Fatal("valid skill dropped")
	}
}

func TestSettingItemsPerTopLevelKey(t *testing.T) {
	e := newEnv(t)
	body := "version = 1\n[setting.claude]\nstatusLine = { type = \"command\", command = \"sl\" }\nmodel = \"opus\"\nenabledPlugins = [\"a\", \"b\"]\n"
	put(t, userHub(e), "hub.toml", body)
	h, ps := confighub.Load(e)
	if len(ps) != 0 {
		t.Fatalf("problems:\n%s", problems(ps))
	}
	sl, ok := find(h, "setting.claude.statusLine")
	if !ok || sl.Ref.Tool != "claude" || sl.Ref.ID != "statusLine" {
		t.Fatalf("items %+v", h.Items)
	}
	if m, ok := sl.Setting.(map[string]any); !ok || m["command"] != "sl" {
		t.Fatalf("setting value %#v", sl.Setting)
	}
	if want := fmt.Sprintf("hub.toml:%d", lineOf(body, "statusLine")); sl.Source() != want {
		t.Fatalf("Source = %q, want %q", sl.Source(), want)
	}
	if _, ok := find(h, "setting.claude.model"); !ok {
		t.Fatal("model item missing")
	}
	if !sl.Executable([]string{"statusLine.command", "apiKeyHelper"}) {
		t.Fatal("statusLine.command should be executable")
	}
	if m, _ := find(h, "setting.claude.model"); m.Executable([]string{"statusLine.command"}) {
		t.Fatal("model is not executable")
	}
}

func TestHubItemLimit(t *testing.T) {
	e := newEnv(t)
	var b strings.Builder
	b.WriteString("version = 1\n")
	for i := 0; i < 2001; i++ {
		fmt.Fprintf(&b, "[context.c%d]\nfile = \"context/c.md\"\n", i)
	}
	put(t, userHub(e), "hub.toml", b.String())
	_, ps := confighub.Load(e)
	if !strings.Contains(problems(ps), "2000") {
		t.Fatalf("no limit problem:\n%.300s", problems(ps))
	}
}

func TestRefRoundTrip(t *testing.T) {
	for _, s := range []string{"mcp.github", "hook.claude.notify", "setting.claude.statusLine", "skill.review"} {
		r, err := confighub.ParseRef(s)
		if err != nil || r.String() != s {
			t.Errorf("%s: %+v %v", s, r, err)
		}
	}
	for _, s := range []string{"", "mcp", "mcp.Bad", "hook.claude", "mcp.a.b", "nokind.x", "hook.Claude.x"} {
		if _, err := confighub.ParseRef(s); err == nil {
			t.Errorf("ParseRef(%q) accepted", s)
		}
	}
	if !confighub.ValidID("a-b_9") || confighub.ValidID("") || confighub.ValidID("-a") || confighub.ValidID("A") || confighub.ValidID(strings.Repeat("a", 65)) {
		t.Error("ValidID")
	}
}

func TestVersionRequired(t *testing.T) {
	e := newEnv(t)
	put(t, userHub(e), "hub.toml", "version = 2\n")
	if _, ps := confighub.Load(e); len(ps) != 1 || !strings.Contains(ps[0].Msg, "version") {
		t.Fatalf("problems:\n%s", problems(ps))
	}
}

func TestTypeErrorDoesNotAbortLayer(t *testing.T) {
	e := newEnv(t)
	put(t, userHub(e), "hub.toml", "version = 1\n[context.a]\norder = \"x\"\n[mcp.Bad]\ncommand = \"x\"\n[mcp.ok]\ncommand = \"x\"\n[hook.claude]\nevent = \"E\"\n")
	h, ps := confighub.Load(e)
	all := problems(ps)
	if len(ps) != 3 {
		t.Fatalf("want 3 problems:\n%s", all)
	}
	if _, ok := find(h, "mcp.ok"); !ok {
		t.Fatalf("valid item dropped: %+v", h.Items)
	}
	if !strings.Contains(all, "hub.toml:3: ") || !strings.Contains(all, "hub.toml:4: ") {
		t.Fatalf("lines:\n%s", all)
	}
}

func TestLinesForDottedInlineAndMultilineSpellings(t *testing.T) {
	e := newEnv(t)
	body := "version = 1\n" +
		"mcp.dotted.command = \"a\"\n" + // line 2
		"mcp.dotted.url = \"u\"\n" + // line 3: command and url both set
		"[skill.s]\n" + // line 4
		"[rule.r]\npaths = [\"\"\"\n[mcp.fake]\nx = 1\n\"\"\"]\n" +
		"[hook.claude.h]\nevent = \"E\"\ncommand = [\"x\"]\n"
	put(t, userHub(e), "hub.toml", body)
	put(t, userHub(e), "skills/s/SKILL.md", "---\nname: s\ndescription: d\n---\n")
	h, ps := confighub.Load(e)
	all := problems(ps)
	if len(ps) != 1 || !strings.HasPrefix(ps[0].String(), "hub.toml:2: ") {
		t.Fatalf("problems:\n%s", all)
	}
	if c, ok := find(h, "rule.r"); !ok || c.Line != 5 {
		t.Fatalf("rule.r line: %+v", c)
	}
	if hk, ok := find(h, "hook.claude.h"); !ok || hk.Line != 10 {
		t.Fatalf("hook line: %+v", hk)
	}
	put(t, userHub(e), "hub.toml", "version = 1\nmcp = { inl = { command = \"a\", url = \"u\" } }\n")
	if _, ps := confighub.Load(e); len(ps) != 1 || ps[0].Line != 2 {
		t.Fatalf("inline table:\n%s", problems(ps))
	}
}

func TestHubFileFIFOAndSymlink(t *testing.T) {
	e := newEnv(t)
	d := userHub(e)
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(d, "hub.toml"), 0o600); err != nil {
		t.Skip("no mkfifo:", err)
	}
	done := make(chan []confighub.Problem, 1)
	go func() { _, ps := confighub.Load(e); done <- ps }()
	select {
	case ps := <-done:
		if len(ps) != 1 || !strings.Contains(ps[0].Msg, "not a regular file") {
			t.Fatalf("problems:\n%s", problems(ps))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load blocked on a FIFO")
	}
	if err := os.Remove(filepath.Join(d, "hub.toml")); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(t.TempDir(), "real.toml")
	if err := os.WriteFile(real, []byte("version = 1\n[mcp.x]\ncommand = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(d, "hub.toml")); err != nil {
		t.Fatal(err)
	}
	h, ps := confighub.Load(e)
	if len(ps) != 0 || len(h.Items) != 1 {
		t.Fatalf("symlinked hub.toml: %v\n%s", h.Items, problems(ps))
	}
}

func TestSettingCannotBeDisabledByLaterLayer(t *testing.T) {
	e := newEnv(t)
	e.Profile = "p"
	put(t, userHub(e), "hub.toml", "version = 1\n[setting.codex]\nmodel = \"a\"\n")
	put(t, profileHub(e, "p"), "hub.toml", "version = 1\n[setting.codex]\ndisabled = true\nmodel = \"b\"\n")
	h, ps := confighub.Load(e)
	if len(ps) != 0 {
		t.Fatalf("problems:\n%s", problems(ps))
	}
	// "disabled" is a setting key of the tool; the profile replaces model only.
	if m, _ := find(h, "setting.codex.model"); m.Setting != "b" {
		t.Fatalf("model = %+v", m)
	}
	if _, ok := find(h, "setting.codex.disabled"); !ok {
		t.Fatal("disabled must be an ordinary setting key")
	}
}

func TestCrossLayerHookReplacement(t *testing.T) {
	e := newEnv(t)
	e.Profile = "p"
	put(t, userHub(e), "hub.toml", "version = 1\n[hook.claude.n]\nevent = \"A\"\ncommand = [\"a\"]\n[snippet.tmux.s]\nfile = \"snippets/s.conf\"\n")
	put(t, profileHub(e, "p"), "hub.toml", "version = 1\n[hook.claude.n]\nevent = \"B\"\ncommand = [\"b\"]\n[snippet.tmux.s]\ndisabled = true\n")
	h, ps := confighub.Load(e)
	if len(ps) != 0 {
		t.Fatalf("problems:\n%s", problems(ps))
	}
	hk, _ := find(h, "hook.claude.n")
	if hk.Event != "B" || hk.Layer != "profile" || len(h.Replaced) != 2 {
		t.Fatalf("hook %+v replaced %d", hk, len(h.Replaced))
	}
	if _, ok := find(h, "snippet.tmux.s"); ok {
		t.Fatal("snippet not disabled")
	}
}
